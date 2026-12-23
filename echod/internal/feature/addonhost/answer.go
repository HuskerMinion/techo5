package addonhost

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/lib/answerfilter"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Answers for add-ons (answer1): Home Assistant says which entities an answer is about, with the
// show_entities action (answer_screen.go) or when the device asks it what a sentence is about
// (answer_guess.go). The device reads them over its own signed-in connection, and the add-ons granted
// answer.entities are told which they are and what state they are in, for as long as the answer is fresh.
// An add-on is handed values, never the connection or its token, and only what lib/answerfilter lets
// through, whatever Home Assistant asked to have shown.
//
// One answer is followed at a time: a newer one ends the one before it. Within one turn it adds to it, as
// an assistant may call the script once for each thing it was asked about.

// answerTimes are an answer's times: variables of the host's, so a test need not wait.
type answerTimes struct {
	after  time.Duration // how long after a turn an answer still belongs to it
	first  time.Duration // how long the first states are waited for before those that came are told
	follow time.Duration // how long the states are followed, from the answer or the last thing done with it
	flush  time.Duration // how often changes are passed on at most
}

var usualAnswerTimes = answerTimes{after: 3 * time.Second, first: 2 * time.Second, follow: 2 * time.Minute, flush: 200 * time.Millisecond}

const (
	answerSeconds    = 20 // how long an answer is shown when Home Assistant does not say
	answerSecondsMax = 60
)

// answers is the answers' side of the host.
type answers struct {
	times answerTimes
	// follow has changed called with each entity as it is and as it changes, until ctx ends: a variable,
	// so a test needs no Home Assistant.
	follow func(ctx context.Context, ids []string, changed func(hass.LiveEntity), removed func(string)) (answerLink, error)
	// about is which entities a sentence is about (answer_guess.go); a variable for the same reason.
	about  func(ctx context.Context, heard string) ([]string, error)
	wanted func() bool
	tell   func(addonapi.AnswerEntities)
	state  func(addonapi.AnswerState)

	mu     sync.Mutex
	phase  string
	ended  time.Time // when the last turn ended
	turns  uint64    // the turns so far
	of     uint64    // the turn shown belongs to, 0 for an automation's
	shown  []string  // the entities of the last answer
	ask    uint64
	cancel context.CancelFunc
	end    *time.Timer // cancels, when the answer's time is over
	now    *answerOpen // the answer followed, once it was told (answer_control.go)
	rooms  answerRooms // kept from one answer to the next

	asked   uint64 // the turn whose words were last asked about
	replied uint64 // the turn whose reply last began
	acted   uint64 // the turn the action last came in, an automation's too
	guess   guess
	guessed bool // the last answer came of the turn's words, and not of the action
	failing bool // the last question about a turn's words failed
}

func (h *Host) newAnswers() *answers {
	// A Dot sends no answers: it has no screen to show one on.
	wanted := func() bool { return hasScreen() && h.srv.AnswerWanted() }
	return &answers{times: usualAnswerTimes, follow: followLive, about: aboutSentence, wanted: wanted, tell: h.srv.Answer, state: h.srv.AnswerState}
}

// voiceChanged keeps what show needs of the turn: whether one is open, and when the last ended. What its words
// are about is asked as soon as they are known, and shown once the reply begins.
func (a *answers) voiceChanged(st voice.State) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if st.Phase == addonapi.VoiceIdle && a.phase != "" && a.phase != addonapi.VoiceIdle {
		a.ended = time.Now()
	}
	began := a.phase == "" || a.phase == addonapi.VoiceIdle
	// A question Home Assistant asks of its own (start_conversation) is on the screen as a reply is,
	// straight from idle. It is no turn: that one is listened for after it.
	if st.Phase == addonapi.VoiceReplying && began {
		return
	}
	// A follow-up that is listened for right after the reply is a turn of its own.
	again := st.Phase == addonapi.VoiceListening && a.phase == addonapi.VoiceReplying
	if st.Phase != addonapi.VoiceIdle && (began || again) {
		a.turns++
	}
	a.phase = st.Phase
	switch st.Phase {
	case addonapi.VoiceThinking:
		a.askGuess(st)
	case addonapi.VoiceReplying:
		a.askGuess(st)
		a.replied = a.turns
		a.showGuess()
	}
}

// inTurn is whether the device is in a voice turn or has just ended one. The caller holds mu.
func (a *answers) inTurn() bool {
	if a.phase != "" && a.phase != addonapi.VoiceIdle {
		return true
	}
	return !a.ended.IsZero() && time.Since(a.ended) < a.times.after
}

// show is the show_entities action. With a turn it is an answer to what somebody said, and every device
// is asked to show it, as Home Assistant's script does not know which one was spoken to: only the device
// in a turn does. Without one it is an automation's, shown as it comes.
func (a *answers) show(list, turn string, seconds int) error {
	var ids []string
	for _, id := range strings.Split(list, ",") {
		id = strings.ToLower(strings.TrimSpace(id))
		if answerfilter.Known(id) && !slices.Contains(ids, id) && len(ids) < addonapi.MaxAnswerEntities {
			ids = append(ids, id)
		}
	}
	if seconds <= 0 {
		seconds = answerSeconds
	}
	spoken := strings.TrimSpace(turn) != ""

	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case spoken && !a.inTurn():
		slog.Debug("entities to show belong to another device's turn")
		return nil
	case len(ids) == 0:
		return errors.New("show_entities: entity_ids names no entity that can be shown")
	case !a.wanted():
		slog.Info("entities to show, and no add-on that shows them", "entities", len(ids))
		return nil
	}
	of := uint64(0)
	if spoken {
		of = a.turns
		if a.of == of && !a.guessed {
			all := slices.Clone(a.shown)
			for _, id := range ids {
				if !slices.Contains(all, id) && len(all) < addonapi.MaxAnswerEntities {
					all = append(all, id)
				}
			}
			ids = all
		}
	}
	if a.inTurn() {
		a.acted = a.turns // nothing worked out from the words takes its place
	}
	a.guessed = false
	a.start(ids, of, seconds)
	return nil
}

// start follows the entities and has them told, in place of the answer before. The caller holds mu.
func (a *answers) start(ids []string, of uint64, seconds int) {
	if a.cancel != nil {
		a.cancel()
		a.end.Stop()
	}
	a.of, a.shown, a.now = of, ids, nil
	a.ask++
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel, a.end = cancel, time.AfterFunc(a.times.follow, cancel)
	go a.run(ctx, cancel, addonapi.AnswerEntities{Ask: a.ask, Voice: of != 0, Entities: ids, Seconds: min(seconds, answerSecondsMax)})
}

// run follows one answer's entities until ctx ends: first which they are, once it is known what of them
// may be told, then each one's state, and again as it changes.
func (a *answers) run(ctx context.Context, cancel context.CancelFunc, ask addonapi.AnswerEntities) {
	defer cancel()
	var mu sync.Mutex
	now := map[string]hass.LiveEntity{}
	dirty := map[string]bool{}
	all := make(chan struct{})
	put := func(e hass.LiveEntity) {
		mu.Lock()
		defer mu.Unlock()
		if !slices.Contains(ask.Entities, e.ID) {
			return
		}
		before := len(now)
		now[e.ID], dirty[e.ID] = e, true
		if before < len(ask.Entities) && len(now) == len(ask.Entities) {
			close(all)
		}
	}
	gone := func(id string) {
		mu.Lock()
		defer mu.Unlock()
		if e, ok := now[id]; ok {
			e.State = "unavailable"
			now[id], dirty[id] = e, true
		}
	}
	link, err := a.follow(ctx, ask.Entities, put, gone)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("the entities of an answer could not be read", "err", err)
		}
		return
	}
	// The rooms may come after the first states: what is in one is told again then.
	var rooms map[string]string
	go func() {
		r := a.rooms.of(ctx, link)
		mu.Lock()
		defer mu.Unlock()
		rooms = r
		for id := range now {
			dirty[id] = dirty[id] || r[id] != ""
		}
	}()
	select {
	case <-all:
	case <-time.After(a.times.first): // one that Home Assistant does not have never comes
	case <-ctx.Done():
		return
	}

	// Which ones is settled here and stays: a sensor is known for what it is only by its attributes.
	mu.Lock()
	ask.Entities = slices.DeleteFunc(slices.Clone(ask.Entities), func(id string) bool {
		e, ok := now[id]
		return !ok || !answerfilter.Allowed(id, e.Attrs)
	})
	mu.Unlock()
	if len(ask.Entities) == 0 {
		slog.Info("none of an answer's entities can be shown")
		return
	}
	open := &answerOpen{ask: ask.Ask, link: link, attrs: func(id string) (map[string]any, bool) {
		mu.Lock()
		defer mu.Unlock()
		e, ok := now[id]
		return e.Attrs, ok && slices.Contains(ask.Entities, id) && answerfilter.Allowed(id, e.Attrs)
	}}
	if !a.current(ask.Ask, func() { a.now = open; a.tell(ask) }) {
		return
	}
	defer a.current(ask.Ask, func() { a.now = nil })
	t := time.NewTicker(a.times.flush)
	defer t.Stop()
	for {
		mu.Lock()
		var out []addonapi.AnswerState
		for _, id := range ask.Entities {
			e := now[id]
			// One that became something else meanwhile is not told of again.
			if dirty[id] && answerfilter.Allowed(id, e.Attrs) {
				out = append(out, addonapi.AnswerState{Ask: ask.Ask, Entity: id, State: answerfilter.Text(e.State), Attrs: answerfilter.Attrs(id, e.Attrs), Area: answerfilter.Text(rooms[id])})
			}
		}
		clear(dirty)
		mu.Unlock()
		for _, st := range out {
			if !a.current(ask.Ask, func() { a.state(st) }) {
				return
			}
		}
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		case <-link.Done(): // nothing more would come, and what is there grows old
			return
		}
	}
}

// current runs fn if ask is still the answer followed, so nothing of an old one comes after a newer one.
func (a *answers) current(ask uint64, fn func()) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ask != ask {
		return false
	}
	fn()
	return true
}

// followLive follows entities over a connection of its own to Home Assistant, closed when ctx ends.
func followLive(ctx context.Context, ids []string, changed func(hass.LiveEntity), removed func(string)) (answerLink, error) {
	if !hass.Get().Ready() {
		return nil, errors.New("this device is not signed in to Home Assistant")
	}
	live, err := hass.Get().OpenLive(ctx)
	if err != nil {
		return nil, err
	}
	if err := live.FollowEntities(ctx, ids, changed, removed); err != nil {
		live.Close()
		return nil, err
	}
	return liveLink{live}, nil
}
