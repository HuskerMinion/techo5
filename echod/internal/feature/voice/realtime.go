package voice

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/llm"
	"github.com/HuskerMinion/techo5/echod/internal/lib/mcp"
	"github.com/HuskerMinion/techo5/echod/internal/lib/nowtext"
	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/tokens"
)

// Realtime voice: a slot chosen for it (config.WakeWord.Realtime) is answered by a speech-to-speech model
// at OpenAI, xAI or Google (lib/realtime), the voice going up as it is heard and the answer coming back
// as speech while it is made. It is a backend like the others, so everything that stops or holds a turn
// (the microphones taken, a call, a ring, the stop word, another wake) stops it, and its speech plays
// through the reply, under the same claim on the speaker, so whatever outranks a reply cuts it off.
//
// Every turn has a session of its own, opened at its start and closed at its end: nothing a turn read is
// in the next one's session, and the next turn's lockout starts clean because its session does. What the
// next one is told of the last exchanges, for a few minutes, has nothing a turn read in it either
// (realtime_memory.go).
//
// The model may call the device's own tools and, with a token for it, Home Assistant's (its MCP server),
// every call under the same lockout as the assistant's own (feature/assistant's TurnGate): once a turn
// has read outside words, nothing that changes anything runs in it. A Home Assistant tool changes
// something unless it is known to only look things up, and brings outside words in unless it is one of
// Home Assistant's own intents that do not (bringsOutsideWords), or one the owner has listed as only acting
// in the house (config.Realtime.HouseTools): a house whose Assist tools are scripts could otherwise do one
// thing a wake word, since the first script would hold back the next.
//
// Every session is held to a turn's length (realtimeTurn) and the day's minutes (config.Realtime), which
// the provider bills by.
//
// A Home Assistant tool is waited for haToolWait at most (#1084). One still running then - a script that
// waits on a car or a lock, say, which can take a minute - is answered for now as still running, so the
// model can say so rather than wait in silence or give up on it, and the call goes on in the background
// up to haCallCap: Home Assistant stops a script whose caller hangs up (its web server cancels the
// request, and with it the blocking script call), so the call is held open, whatever becomes of the
// session, for the script to finish. How it finished is logged, and told to the model with the next thing
// said in the same session (a follow-up), if there is one; a session that has ended is not reopened for it.
//
// An add-on's command (assistant1, #1191) is waited for the same way, addonLate more in the background.
//
// A call the model makes before the person has finished speaking is not run, whatever it is (#1496): Gemini
// was seen to call a script with the last request's arguments seconds before the end of speech. It is
// answered so once they have finished (early), and the model then goes by all that was said.
//
// A model chosen by name can be refused, retired or with its quota used up, where the provider's own would
// answer: the turn's session is then opened again with that one (instead, #1272), and what was said so far
// goes to it. Gemini refuses a retired model while the session is set up, but a used-up quota at times only a
// second after it, so what is said is kept until the chosen model begins to answer. Any other failure, a bad
// key or a lost connection, ends the turn.
//
// A session opens with the instructions and every function, at each wake word, and the provider counts them
// as text going into its first answer. How large they are is logged as the session opens (sessionSize), with
// about how many tokens that is (lib/tokens); what the provider says it counted is logged once it has
// answered (startCounted), and Home Assistant's tools, the most of it, when their list changes (measureHA).
// Nothing is sent differently for any of it, and no text is logged: sizes and tools' names only.

// ToolGate is one turn's lockout, as feature/assistant makes it (SetRealtime).
type ToolGate interface {
	Tools() []llm.Tool
	Run(call llm.ToolCall) string
	// Addon is a call to an add-on's command: ok is whether it is one, and run, nil when it is refused in
	// the words given, runs it until ctx ends.
	Addon(call llm.ToolCall) (run func(ctx context.Context) (out string, failed bool), refused string, ok bool)
	Allow(readOnly bool) (ok bool, refused string)
	Saw(outside bool)
	// LooksUp is whether one of the device's own tools only looks something up, or may: an add-on's command.
	LooksUp(name string) bool
	EndRound()
	// Read is whether the turn has read outside words, which decides what of it a later session is told.
	Read() bool
}

var (
	newGate      func() ToolGate
	instructions = func(now time.Time) string {
		return "You are a voice assistant on a smart speaker. Answer briefly. " + nowtext.Said(now)
	}
)

// SetRealtime is feature/assistant handing realtime voice its lockout and its instructions, as SetThink
// hands the direct pipeline its thinking: it imports this package, so this one cannot import it. The
// instructions are made for the time given, the session's opening (#1089).
func SetRealtime(gate func() ToolGate, instr func(now time.Time) string) {
	newGate, instructions = gate, instr
}

const (
	// realtimeTurn is the longest one turn's session may run, whatever happens in it.
	realtimeTurn = 5 * time.Minute
	// realtimePreroll is the most speech kept while the session opens: what is said meanwhile is sent once
	// it is open.
	realtimePreroll = 16000 * 15
	// mcpWithin is how long Home Assistant has to list its tools, or to open the session a call is made in.
	mcpWithin = 15 * time.Second
	// maxLate is the most outcomes of calls that finished after their answer kept for one session.
	maxLate = 8

	// What a Home Assistant tool may bring to the provider: its description, its parameters (as JSON),
	// and what a call answers; past these a description and an answer are cut, a tool is left out.
	maxToolDescription = 1 << 10
	maxToolSchema      = 4 << 10
	maxToolResult      = 32 << 10

	// heldSeconds is how much of an answer to what may be only a stop is held back for more words to come
	// (rtTurn.held).
	heldSeconds = 1

	// addonLate is how long an add-on's command is waited for in the background, once haToolWait has passed.
	addonLate = 60 * time.Second

	// Home Assistant's tool list is kept, so a turn does not wait on it: asked again in the background
	// once it is haStale, and waited for only on the first turn, haFirst at most.
	haStale = 2 * time.Minute
)

// haFirst is how long the first turn waits for Home Assistant's tools; a variable for the tests.
var haFirst = 3 * time.Second

var (
	// haToolWait is how long the model's turn waits for a Home Assistant tool, or an add-on's command,
	// before it is answered that the call is still running (#1084): long enough for any call that does something at once, short of
	// a silence that sounds like a hang.
	haToolWait = 10 * time.Second
	// haCallCap is how long a Home Assistant tool call is held open, in the background once haToolWait has
	// passed. Home Assistant's MCP server ends any request at 60 seconds (TIMEOUT in
	// homeassistant/components/mcp_server/http.py), stopping the script with it; this is past that, so it
	// is Home Assistant's own limit that ends a call, and its answer that is logged.
	haCallCap = 90 * time.Second
)

// refusedWithin is how long a write that failed waits to hear whether the model was refused: the provider's
// close ends the writes a moment before its reason is read; a variable for the tests.
var refusedWithin = time.Second

// stillRunning is a Home Assistant tool's answer when it has not finished within haToolWait.
const stillRunning = "still running: Home Assistant has not finished this yet. Some actions take a minute " +
	"or more, and it carries on in the background. Tell the user it is under way and has not finished yet; " +
	"do not say that it worked or that it failed. If it finishes while you are still talking with the " +
	"user, you will be told how it went."

// tooEarly is the answer to a call made before the person had finished speaking.
const tooEarly = "refused: nothing was done. You called this before the user had finished speaking. Go by all " +
	"that the user has said now, and call what it asks for, with its own arguments."

// addonRunning is the same for an add-on's command.
const addonRunning = "still running: the add-on has not finished this yet, and it carries on in the " +
	"background. Tell the user it is under way and has not finished yet; do not say that it worked or that " +
	"it failed. If it finishes while you are still talking with the user, you will be told how it went."

// slowTool is a kind of tool that can outlast haToolWait: what the log and the model's late note call it,
// and what it is answered with while it runs.
type slowTool struct{ what, running string }

var (
	haTool    = slowTool{"Home Assistant tool", stillRunning}
	addonTool = slowTool{"add-on command", addonRunning}
)

// readOnlyTools are Home Assistant's tools known to only look things up, by their names up to 2026.11 and
// from 2026.12 on, which puts the integration a tool comes from in front of it (#1335).
var readOnlyTools = map[string]bool{"GetLiveContext": true, "GetDateTime": true,
	"homeassistant__GetLiveContext": true, "llm__GetDateTime": true}

// intentPrefixes are the integrations of Home Assistant's own whose tools are its own intents, as they stand
// in front of the name from 2026.12 on (light__HassLightSet). Only these: a script (script__), a sentence of
// the user's own (intent_script__), an integration from elsewhere and another MCP server's tools have a
// prefix too, and any of them could call a tool of theirs Hass something.
var intentPrefixes = map[string]bool{"climate": true, "fan": true, "humidifier": true, "intent": true,
	"lawn_mower": true, "light": true, "media_player": true, "todo": true, "vacuum": true}

// broadcastTool is HassBroadcast's name from 2026.12 on: it is no longer one of the intents.
const broadcastTool = "assist_satellite__broadcast"

// outsideWords is part of a tool's name that says it brings outside words into a turn, whatever else is
// true of it.
var outsideWords = []string{"calendar", "todo", "search", "web", "news", "feed", "mail", "message", "weather"}

type rtBackend struct {
	post func(event)

	// dial opens a session; mcpFor is Home Assistant's tools, or nil; both replaced in tests.
	dial   func(ctx context.Context, c realtime.Config) (rtSession, error)
	mcpFor func(token string) mcpClient
	now    func() time.Time

	// ha is Home Assistant's tools as last listed, for the token they were listed with.
	haMu      sync.Mutex
	haList    []mcp.Tool
	haLeft    mcp.Left // what that listing left out
	haToken   string
	haAt      time.Time
	haBusy    bool
	haUpdated chan struct{} // closed when a listing under way is done
	haLogged  haMeasure     // the list as it was last logged (measureHA)

	mu      sync.Mutex
	turn    *rtTurn // the open turn, or none
	gen     int     // which turn's events are wanted
	preroll []int16
	ended   bool   // the speaker finished before the session was open
	phrase  string // the wake word the turn was opened with, which a stop may be said to (stopAlone)

	// mem is the last exchanges, oldest first, for the next wake word's session (realtime_memory.go):
	// the last ended at memAt, under the settings memFor. memDrop lets them go when their time is up, if
	// they are still the ones it was set for (memGen).
	mem     []*exchange
	memAt   time.Time
	memFor  memSettings
	memGen  int
	memDrop *time.Timer

	// counting is the turns' minutes being counted (closeLocked), off the conversation's goroutine.
	counting sync.WaitGroup
}

// rtTurn is one turn's session and what goes with it, for as long as it is open.
//
// What goes to the session is sent under send, never under the backend's mu: a write can wait on the
// network, and Stop, which the conversation calls on its own goroutine, needs only mu, and closes the
// session, which ends any write waiting.
type rtTurn struct {
	gen    int
	send   sync.Mutex
	sess   rtSession
	at     time.Time // when the session opened, for the day's count
	gate   ToolGate  // this turn's lockout, never swapped
	tools  map[string]mcp.Tool
	token  string          // Home Assistant's, for its tools' calls
	house  map[string]bool // the owner's house tools as the turn opened; a list changed since is the next turn's
	cap    *time.Timer
	ends   time.Time       // when cap ends it
	saying strings.Builder // the words of the item being said
	said   string          // the words of the items before it (itemSaid)
	spoke  bool            // audio of the answer has gone to the reply
	// rater brings the answer's audio, which arrives in pieces at from, to the rate it plays at, to. Only
	// the pump touches them; nil between answers.
	rater    *media.VoiceRater
	from, to int
	// repeat holds what may be the answer said again after a tool call (realtime_repeat.go); only the pump
	// touches it.
	repeat *repeat
	// looked is whether a call of this answer looked something up or failed (called); the pump's too.
	looked bool
	// late is how calls answered as still running finished, under the backend's mu: told to the model
	// with the next end of speech in this session (End).
	late []string
	// early is the calls made before the person had finished speaking, which are not run, kept to be
	// answered as they finish (End); finished is whether they have, until the next follow-up's speech. Both
	// under the backend's mu.
	early    []realtime.Event
	finished bool
	// ran is whether a call has been run since the model was last told to go on; the pump's.
	ran bool
	// day is the local date the model was last told (nowtext.Day), under the backend's mu: a follow-up
	// in the same session after midnight tells it the new one (End, #1089).
	day string
	// cfg is what the session was opened with, its instructions made at told.
	cfg  realtime.Config
	told time.Time
	// chosen is whether the model was chosen by name and may still be refused, which it may until it begins
	// to answer; under the backend's mu, as gone, which is closed once it was and another session has the
	// turn. What is said goes on being kept (preroll, ended) for as long.
	chosen bool
	gone   chan struct{}
	// refused is the chosen model this session's stands in for, until it is logged that this one answered.
	refused string
	// heard is whether what was said has been posted, and again whether the refused session had posted it, so
	// this one's first is the same said twice. Only the pump touches them.
	heard, again bool
	// words is what was heard, and whole whether that is all of it: Gemini writes it down as it goes, and is
	// still at it when its answer begins. phrase is the wake word's. Only the pump touches them, as held.
	words, phrase string
	whole         bool
	// answered is whether an answer has ended in this session, so that what is heard may be late (overdue).
	answered bool
	// held is the answer to what is only a stop so far ("stop", "aus"), kept from being spoken: said to one,
	// "What should I turn off?" is the opposite of what was asked for. More words let it go.
	held []int16
	// under is realtime voice's settings as the turn was opened (settingsOf): what it remembers is kept
	// under them. Not cfg, which has no model in a session that stands in for a refused one.
	under memSettings
	// ex is the exchange under way, for what a later session is told (realtime_memory.go). kept is the
	// last one remembered, whose transcript may come after its answer. readBefore is whether the session
	// had read outside words before this exchange began. All three are the pump's.
	ex         exchange
	kept       *exchange
	readBefore bool
	// asked, under the backend's mu, is whether speech has ended since the last answer: what is heard
	// from then on is the next exchange's.
	asked bool
	// about is about how many tokens the session opened with (sessionSize), and counted whether what the
	// provider counted for its first answer was logged, or that answer is over. Only the pump touches them
	// once it runs.
	about   int
	counted bool
}

// stopped is whether what was heard is only a stop, as far as it is known.
func (t *rtTurn) stopped() bool { return stopAlone(t.words, t.phrase) }

// answer is the answer's words so far, every item of it, under the backend's mu.
func (t *rtTurn) answer() string {
	return strings.TrimSpace(t.said + " " + strings.TrimSpace(t.saying.String()))
}

// itemSaid is an item of the answer said whole, under the backend's mu: "Let me check." before a call is
// one, and what is said after the call is another that follows it, not one in its place.
func (t *rtTurn) itemSaid() {
	t.said = t.answer()
	t.saying.Reset()
}

type rtSession interface {
	StartOfSpeech() error
	Audio([]int16) error
	EndOfSpeech() error
	ToolResult(callID, name, output string) error
	Note(text string) error
	Continue() error
	Events() <-chan realtime.Event
	Close() error
}

type mcpClient interface {
	Start(ctx context.Context) error
	Tools(ctx context.Context) ([]mcp.Tool, mcp.Left, error)
	Call(ctx context.Context, name string, args map[string]any) (string, bool, error)
}

func newRealtime(post func(event)) *rtBackend {
	return &rtBackend{
		post: post,
		dial: func(ctx context.Context, c realtime.Config) (rtSession, error) { return realtime.Dial(ctx, c) },
		mcpFor: func(token string) mcpClient {
			addr := hass.Get().Address()
			if token == "" || addr == "" {
				return nil
			}
			return mcp.New(addr+"/api/mcp", token)
		},
		now: time.Now,
	}
}

func (r *rtBackend) Name() string { return "realtime" }

// Ready is whether realtime voice is set up, and has minutes left today.
func (r *rtBackend) Ready() bool {
	rc := config.Get().Realtime
	return rc.Ready() && rc.SecondsLeft(r.now()) > 0
}

// Start opens a turn: a session of its own, opened meanwhile, with what is said until it is open kept to
// send then.
func (r *rtBackend) Start(phrase string) error { return r.startFrom(-1, phrase) }

// generation is the turn now, for startFrom.
func (r *rtBackend) generation() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gen
}

// startFrom is Start for a turn opened at generation gen (any, for less than none): the conversation
// queues the start while it stops a turn at once (Stop), and a turn stopped before its start ran opens
// nothing, where it would hold a session open, its minutes counted, until the turn's time ran out.
func (r *rtBackend) startFrom(gen int, phrase string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if gen >= 0 && gen != r.gen {
		slog.Debug("realtime: a start for a turn already over, not opened")
		return nil
	}
	r.closeLocked()
	r.gen++
	r.preroll, r.ended, r.phrase = nil, false, phrase
	opening := r.gen
	safe.Go("realtime open", func() { r.open(opening, phrase) })
	return nil
}

// resume keeps the session the last turn opened, for a follow-up that carries the conversation (#487): its
// context, tools and lockout stay, and the day's minutes go on counting from when it opened. gen is the
// turn's generation when the conversation queued the resume; a Stop since (a cancel, another wake, the cap
// or a failure) has moved it on, and then this opens nothing, as a stale startFrom does, rather than dial a
// session with no turn behind it. It opens a fresh one only where the turn still stands but its session is
// gone - a branch the cap and failure paths, which end the turn, leave all but unreachable.
func (r *rtBackend) resume(gen int) error {
	r.mu.Lock()
	if gen != r.gen {
		r.mu.Unlock()
		slog.Debug("realtime: a resume for a turn already over, not opened")
		return nil
	}
	if r.turn != nil {
		t := r.turn
		t.finished = false
		r.mu.Unlock()
		slog.Info("realtime: keeping the session open for the follow-up")
		t.send.Lock()
		err := t.sess.StartOfSpeech()
		t.send.Unlock()
		return err
	}
	phrase := r.phrase
	r.mu.Unlock()
	return r.startFrom(gen, phrase)
}

// remaining is how long the open session may still run, zero with none.
func (r *rtBackend) remaining() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.turn == nil {
		return 0
	}
	return max(r.turn.ends.Sub(r.now()), 0)
}

// open gathers turn gen's tools and opens its session.
func (r *rtBackend) open(gen int, phrase string) {
	rc := config.Get().Realtime
	var gate ToolGate
	if newGate != nil {
		gate = newGate()
	}
	t := &rtTurn{gen: gen, gate: gate, tools: map[string]mcp.Tool{}, token: rc.MCPToken, under: settingsOf(rc),
		phrase: phrase}
	if len(rc.HouseTools) > 0 {
		t.house = make(map[string]bool, len(rc.HouseTools))
		for _, name := range rc.HouseTools {
			t.house[name] = true
		}
	}

	var fns []realtime.Function
	seen := map[string]bool{}
	if gate != nil {
		for _, d := range gate.Tools() {
			seen[d.Name] = true
			fns = append(fns, realtime.Function{Name: d.Name, Description: d.Description, Parameters: d.Parameters})
		}
	}
	for _, ht := range r.haTools(rc.MCPToken) {
		// A name the device's own tools or another of Home Assistant's has is left out: two of a
		// name could not be told apart, and a provider refuses a session with both.
		if seen[ht.Name] {
			slog.Info("realtime: a Home Assistant tool left out: its name is taken", "name", ht.Name)
			continue
		}
		fn, ok := haFunction(ht)
		if !ok {
			slog.Info("realtime: a Home Assistant tool left out: its parameters are too long", "name", ht.Name)
			continue
		}
		seen[ht.Name] = true
		t.tools[ht.Name] = ht
		fns = append(fns, fn)
	}

	t.told = r.now()
	t.cfg = realtime.Config{
		Provider: rc.Provider, Key: rc.Key, Endpoint: rc.Endpoint, Model: rc.Model, Voice: rc.Voice,
		Instructions: instructions(t.told), Functions: fns,
	}
	// The provider's own model, chosen by its name, has no other to stand in for it.
	if rc.Model != "" && strings.TrimPrefix(rc.Model, "models/") != realtime.DefaultModel(rc.Provider) {
		t.chosen, t.gone = true, make(chan struct{})
	}
	r.connect(t)
}

// connect dials a turn's session, its tools gathered, and holds it to the turn's time.
func (r *rtBackend) connect(t *rtTurn) {
	gen := t.gen
	r.mu.Lock()
	if r.gen != gen {
		r.mu.Unlock()
		return
	}
	// The last exchanges go in as the session is set up. One that stands in for a refused one is told them
	// again, being new as well.
	earlier, exchanges := r.recall(t)
	t.cfg.Earlier = earlier
	r.mu.Unlock()
	sess, err := r.dial(context.Background(), t.cfg)
	r.mu.Lock()
	if r.gen != gen {
		r.mu.Unlock()
		if sess != nil {
			_ = sess.Close()
		}
		return
	}
	if err != nil {
		r.mu.Unlock()
		if r.instead(t, err) {
			return
		}
		slog.Warn("realtime: the session could not be opened", "provider", t.cfg.Provider, "err", err)
		r.post(event{kind: evError, code: "realtime-failed", msg: err.Error()})
		return
	}
	t.sess, t.at, t.day = sess, r.now(), nowtext.Day(t.told)
	limit := min(realtimeTurn, time.Duration(config.Get().Realtime.SecondsLeft(t.at))*time.Second)
	t.ends = t.at.Add(limit)
	t.cap = time.AfterFunc(limit, func() {
		r.mu.Lock()
		stale := r.gen != gen
		r.mu.Unlock()
		if stale {
			return
		}
		slog.Warn("realtime: the turn ran past its time, or the day's minutes", "limit", limit.Round(time.Second))
		_ = r.Stop()
		r.post(event{kind: evError, code: "realtime-limit", msg: "realtime voice reached its time limit"})
	})
	// What was said while it opened goes first, and the end of speech after it, before anything sent from
	// now on: the turn is published with its send lock held, so a frame arriving meanwhile waits behind
	// them, and the lock that Stop needs is let go before anything is written.
	pre, ended := r.preroll, r.ended
	if !t.chosen {
		r.preroll, r.ended = nil, false
	}
	t.finished = ended
	t.send.Lock()
	r.turn = t
	r.mu.Unlock()
	if len(pre) > 0 {
		_ = sess.Audio(pre)
	}
	if ended {
		_ = sess.EndOfSpeech()
	}
	t.send.Unlock()
	// Open is not yet taken: OpenAI answers the setup a moment later, which is logged then (Accepted), or
	// refuses it, which fails the session. Its size is told here, once what was said has gone, so that
	// nothing waits for the telling.
	instr, tools, about := sessionSize(t.cfg)
	t.about = about
	slog.Info("realtime: session open", "provider", t.cfg.Provider, "model", t.model(), "functions", len(t.cfg.Functions),
		"instructions_chars", instr, "tools_chars", tools, "about_tokens", about)
	recalled(exchanges)
	// The local date and time the model was told, to tell its answers from the device's clock (#1089).
	slog.Info("realtime: told the model the local time", "now", nowtext.Stamp(t.told))
	safe.Go("realtime events", func() { r.pump(t) })
}

// model is the name of the model a turn's session is with, for the log.
func (t *rtTurn) model() string {
	if t.cfg.Model != "" {
		return t.cfg.Model
	}
	return realtime.DefaultModel(t.cfg.Provider)
}

// instead opens a turn's session again with the provider's own model, when err is the provider refusing the
// chosen one before it had begun to answer. It answers whether there is nothing more to do about err; any
// other failure is the caller's to say.
func (r *rtBackend) instead(t *rtTurn, err error) bool {
	var refused *realtime.Refused
	if !errors.As(err, &refused) {
		return false
	}
	r.mu.Lock()
	if over := r.gen != t.gen; over || !t.chosen {
		r.mu.Unlock()
		return over
	}
	close(t.gone)
	r.closeLocked() // where it had opened: with no turn open, what is said is kept again
	r.mu.Unlock()

	own := &rtTurn{gen: t.gen, gate: t.gate, tools: t.tools, token: t.token, house: t.house, cfg: t.cfg,
		told: t.told, refused: t.cfg.Model, again: t.heard, under: t.under, readBefore: t.readBefore,
		phrase: t.phrase}
	own.cfg.Model = ""
	own.ex.heard = t.ex.heard // its own first transcript is the same said twice, and may not come
	slog.Warn("realtime: the provider refused the chosen model, trying its own",
		"provider", own.cfg.Provider, "refused", own.refused, "trying", own.model(), "err", err)
	r.connect(own)
	return true
}

// stand has a turn's model stay, chosen or not: nothing is kept for another any longer. With r.mu held.
func (r *rtBackend) stand(t *rtTurn) {
	if t.chosen {
		t.chosen = false
		r.preroll, r.ended = nil, false
	}
}

// answering is something of an answer from a turn's model: it was not refused. Once a model that stands in for
// a refused one answers, both are logged, since the one that answered may cost more.
func (r *rtBackend) answering(t *rtTurn) {
	r.mu.Lock()
	if r.turn == t { // or what is kept by now is the next turn's
		r.stand(t)
	}
	r.mu.Unlock()
	if t.refused != "" {
		slog.Warn("realtime: the provider's own model answered, not the chosen one", "answered", t.model(), "refused", t.refused)
		t.refused = ""
	}
}

// unsent is what a write to a turn's session came to: its error, or nothing where the model was refused, since
// what was to be sent is kept and goes to the session opened instead.
func (r *rtBackend) unsent(t *rtTurn, err error) error {
	if err == nil {
		return nil
	}
	r.mu.Lock()
	wait := t.chosen && r.turn == t
	r.mu.Unlock()
	if wait {
		select {
		case <-t.gone:
		case <-time.After(refusedWithin):
		}
	}
	select {
	case <-t.gone:
		return nil
	default:
		return err
	}
}

// sending is the open turn, to send to under its send lock, or nil while none is open. What is sent is kept
// while there is none, and while the open one's model may still be refused.
func (r *rtBackend) sending(keep func()) *rtTurn {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.turn == nil || r.turn.chosen {
		keep()
	}
	return r.turn
}

// Audio sends a frame of the microphone, or keeps it while the session opens.
func (r *rtBackend) Audio(frame []byte) error {
	pcm := make([]int16, len(frame)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(frame[2*i:]))
	}
	t := r.sending(func() {
		if len(r.preroll)+len(pcm) <= realtimePreroll {
			r.preroll = append(r.preroll, pcm...)
		} else if r.turn != nil {
			r.stand(r.turn) // more was said than is kept: another model would answer half of it
		}
	})
	if t == nil {
		return nil
	}
	t.send.Lock()
	defer t.send.Unlock()
	return r.unsent(t, t.sess.Audio(pcm))
}

// End says the speaker has finished: the answer is asked for.
func (r *rtBackend) End() error {
	t := r.sending(func() { r.ended = true })
	if t == nil {
		return nil
	}
	r.mu.Lock()
	t.asked, t.finished = true, true
	late, early := t.late, t.early
	t.late, t.early = nil, nil
	// A session kept for a follow-up can outlast local midnight (a turn's session runs up to
	// realtimeTurn): the new date goes in with this end of speech, before the answer (#1089).
	prevDay, dateNote := t.day, ""
	if now := r.now(); nowtext.Day(now) != t.day {
		t.day = nowtext.Day(now)
		dateNote = nowtext.Changed(now)
		late = append(late, dateNote)
		slog.Info("realtime: the date changed in the session, told the model", "now", nowtext.Stamp(now))
	}
	r.mu.Unlock()
	t.send.Lock()
	defer t.send.Unlock()
	// How a call that was still running finished, and a new date, go in before the turn's end, so the
	// answer has them.
	// A note the provider had no open turn for (Gemini outside an activity) was not sent: it is kept, and
	// the day is not counted as told, so the next end of speech tries again.
	var held []string
	for _, n := range late {
		if err := t.sess.Note(n); err != nil {
			if errors.Is(err, realtime.ErrNoteHeld) {
				held = append(held, n)
				continue
			}
			slog.Warn("realtime: a note could not be told to the model", "err", err)
		}
	}
	if len(held) > 0 {
		r.mu.Lock()
		for _, n := range held {
			if dateNote != "" && n == dateNote {
				t.day = prevDay
				continue
			}
			if len(t.late) < maxLate {
				t.late = append(t.late, n)
			}
		}
		r.mu.Unlock()
	}
	// What was called too early is answered right before the end, so the model takes it up with all that was
	// said. Not as it was called: it would go on while the person speaks.
	for _, e := range early {
		_ = t.sess.ToolResult(e.CallID, e.Name, tooEarly)
	}
	return r.unsent(t, t.sess.EndOfSpeech())
}

// early keeps a call made before the person had finished speaking, to be answered when they have (End), or
// answers it now if they have by this time. It is not run.
func (r *rtBackend) early(t *rtTurn, e realtime.Event) {
	slog.Warn("realtime: a tool called before the end of speech, not run", "name", e.Name, "args", activity.Said(e.Args))
	r.mu.Lock()
	finished := t.finished
	if !finished {
		t.early = append(t.early, e)
	}
	r.mu.Unlock()
	if finished {
		t.send.Lock()
		_ = t.sess.ToolResult(e.CallID, e.Name, tooEarly)
		t.send.Unlock()
	}
}

// Stop ends the turn's session at once, and what it was saying with it. Safe from any goroutine.
func (r *rtBackend) Stop() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gen++
	r.closeLocked()
	r.preroll, r.ended = nil, false // kept for a second session (instead), which a turn stopped has none of
	return nil
}

// closeLocked closes the turn's session and counts its minutes, with r.mu held.
func (r *rtBackend) closeLocked() {
	t := r.turn
	r.turn = nil
	if t == nil {
		return
	}
	if t.cap != nil {
		t.cap.Stop()
	}
	_ = t.sess.Close()
	now := r.now()
	secs := int(now.Sub(t.at).Round(time.Second) / time.Second)
	// Written on a goroutine of its own: the file is written and synced, and this runs on the
	// conversation's goroutine. Each count adds to the day's as it stands, whichever is written first.
	r.counting.Add(1)
	safe.Go("realtime minutes", func() {
		defer r.counting.Done()
		if err := config.Set().Realtime().Used(max(secs, 1), now); err != nil {
			slog.Warn("realtime: the day's minutes could not be counted", "err", err)
		}
	})
	slog.Info("realtime: session closed", "seconds", secs)
}

// current is whether t is still the open turn.
func (r *rtBackend) current(t *rtTurn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.turn == t && r.gen == t.gen
}

// pump turns the turn's session's events into the conversation's, until it closes.
func (r *rtBackend) pump(t *rtTurn) {
	for e := range t.sess.Events() {
		if !r.current(t) {
			return
		}
		switch {
		case e.Kind == realtime.Heard, e.Kind == realtime.Empty, e.Kind == realtime.Failed,
			e.Kind == realtime.Accepted, e.Kind == realtime.Counted:
			// None of an answer: OpenAI can write down what was said and then refuse the model.
		case e.Early, e.Kind == realtime.Calls && !t.ran:
			// Nor is a call made before the speech ended: the model can still be refused, and another is
			// then to have all of the speech.
		default:
			r.answering(t)
		}
		switch e.Kind {
		case realtime.Heard:
			slog.Info("realtime: heard", "text", activity.Said(e.Text))
			if !r.overdue(t) {
				t.words, t.whole = e.Text, true
			}
			r.hears(t, e.Text)
			if t.again {
				t.again = false
				continue
			}
			t.heard = true
			r.postFor(t, event{kind: evHeard, text: strings.TrimSpace(e.Text)})
		case realtime.Saying, realtime.Said:
			if r.overdue(t) {
				// Gemini's words can come after the end of their turn: the answer has been told, and
				// these alone would take its place on the screen, and start the next one.
				continue
			}
			if e.Heard != "" {
				t.words = e.Heard // before any of the answer is shown: a stop's is not
			}
			whole := e.Kind == realtime.Said
			if r.holdWords(t, e.Text, whole) {
				continue
			}
			r.mu.Lock()
			if whole {
				t.saying.Reset()
			}
			t.saying.WriteString(e.Text)
			if whole {
				t.itemSaid()
			}
			r.mu.Unlock()
			r.progress(t)
		case realtime.Audio:
			if e.Text != "" {
				t.words = e.Text
			}
			// A stop comes before a repeat: its answer is not spoken, said again or not.
			if t.stopped() {
				t.held = append(t.held, t.voice(e.PCM, e.Rate)...)
				if t.whole || len(t.held) >= heldSeconds*t.to {
					r.over(t)
					return
				}
				continue
			}
			r.letGo(t)
			if r.holdAudio(t, e.PCM, e.Rate) {
				continue
			}
			r.speak(t, t.voice(e.PCM, e.Rate))
		case realtime.Call:
			if e.Early {
				r.early(t, e)
				continue
			}
			t.ran = true
			r.calling(t)
			before := t.hasRead()
			out := r.call(t, e.Name, e.Args)
			t.called(e.Name, out)
			t.keepCall(e.Name, e.Args, out, before)
			t.send.Lock()
			_ = t.sess.ToolResult(e.CallID, e.Name, out)
			t.send.Unlock()
		case realtime.Accepted:
			slog.Info("realtime: session accepted", "after", r.now().Sub(t.at).Round(time.Millisecond))
		case realtime.Counted:
			t.startCounted(e.TextTokens, e.CachedTokens)
		case realtime.Calls:
			t.counted = true // before what follows: a call made too early has its result in the next count as well
			if !t.ran {
				continue // all too early: the end of speech asks for the answer
			}
			t.ran = false
			r.mu.Lock()
			t.itemSaid()
			r.mu.Unlock()
			// Every call of the response is answered (each was, as it came): one request to go on.
			t.send.Lock()
			_ = t.sess.Continue()
			t.send.Unlock()
		case realtime.Empty:
			// Nothing was heard: the turn ends as any turn that heard nothing does.
			r.postFor(t, event{kind: evHeard, text: ""})
			r.postFor(t, event{kind: evRunEnd})
		case realtime.Done, realtime.Interrupt:
			t.counted = true
			if e.Kind == realtime.Interrupt {
				t.repeat = nil // the answer held was taken back
			}
			if len(t.held) > 0 && t.stopped() {
				r.over(t)
				return
			}
			r.finish(t)
		case realtime.Failed:
			if r.instead(t, e.Err) {
				return
			}
			slog.Warn("realtime: the session failed", "err", e.Err)
			if !r.current(t) {
				return
			}
			_ = r.Stop()
			r.post(event{kind: evError, code: "realtime-failed", msg: errorText(e.Err)})
			return
		}
	}
}

// progress tells the conversation the answer's words so far, unless what was heard is only a stop, whose
// answer is neither spoken nor shown (letGo tells them if it goes on).
func (r *rtBackend) progress(t *rtTurn) {
	if t.stopped() {
		return
	}
	r.mu.Lock()
	said := t.answer()
	r.mu.Unlock()
	if said != "" {
		r.postFor(t, event{kind: evReplyProgress, text: said})
	}
}

// overdue is whether a transcript that comes now is of the exchange that has just been answered: OpenAI's can come
// after its answer. Until speech ends again it is not the next one's, as in hears: a "stop" among them says nothing
// of the follow-up.
func (r *rtBackend) overdue(t *rtTurn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return t.answered && !t.asked
}

// letGo has what was held of the answer spoken, and its words shown.
func (r *rtBackend) letGo(t *rtTurn) {
	if len(t.held) == 0 {
		return
	}
	r.progress(t)
	if t.repeat != nil {
		r.letOut(t) // held before it
	}
	r.speak(t, t.held)
	t.held = nil
}

// over ends a turn, and the conversation with it, that was only a stop: the answer is not spoken. What the
// model did about it before it spoke (stopped the music, a timer) is done. The conversation closes the session.
func (r *rtBackend) over(t *rtTurn) {
	if !t.whole && !t.again {
		slog.Info("realtime: heard", "text", activity.Said(t.words))
		r.postFor(t, event{kind: evHeard, text: t.words})
	}
	r.postFor(t, event{kind: evStopped})
}

// startCounted logs what the provider counted going into the session's first answer: the instructions and
// the functions, as it counts them and bills them, beside what the device took them to be. Only the first
// answer's count is the opening's: a later one has the conversation in it, so nothing is logged for a
// session whose first answer came without one, and of several with the first answer the first is taken.
// A session told the last exchanges as it opened (recall) has that note in the provider's count, as text,
// and not in the device's, which is of the instructions and the functions alone.
// The log calls it measured, as against the device's "about": it is the provider's own number.
func (t *rtTurn) startCounted(text, cached int) {
	if t.counted {
		return
	}
	t.counted = true
	factor := 0.0
	if t.about > 0 {
		factor = math.Round(100*float64(text)/float64(t.about)) / 100
	}
	slog.Info("realtime: session start measured", "text_tokens", text, "cached_tokens", cached,
		"about_tokens", t.about, "factor", factor)
}

// sessionSize is how much a session opens with: its instructions and its functions in characters, the
// functions as the JSON each goes to the provider as, and about how many tokens both come to.
func sessionSize(c realtime.Config) (instructions, tools, about int) {
	instructions, about = utf8.RuneCountInString(c.Instructions), tokens.About(c.Instructions)
	for _, f := range c.Functions {
		b := realtime.Wire(c.Provider, f)
		tools += utf8.RuneCount(b)
		about += tokens.About(string(b))
	}
	return instructions, tools, about
}

// haFunction is a Home Assistant tool as the model is given it, its description cut to maxToolDescription;
// ok is whether it goes at all, which one with parameters past maxToolSchema does not.
func haFunction(ht mcp.Tool) (f realtime.Function, ok bool) {
	if schemaTooLong(ht) {
		return realtime.Function{}, false
	}
	return realtime.Function{Name: ht.Name, Description: clipText(ht.Description, maxToolDescription),
		Parameters: ht.InputSchema}, true
}

// haMeasure is Home Assistant's tools as a provider is sent them: how many there are, how many characters
// they are, how many descriptions were cut, and the largest by name.
type haMeasure struct {
	tools, chars, cut int
	largest           string
}

// same is whether o would be logged as m is.
func (m haMeasure) same(o haMeasure) bool {
	return m.tools == o.tools && m.chars == o.chars && m.cut == o.cut && m.largest == o.largest
}

// measureHA measures a list of Home Assistant's tools for a provider. A tool left out for its parameters,
// or for a name the list had before, is in none of the numbers. One whose name the device's own tools have
// is left out as well (open), but is in them: those are a turn's, and the list is measured before any.
func measureHA(provider string, list []mcp.Tool) haMeasure {
	type sized struct {
		name  string
		chars int
	}
	var m haMeasure
	var all []sized
	seen := map[string]bool{}
	for _, ht := range list {
		fn, ok := haFunction(ht)
		if !ok || seen[ht.Name] {
			continue
		}
		seen[ht.Name] = true
		if len(ht.Description) > maxToolDescription {
			m.cut++
		}
		chars := utf8.RuneCount(realtime.Wire(provider, fn))
		m.tools++
		m.chars += chars
		all = append(all, sized{ht.Name, chars})
	}
	slices.SortStableFunc(all, func(a, b sized) int { return b.chars - a.chars })
	var largest []string
	for _, s := range all[:min(len(all), 3)] {
		largest = append(largest, fmt.Sprintf("%s %d", s.name, s.chars))
	}
	m.largest = strings.Join(largest, ", ")
	return m
}

// finish is an answer done: its words, and its end. The conversation ends the turn, and the session with
// it.
func (r *rtBackend) finish(t *rtTurn) {
	t.again = false // what is heard from here on is a follow-up
	t.ran = false
	r.settle(t)
	t.looked = false
	t.words, t.whole, t.answered = "", false, true
	r.letGo(t)
	r.speak(t, t.voiceEnd())
	r.mu.Lock()
	said := t.answer()
	t.said = ""
	t.saying.Reset()
	spoke := t.spoke
	t.spoke = false
	r.remember(t, said)
	r.mu.Unlock()

	// No listening after it, even for a question: the next turn is a session of its own, which is told
	// the question for a few minutes (realtime_memory.go) but is not opened by it.
	if said != "" {
		slog.Info("realtime: replying", "text", activity.Said(said))
		r.postFor(t, event{kind: evReplyText, text: said, spoken: spoke})
	}
	if spoke {
		r.postFor(t, event{kind: evStreamEnd})
	}
	r.postFor(t, event{kind: evRunEnd})
}

// voice is the next piece of the answer's audio at the rate it plays at. One filter runs through all the
// pieces, as for the text-to-speech server's (speech): drawing straight lines down to the voice rate folded
// everything above 8 kHz back into the band, heard as a hiss on every s.
func (t *rtTurn) voice(in []int16, rate int) []int16 {
	var out []int16
	if t.rater == nil || rate != t.from {
		out = t.voiceEnd()
		v, err := media.NewVoiceRater(rate, t.to)
		if err != nil {
			slog.Warn("realtime: the answer's audio cannot be played", "rate", rate, "err", err)
			return out
		}
		t.rater, t.from, t.to = v, rate, v.Rate()
	}
	return append(out, t.rater.Run(in)...)
}

// voiceEnd is what the filter still held of an answer that has ended.
func (t *rtTurn) voiceEnd() []int16 {
	if t.rater == nil {
		return nil
	}
	out := t.rater.Finish()
	t.rater = nil
	return out
}

// speak hands a piece of the answer to the reply.
func (r *rtBackend) speak(t *rtTurn, pcm []int16) {
	if len(pcm) == 0 {
		return
	}
	out := make([]byte, 2*len(pcm))
	for i, s := range pcm {
		binary.LittleEndian.PutUint16(out[2*i:], uint16(s))
	}
	r.mu.Lock()
	t.spoke = true
	r.mu.Unlock()
	r.postFor(t, event{kind: evStreamAudio, audio: out, rate: t.to})
}

// postFor posts a turn's event, unless another turn has taken its place. The lock is not held across the
// post, which can wait for room: the conversation, which empties the queue, also stops turns.
func (r *rtBackend) postFor(t *rtTurn, e event) {
	if r.current(t) {
		r.post(e)
	}
}

// haTools is Home Assistant's tools for a token: as last listed, asking again in the background once that
// is haStale; listed now, haFirst at most, the first time.
func (r *rtBackend) haTools(token string) []mcp.Tool {
	if token == "" || r.mcpFor(token) == nil {
		return nil
	}
	r.haMu.Lock()
	have := r.haToken == token && !r.haAt.IsZero()
	list, stale := r.haList, r.now().Sub(r.haAt) > haStale
	wait := r.refreshHA(token, !have || stale)
	r.haMu.Unlock()
	if have {
		return list
	}
	select {
	case <-wait:
	case <-time.After(haFirst):
		slog.Info("realtime: Home Assistant's tools not listed in time; this turn has the device's own")
	}
	r.haMu.Lock()
	defer r.haMu.Unlock()
	if r.haToken == token {
		return r.haList
	}
	return nil
}

// refreshHA lists Home Assistant's tools in the background, when asked and none is under way; with
// r.haMu held. It answers what closes when the listing under way is done.
func (r *rtBackend) refreshHA(token string, ask bool) <-chan struct{} {
	if r.haBusy || !ask {
		if r.haUpdated == nil {
			done := make(chan struct{})
			close(done)
			return done
		}
		return r.haUpdated
	}
	r.haBusy = true
	done := make(chan struct{})
	r.haUpdated = done
	safe.Go("realtime home assistant tools", func() {
		defer close(done)
		c := r.mcpFor(token)
		if c == nil {
			// Home Assistant's address went meanwhile: no tools, and asked again next time.
			r.haMu.Lock()
			r.haBusy = false
			r.haMu.Unlock()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), mcpWithin)
		defer cancel()
		var ts []mcp.Tool
		var left mcp.Left
		err := c.Start(ctx)
		if err == nil {
			ts, left, err = c.Tools(ctx)
		}
		// Measured here, once a listing, not at each wake word: the list is the most of what a session
		// opens with.
		var m haMeasure
		if err == nil {
			m = measureHA(config.Get().Realtime.Provider, ts)
		}
		r.haMu.Lock()
		defer r.haMu.Unlock()
		r.haBusy = false
		if err != nil {
			slog.Warn("realtime: Home Assistant's tools could not be listed", "err", err)
			return
		}
		// What the model will not see of the list is logged when the list is new or has changed, not at
		// every listing, and not at every wake word.
		if r.haToken != token || !reflect.DeepEqual(r.haList, ts) || !reflect.DeepEqual(r.haLeft, left) {
			logShortened(ts, left)
		}
		if r.haAt.IsZero() || r.haToken != token || !m.same(r.haLogged) {
			slog.Info("realtime: Home Assistant's tools listed", "tools", m.tools, "chars", m.chars, "cut", m.cut,
				"largest", m.largest)
			r.haLogged = m
		}
		r.haList, r.haLeft, r.haToken, r.haAt = ts, left, token, r.now()
	})
	return done
}

// schemaTooLong is whether a Home Assistant tool's parameters are more than a turn takes.
func schemaTooLong(t mcp.Tool) bool {
	b, _ := json.Marshal(t.InputSchema)
	return len(b) > maxToolSchema
}

// logShortened says what of Home Assistant's list never reaches the model: the tools whose descriptions
// are cut, by name and length and never by their words, and the tools the listing left out. A tool left
// out for its parameters, or for a name that is taken, is logged by the turn that leaves it out, and not
// here for its description.
func logShortened(ts []mcp.Tool, left mcp.Left) {
	// As a turn takes them: a name the device's own tools or an earlier one of the list has is left out.
	seen := map[string]bool{}
	if newGate != nil {
		for _, d := range newGate().Tools() {
			seen[d.Name] = true
		}
	}
	for _, t := range ts {
		if seen[t.Name] || schemaTooLong(t) {
			continue
		}
		seen[t.Name] = true
		if len(t.Description) > maxToolDescription {
			slog.Warn("realtime: a Home Assistant tool's description is cut, the model sees only its start",
				"name", t.Name, "bytes", len(t.Description), "limit", maxToolDescription)
		}
	}
	if left.Over > 0 {
		slog.Warn("realtime: Home Assistant tools left out: more than the device takes",
			"limit", mcp.MaxTools, "left_out", left.Over, "first", strings.Join(left.OverNames, " "))
	}
	if left.Misnamed > 0 {
		// The names are whatever the server sent: quoted, so nothing in one reads as the log's own.
		quoted := make([]string, len(left.MisnamedNames))
		for i, name := range left.MisnamedNames {
			quoted[i] = strconv.Quote(name)
		}
		slog.Warn("realtime: Home Assistant tools left out: their names are not tool names",
			"left_out", left.Misnamed, "first", strings.Join(quoted, " "))
	}
}

// call runs a function the model called, under the turn's lockout: the device's own and the add-ons'
// commands through the gate, Home Assistant's through its MCP server once the gate allows it.
func (r *rtBackend) call(t *rtTurn, name, args string) string {
	if t.gate == nil {
		return "error: no tools are available"
	}
	defer t.gate.EndRound() // the model asks for one call at a time: each is a round

	ht, fromHA := t.tools[name]
	if !fromHA {
		var tc llm.ToolCall
		tc.Function.Name, tc.Function.Arguments = name, args
		if run, refused, ok := t.gate.Addon(tc); ok {
			if run == nil {
				return refused
			}
			done := make(chan toolAnswer, 1)
			safe.Go("realtime add-on command", func() {
				from := r.now()
				ctx, cancel := context.WithTimeout(context.Background(), haToolWait+addonLate)
				defer cancel()
				out, failed := run(withLonger(ctx, func(l Longer) {
					// Not from an answer that came too late to be said with this turn's.
					if r.now().Sub(from) < haToolWait {
						r.postFor(t, event{kind: evLonger, longer: &l})
					}
				}))
				done <- toolAnswer{out: out, failed: failed, took: r.now().Sub(from)}
			})
			return r.await(t, addonTool, name, args, done)
		}
		out := t.gate.Run(tc)
		slog.Info("realtime: tool", "name", name, "args", activity.Said(args), "result", activity.Said(out))
		return out
	}
	readOnly := ht.ReadOnly() || readOnlyTools[name]
	if ok, refused := t.gate.Allow(readOnly); !ok {
		slog.Warn("realtime: a Home Assistant tool refused after reading outside words", "name", name)
		return refused
	}
	var a map[string]any
	if strings.TrimSpace(args) != "" {
		if err := json.Unmarshal([]byte(args), &a); err != nil {
			return "error: the arguments were not JSON"
		}
	}
	c := r.mcpFor(t.token)
	if c == nil {
		return "error: Home Assistant is not reachable"
	}
	// The lockout counts what it may bring in now, whether it answers in time or is still running: that
	// answer can come into this turn later (End).
	t.gate.Saw(t.bringsOutside(name))
	done := make(chan toolAnswer, 1)
	safe.Go("realtime home assistant call", func() { done <- callHA(c, name, a, r.now) })
	return r.await(t, haTool, name, args, done)
}

// await is a slow tool's answer, or that it is still running once haToolWait has passed: it is then waited
// for in the background.
func (r *rtBackend) await(t *rtTurn, k slowTool, name, args string, done <-chan toolAnswer) string {
	wait := time.NewTimer(haToolWait)
	defer wait.Stop()
	select {
	case ans := <-done:
		ans.log("realtime: "+k.what, name, args)
		return ans.result()
	case <-wait.C:
	}
	slog.Info("realtime: "+k.what+" still running; answered for now, waiting on in the background",
		"name", name, "args", activity.Said(args), "waited", haToolWait)
	safe.Go("realtime late tool", func() { r.late(t, k, name, args, <-done) })
	return k.running
}

// toolAnswer is what a slow tool's call came to.
type toolAnswer struct {
	out    string
	failed bool
	err    error
	took   time.Duration
}

// callHA calls a Home Assistant tool, holding the call open up to haCallCap: the session it is made in is
// opened within mcpWithin, as a listing is.
func callHA(c mcpClient, name string, a map[string]any, now func() time.Time) toolAnswer {
	from := now()
	ctx, cancel := context.WithTimeout(context.Background(), haCallCap)
	defer cancel()
	opening, opened := context.WithTimeout(ctx, mcpWithin)
	err := c.Start(opening)
	opened()
	if err != nil {
		return toolAnswer{failed: true, err: err, took: now().Sub(from)}
	}
	out, failed, err := c.Call(ctx, name, a)
	return toolAnswer{out: out, failed: failed || err != nil, err: err, took: now().Sub(from)}
}

// result is the answer as the model is given it.
func (h toolAnswer) result() string {
	if h.err != nil {
		return "error: " + h.err.Error()
	}
	out := clipText(h.out, maxToolResult)
	if h.failed {
		return "error: " + out
	}
	return out
}

// log logs a call: the answer can be the whole house, named, or an add-on's words, so its length is logged,
// not the answer.
func (h toolAnswer) log(msg, name, args string) {
	attrs := []any{"name", name, "args", activity.Said(args), "result_bytes", len(h.out), "failed", h.failed,
		"took", h.took.Round(time.Millisecond)}
	if h.err != nil {
		attrs = append(attrs, "err", h.err)
	}
	slog.Info(msg, attrs...)
}

// late is a call answered as still running that has now finished: logged, and kept for the model's next
// turn in the same session (End), if the session is still open.
func (r *rtBackend) late(t *rtTurn, k slowTool, name, args string, h toolAnswer) {
	h.log("realtime: "+k.what+" finished after it was answered as still running", name, args)
	note := notSaid + " the " + k.what + " " + name + ", which was still running when it " +
		"was answered, has now finished. Its result: " + h.result() + ")"
	r.mu.Lock()
	open := r.turn == t && r.gen == t.gen
	if open && len(t.late) < maxLate {
		t.late = append(t.late, note)
	}
	r.mu.Unlock()
	if !open {
		slog.Info("realtime: the session ended before the "+k.what+" finished; its result is only logged",
			"name", name)
	}
}

// bringsOutsideWords is whether a Home Assistant tool can bring outside words into a turn: any that is not
// one of Home Assistant's own intents (Hass..., which act on the house and say what they did), or that
// looks up what the house knows (the date, the house's own state), is taken to; and any whose name says
// it reads something from outside is, whatever it is. An intent of Home Assistant's own is judged by its
// name without the integration in front (intentPrefixes), so todo__HassListAddItem is what HassListAddItem
// was; any other name is judged whole.
func bringsOutsideWords(name string) bool {
	if from, tool, ok := strings.Cut(name, "__"); ok && intentPrefixes[from] && strings.HasPrefix(tool, "Hass") {
		name = tool
	}
	if namesOutsideWords(name) {
		return true
	}
	if readOnlyTools[name] || name == broadcastTool {
		return false
	}
	return !strings.HasPrefix(name, "Hass")
}

// namesOutsideWords is whether a tool's name says it reads something from outside (outsideWords).
func namesOutsideWords(name string) bool {
	n := strings.ToLower(name)
	return slices.ContainsFunc(outsideWords, func(w string) bool { return strings.Contains(n, w) })
}

// bringsOutside is bringsOutsideWords for this turn's Home Assistant tools: one the owner listed as a house
// tool does not, on the owner's word that it only acts in the house. The list does not speak for a name
// that says it reads from outside, judged whole, the integration in front included: a line written by
// mistake, or a script named for the calendar it reads, holds the turn back as it did before.
func (t *rtTurn) bringsOutside(name string) bool {
	if !bringsOutsideWords(name) {
		return false
	}
	return !t.house[name] || namesOutsideWords(name)
}

// clipText is s cut to at most n bytes, at a character's start.
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func errorText(err error) string {
	if err == nil {
		return "the session ended"
	}
	return err.Error()
}
