// Package announce says something in every room: one device tells the others, they chime and put it
// on their screens.
//
// It needs no Home Assistant and no internet — the devices find each other over mDNS and talk to each
// other directly — which is the point of it. A house with the server down can still call everybody to
// dinner.
//
// **Trust.** A device that plays whatever it is sent is a device anything on the network can make
// talk. So an announcement carries a word that the house shares, set on each device's setup page,
// and a device with no word set refuses everything: nothing works until somebody decides it should,
// which is the right way round for a thing that makes noise in a bedroom.
//
// **Quiet hours** are respected: inside them an announcement is shown and not sounded. Alarms,
// timers and calls are not announcements and are not affected (config/quiet.go).
package announce

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

func init() {
	component.Register(component.Network, Get(), component.Order(74))
}

const (
	// sendWait bounds telling one device, so a device that is off does not hold up the rest.
	sendWait = 4 * time.Second

	// sendRate is the slowest each device's copy of a voice is allowed to go, in bytes a second, on
	// top of sendWait. Every device is sent its copy at once, so a Dot telling six others pushes six
	// clips through one radio: a seven-second clip is a megabyte and a half, which sendWait alone
	// does not cover on a weak link, and every copy ran out of time together (#787).
	sendRate = 32 << 10

	// maxText is as much as an announcement carries: a line, not a letter.
	maxText = 160

	// header is where an older device puts the house word itself. Nothing here sends it any more
	// (auth.go signs instead), but one that has not been updated yet is still heard.
	header = "X-Techo5-House"

	// chimeLevel is loud enough to fetch somebody from the next chair, not from another room: an
	// announcement is about to say something, and the words are the point.
	chimeLevel = 0.4
)

// Message is an announcement as it arrives: who it came from, what was said, and the saying of it.
//
// Audio is the point and text is the trimming. A device with a screen shows the words when there are
// any, and every device plays the voice — which is what makes this work on a Dot, where there is
// nothing to read. An announcement from an automation has text and no voice; one spoken into a
// device has voice and, when Home Assistant heard it too, text as well.
type Message struct {
	From string `json:"from"`
	Text string `json:"text"`

	// Voice is what was said, at the microphone's rate, empty for an announcement nobody spoke.
	Voice []int16 `json:"-"`

	// Kind is empty for an announcement. KindReminder and KindReminderStopped carry a reminder between
	// devices instead, with ID naming which one; they go to Reminded and ReminderStopped rather than
	// the screen. A device too old to know a kind shows the words as an announcement, which is the
	// right fallback for a reminder.
	Kind string `json:"-"`
	ID   string `json:"-"`
}

const (
	KindReminder        = "reminder"
	KindReminderStopped = "reminder-stopped"

	// KindPopupDismissed is an event's pop-up tapped away on another device, with ID naming the
	// event; it goes to PopupDismissed.
	KindPopupDismissed = "popup-dismissed"
)

type Feature struct {
	action *esphome.Action

	// once guards the advertiser, which outlives any one call to Run.
	once sync.Once

	mu    sync.Mutex
	last  Message
	until time.Time

	// recording is whether this device has its microphone open for an announcement now, for the
	// screen and the ring to say so: a microphone that is open and does not look it is the thing
	// people mind most.
	recording bool

	// cancel throws the recording in progress away and finish ends it and keeps it. Both are nil
	// when nothing is being recorded, so Finish and Cancel are safe to call at any time.
	cancel context.CancelFunc
	finish chan struct{}

	// Changed fires when something arrives or stops showing, or when this device starts or stops
	// recording one, so the screen redraws and the ring follows.
	Changed hook.Hook[struct{}]

	// Arrived fires once for each announcement taken, carrying it, for anything that wants the event
	// rather than the state: the ring's flash, and anything later that wants to keep them.
	Arrived hook.Hook[Message]

	// Reminded fires for a reminder another device sent here, and ReminderStopped for one stopped
	// elsewhere. Neither is an announcement: quiet hours do not apply and nothing is shown by this
	// package, since what a reminder does is the reminder's business.
	Reminded        hook.Hook[Message]
	ReminderStopped hook.Hook[Message]

	// PopupDismissed fires for an event's pop-up tapped away on another device, so it comes down here
	// too: whoever tapped it has seen it.
	PopupDismissed hook.Hook[Message]
}

var (
	once   sync.Once
	shared *Feature
)

func Get() *Feature {
	once.Do(func() {
		shared = &Feature{}
		shared.action = &esphome.Action{
			Name: "announce_house",
			Args: []esphome.Arg{{Name: "text", Type: esphome.ArgString}},
			// With words, it says them: an automation telling the house the washing is done. With
			// none, it opens the microphone and sends whoever is standing here, which is what a
			// person means by announcing and what an intent for "announce" should call.
			Run: func(c esphome.Call) (any, error) {
				if text := strings.TrimSpace(c.String("text")); text != "" {
					safe.Go("announce", func() { shared.Say(text) })
					return nil, nil
				}
				safe.Go("announce", func() { shared.Speak(context.Background(), FromAction) })
				return nil, nil
			},
		}
		web.Handle("/announce", "", announceOpen, shared.receive)
	})
	return shared
}

func (f *Feature) Name() string { return "announcements" }

func (f *Feature) Actions() []*esphome.Action { return []*esphome.Action{f.action} }

// announceOpen is whether this device takes announcements at all: only once the house has a word.
func announceOpen() bool { return config.Get().Home.HouseWord != "" }

// Showing is what is on the screen now, if anything.
func (f *Feature) Showing() (Message, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if time.Now().After(f.until) {
		return Message{}, false
	}
	return f.last, true
}

// receive takes an announcement from another device.
func (f *Feature) receive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "post an announcement", http.StatusMethodNotAllowed)
		return
	}
	// The body first: the signature covers it.
	raw, err := io.ReadAll(io.LimitReader(r.Body, mostAudio))
	if err != nil {
		http.Error(w, "that was not an announcement", http.StatusBadRequest)
		return
	}
	now := receiveNow()
	legacy, err := verify(r, config.Get().Home.HouseWord, raw, now)
	if errors.Is(err, errSkew) {
		slog.Info("announcement signed by another clock: sending ours back", "from", r.RemoteAddr)
		w.Header().Set(timeHeader, strconv.FormatInt(now.Unix(), 10))
		http.Error(w, "our clocks disagree", http.StatusConflict)
		return
	}
	if err != nil {
		slog.Warn("announcement refused", "from", r.RemoteAddr, "err", err)
		http.Error(w, "not this house", http.StatusForbidden)
		return
	}
	if legacy {
		noteLegacy(r)
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	m, err := decode(r)
	if err != nil {
		http.Error(w, "that was not an announcement", http.StatusBadRequest)
		return
	}
	m.From, m.Text = clip(m.From, 40), clip(m.Text, maxText)
	switch m.Kind {
	case KindReminder:
		if m.Text == "" || m.ID == "" {
			http.Error(w, "a reminder says something", http.StatusBadRequest)
			return
		}
		f.Reminded.Emit(m)
		w.WriteHeader(http.StatusNoContent)
		return
	case KindReminderStopped:
		f.ReminderStopped.Emit(m)
		w.WriteHeader(http.StatusNoContent)
		return
	case KindPopupDismissed:
		if legacy {
			// The old way of proving the house sends the word itself and carries no nonce: kept only
			// for the kinds devices sent before it was replaced, never for a new one.
			http.Error(w, "not this house", http.StatusForbidden)
			return
		}
		if !popupID(m.ID) {
			http.Error(w, "a pop-up names its event", http.StatusBadRequest)
			return
		}
		f.PopupDismissed.Emit(m)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if m.Text == "" && len(m.Voice) == 0 {
		http.Error(w, "an announcement says something", http.StatusBadRequest)
		return
	}
	f.show(m)
	w.WriteHeader(http.StatusNoContent)
}

// show puts an announcement on the screen and chimes for it, unless the house is meant to be quiet,
// in which case it is shown and not heard.
func (f *Feature) show(m Message) {
	f.mu.Lock()
	f.last, f.until = m, time.Now().Add(shows)
	f.mu.Unlock()

	f.Arrived.Emit(m)

	quiet := config.Quiet()
	slog.Info("announcement", "from", m.From, "words", m.Text != "", "seconds", seconds(m.Voice), "quiet", quiet)
	f.Changed.Emit(struct{}{})

	// In quiet hours it is shown and not heard. The screen holds it for its forty-five seconds either
	// way, which is how somebody walking past at midnight finds out what they missed.
	if quiet {
		return
	}
	safe.Go("announcement", func() { f.sound(m) })
}

// chimeAnnounce plays the announcement tone on p (a variable for tests, where no hardware drains p).
var chimeAnnounce = func(p *speaker.Player) { p.Chime(chimeLevel, speaker.AnnounceSound()...) }

// playVoiceClip plays a recorded voice clip on p (a variable for tests).
var playVoiceClip = func(p *speaker.Player, voice []int16) { p.PlayVoice(voice) }

// sound plays the chime and any recorded voice clip under one claim on the speaker so stopping an
// announcement stops all of it and whatever was playing is put back afterwards; text-only announcements
// hand off to Home Assistant's assist_satellite.announce right after the chime (#835 follow-up).
func (f *Feature) sound(m Message) {
	claim := speaker.Sound().ClaimSpeech("announcement", func(ctx context.Context, p *speaker.Player) error {
		chimeAnnounce(p)
		if len(m.Voice) == 0 {
			return nil
		}
		// The chime is still leaving the driver, and the two running together would be a chord.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(chimeTail):
		}
		playVoiceClip(p, m.Voice)
		return nil
	})
	<-claim.Done()
	if err := claim.Err(); err != nil {
		slog.Warn("playing an announcement failed", "from", m.From, "err", err)
		return
	}
	if !claim.Stopped() && len(m.Voice) == 0 && m.Text != "" {
		sayWords(m.Text)
	}
}

// sayWords asks Home Assistant to read a text-only announcement aloud on this device (wired by
// feature/remind). Without Home Assistant, or with service calls off, the chime and the screen are all
// there is.
var sayWords = func(string) {}

// SetSay wires how a text-only announcement is spoken aloud on this device.
func SetSay(fn func(string)) {
	if fn != nil {
		sayWords = fn
	}
}

// chimeTail is the gap between the chime and the voice: enough for one to finish, short enough that
// the two are heard as one event.
const chimeTail = 400 * time.Millisecond

// seconds is how long a clip runs, for the log.
func seconds(voice []int16) float64 {
	if len(voice) == 0 {
		return 0
	}
	return float64(len(voice)) / float64(mic.Rate)
}

// Say tells every other device in the house, and shows it here as well so the room it was sent from
// can see that it went. Text with no voice is an automation talking: the screens show it, and each
// device chimes and asks Home Assistant to say the words aloud on its speaker.
func (f *Feature) Say(text string) { f.send(Message{Text: clip(strings.TrimSpace(text), maxText)}) }

// Start is where a recording was asked for from.
type Start int

const (
	// FromScreen is the announce button: nothing was said first, so the prompt tone says when to
	// start.
	FromScreen Start = iota
	// FromAction is announce_house with no text. When this device is speaking or has just spoken,
	// that was the question and the recording starts as it ends, with no tone (#970); called cold, it
	// starts as the button does.
	FromAction
)

// Speak records whoever is standing at this device and sends that, which is the announcement people
// mean: a voice in every room, with nothing typed and nothing understood by anybody in between. A
// recording nobody spoke into is dropped rather than sent as a chime and silence.
func (f *Feature) Speak(ctx context.Context, from Start) {
	if config.Get().Home.HouseWord == "" {
		slog.Warn("nothing announced: this house has no word set, so nobody would take it")
		return
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	finish := make(chan struct{})

	// The recording is this call's from here, though the microphone may not open yet: one that waits
	// for the device to finish speaking is not recording, and does not look it.
	f.mu.Lock()
	busy := f.recording || f.cancel != nil
	if !busy {
		f.cancel, f.finish = cancel, finish
	}
	f.mu.Unlock()
	if busy {
		slog.Info("already recording an announcement")
		return
	}
	defer func() {
		f.mu.Lock()
		was := f.recording
		f.recording = false
		f.cancel, f.finish = nil, nil
		f.mu.Unlock()
		if was {
			f.Changed.Emit(struct{}{})
		}
	}()

	var how opening
	if from == FromAction {
		var ok bool
		if how, ok = afterQuestion(ctx); !ok {
			return
		}
	}

	f.mu.Lock()
	f.recording = true
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})

	voice := level(record(ctx, finish, how))
	chimeConfirm()
	if len(voice) == 0 {
		slog.Info("nothing was said, so nothing was announced")
		return
	}
	f.send(Message{Voice: voice})
}

// Finish ends the recording now and sends what was said, for somebody who has said their piece and
// does not want to stand there waiting to be timed out. Cancel ends it and throws it away.
//
// Both do nothing when nothing is being recorded. Between them they are the way off the recording
// screen: without one there was none, and the only way out was to stop talking and wait.
func (f *Feature) Finish() {
	f.mu.Lock()
	ch := f.finish
	f.finish = nil // a second Finish would close a closed channel
	f.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

// Cancel stops the recording and keeps none of it.
func (f *Feature) Cancel() {
	f.mu.Lock()
	cancel := f.cancel
	f.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Dismiss takes the announcement off the screen now.
//
// It is the way out of one. On a device with a strip an announcement can be waited out, but on a
// round face it has the whole screen, and forty-five seconds of not being able to reach anything is
// a long time to wait for something that has already been said.
func (f *Feature) Dismiss() {
	f.mu.Lock()
	showing := time.Now().Before(f.until)
	f.until = time.Time{}
	f.mu.Unlock()
	if showing {
		f.Changed.Emit(struct{}{})
	}
}

// Recording is whether this device is taking an announcement now, for the screen and the ring to say
// so: a microphone that is open and does not look it is the thing people mind most.
func (f *Feature) Recording() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.recording
}

// send pushes one to every peer at once and shows it here. Every device is told in parallel, so the
// house hears it together rather than room by room down a list.
func (f *Feature) send(m Message) {
	if m.Text == "" && len(m.Voice) == 0 {
		return
	}
	word := config.Get().Home.HouseWord
	if word == "" {
		slog.Warn("nothing announced: this house has no word set, so nobody would take it")
		return
	}
	m.From = config.Get().Device.Name
	peers := Peers()
	slog.Info("announcing", "text", activity.Said(m.Text), "seconds", seconds(m.Voice), "to", len(peers))
	deliver(word, peers, m)
	f.show(m)
}

// SendTo carries a reminder, its stopping, or a pop-up's dismissal to the devices named, or to every
// one for nil. It is not shown here: the sender already has it. Names are matched however they are
// cased, and one that is not in the house is logged and skipped.
func (f *Feature) SendTo(names []string, m Message) {
	word := config.Get().Home.HouseWord
	if word == "" {
		slog.Warn("not sent to other devices: this house has no word set", "kind", m.Kind)
		return
	}
	to := pick(Peers(), names)
	slog.Info("sending to other devices", "kind", m.Kind, "id", m.ID, "to", len(to))
	deliver(word, to, m)
}

// pick is the peers named, or all of them for nil.
func pick(all []Peer, names []string) []Peer {
	if names == nil {
		return all
	}
	var out []Peer
	for _, n := range names {
		i := slices.IndexFunc(all, func(p Peer) bool { return strings.EqualFold(p.Name, strings.TrimSpace(n)) })
		if i < 0 {
			slog.Warn("no device of that name in the house", "name", n)
			continue
		}
		if !slices.ContainsFunc(out, func(p Peer) bool { return p.Name == all[i].Name }) {
			out = append(out, all[i])
		}
	}
	return out
}

// deliver posts m to every one of to at once, so the house hears it together rather than room by
// room down a list.
func deliver(word string, to []Peer, m Message) {
	m.From = config.Get().Device.Name
	body, headers := encode(m)
	var wg sync.WaitGroup
	for _, p := range to {
		wg.Add(1)
		go func(p Peer) {
			defer wg.Done()
			if err := post(p, word, body, headers); err != nil {
				slog.Warn("not delivered", "to", p.Name, "kind", m.Kind, "err", err)
			}
		}(p)
	}
	wg.Wait()
}

func post(p Peer, word string, body []byte, headers map[string]string) error {
	ctx, cancel := context.WithTimeout(context.Background(), waitFor(len(body)))
	defer cancel()
	addr := net.JoinHostPort(p.Address, fmt.Sprint(p.Port))
	// Twice at most: the second time signed by the other device's clock, when it says ours is out.
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/announce", bytes.NewReader(body))
		if err != nil {
			return err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		req.Header.Set(authHeader, sign(word, http.MethodPost, "/announce", headers, body, time.Now().Add(offsetFor(addr))))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusConflict && try == 0 {
			if theirs, err := strconv.ParseInt(resp.Header.Get(timeHeader), 10, 64); err == nil {
				off := setOffset(addr, time.Until(time.Unix(theirs, 0)), time.Now())
				slog.Info("announce: signing by another device's clock", "device", p.Name, "off_by", off.Round(time.Second))
				continue
			}
		}
		refusedBy(p.Name, resp.StatusCode) // otherword.go
		if resp.StatusCode >= 300 {
			return fmt.Errorf("%s said %s", p.Name, resp.Status)
		}
		return nil
	}
}

// waitFor is how long telling one device may take, for a body of n bytes.
func waitFor(n int) time.Duration {
	return sendWait + time.Duration(n)*time.Second/sendRate
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		// Back to the start of a character, so a name is never cut through the middle of one.
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		return s[:n]
	}
	return s
}
