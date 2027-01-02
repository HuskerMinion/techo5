package voice

import (
	"context"
	"encoding/binary"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/llm"
	"github.com/HuskerMinion/techo5/echod/internal/lib/mcp"
	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
)

// fakeSession is a provider's session: what it is sent, and events to give.
type fakeSession struct {
	mu      sync.Mutex
	started int
	audio   int
	ended   int
	goOns   int
	results []string
	notes   []string
	earlier string // what it was told of the last exchanges as it was set up
	closed  bool
	hold    bool     // Note sends nothing, as Gemini's does outside an activity
	sent    []string // note, audio and end, in the order they were sent
	events  chan realtime.Event
}

func newFakeSession() *fakeSession { return &fakeSession{events: make(chan realtime.Event, 64)} }

func (s *fakeSession) StartOfSpeech() error { s.mu.Lock(); s.started++; s.mu.Unlock(); return nil }
func (s *fakeSession) Audio(p []int16) error {
	s.mu.Lock()
	s.audio += len(p)
	s.sent = append(s.sent, "audio")
	s.mu.Unlock()
	return nil
}
func (s *fakeSession) EndOfSpeech() error {
	s.mu.Lock()
	s.ended++
	s.sent = append(s.sent, "end")
	s.mu.Unlock()
	return nil
}
func (s *fakeSession) ToolResult(id, name, out string) error {
	s.mu.Lock()
	s.results = append(s.results, name+"="+out)
	s.sent = append(s.sent, "result")
	s.mu.Unlock()
	return nil
}
func (s *fakeSession) Note(text string) error {
	s.mu.Lock()
	if s.hold {
		s.mu.Unlock()
		return realtime.ErrNoteHeld
	}
	s.notes = append(s.notes, text)
	s.sent = append(s.sent, "note")
	s.mu.Unlock()
	return nil
}
func (s *fakeSession) Continue() error               { s.mu.Lock(); s.goOns++; s.mu.Unlock(); return nil }
func (s *fakeSession) Events() <-chan realtime.Event { return s.events }
func (s *fakeSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}

// fakeGate is the assistant's lockout, as far as these tests need it.
type fakeGate struct {
	from, read bool
	ran        []string
	addon      func(ctx context.Context) (string, bool) // addon_cam_look's run, when there is one
}

func (g *fakeGate) Tools() []llm.Tool {
	return []llm.Tool{{Name: "set_timer", Description: "a timer"}, {Name: "web_search", Description: "the web"}}
}
func (g *fakeGate) Run(c llm.ToolCall) string {
	g.ran = append(g.ran, c.Function.Name)
	if c.Function.Name == "web_search" {
		g.read = true
	}
	return "ran " + c.Function.Name
}
func (g *fakeGate) Addon(c llm.ToolCall) (func(context.Context) (string, bool), string, bool) {
	if g.addon == nil || c.Function.Name != "addon_cam_look" {
		return nil, "", false
	}
	if g.from {
		return nil, "refused", true
	}
	g.read = true
	return g.addon, "", true
}
func (g *fakeGate) Allow(readOnly bool) (bool, string) {
	if g.from && !readOnly {
		return false, "refused"
	}
	return true, ""
}
func (g *fakeGate) Saw(outside bool)         { g.read = g.read || outside }
func (g *fakeGate) LooksUp(name string) bool { return name != "set_timer" }
func (g *fakeGate) EndRound()                { g.from = g.from || g.read }
func (g *fakeGate) Read() bool               { return g.read }

type fakeMCP struct {
	mu    sync.Mutex
	calls []string
}

func (m *fakeMCP) Start(context.Context) error { return nil }
func (m *fakeMCP) Tools(context.Context) ([]mcp.Tool, mcp.Left, error) {
	return []mcp.Tool{{Name: "HassTurnOn"}, {Name: "GetLiveContext"}, {Name: "calendar_get_events"}}, mcp.Left{}, nil
}
func (m *fakeMCP) Call(_ context.Context, name string, _ map[string]any) (string, bool, error) {
	m.mu.Lock()
	m.calls = append(m.calls, name)
	m.mu.Unlock()
	return "done " + name, false, nil
}

type rtRig struct {
	r      *rtBackend
	mu     sync.Mutex
	posted []event
	sess   []*fakeSession
	gate   *fakeGate
	mcp    *fakeMCP
	dialed chan struct{}
}

func newRTRig(t *testing.T) *rtRig {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	_ = config.Set().Realtime().Set("openai", "", "", "", 0)
	_ = config.Set().Realtime().SetKey("sk-test")
	_ = config.Set().Realtime().SetMCPToken("ha-token")
	g := &rtRig{gate: &fakeGate{}, mcp: &fakeMCP{}, dialed: make(chan struct{}, 8)}
	wasGate := newGate
	newGate = func() ToolGate { return g.gate }
	t.Cleanup(func() { newGate = wasGate })
	g.r = newRealtime(func(e event) { g.mu.Lock(); g.posted = append(g.posted, e); g.mu.Unlock() })
	g.r.mcpFor = func(token string) mcpClient {
		if token != "ha-token" {
			t.Errorf("token %q", token)
		}
		return g.mcp
	}
	g.r.dial = func(ctx context.Context, c realtime.Config) (rtSession, error) {
		if c.Key != "sk-test" || c.Provider != "openai" || len(c.Functions) != 5 {
			t.Errorf("dialed with %+v", c)
		}
		s := newFakeSession()
		s.earlier = c.Earlier
		g.mu.Lock()
		g.sess = append(g.sess, s)
		g.mu.Unlock()
		g.dialed <- struct{}{}
		return s, nil
	}
	t.Cleanup(func() { _ = g.r.Stop(); g.r.counting.Wait() })
	return g
}

func (g *rtRig) waitDial(t *testing.T) *fakeSession {
	t.Helper()
	select {
	case <-g.dialed:
	case <-time.After(5 * time.Second):
		t.Fatal("never dialed")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sess[len(g.sess)-1]
}

func (g *rtRig) waitPosted(t *testing.T, kind eventKind) []event {
	t.Helper()
	for range 500 {
		g.mu.Lock()
		for _, e := range g.posted {
			if e.kind == kind {
				out := append([]event(nil), g.posted...)
				g.mu.Unlock()
				return out
			}
		}
		g.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no event %d posted", kind)
	return nil
}

func frame(n int) []byte { return make([]byte, 2*n) }

func TestARealtimeTurn(t *testing.T) {
	g := newRTRig(t)
	if !g.r.Ready() {
		t.Fatal("not ready")
	}
	_ = g.r.Start("")
	_ = g.r.Audio(frame(320)) // said while the session opens: kept, and sent once it is open
	s := g.waitDial(t)
	_ = g.r.End()
	waitUntilT(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.audio == 320 && s.ended == 1 })
	_ = g.r.Audio(frame(160))

	pcm := []int16{1, 2, 3, 4, 5, 6}
	s.events <- realtime.Event{Kind: realtime.Heard, Text: " what time is it "}
	s.events <- realtime.Event{Kind: realtime.Saying, Text: "It is"}
	evsBeforeAudio := g.waitPosted(t, evReplyProgress)
	if got := evsBeforeAudio[len(evsBeforeAudio)-1].text; got != "It is" {
		t.Fatalf("first transcript fragment: %q", got)
	}
	s.events <- realtime.Event{Kind: realtime.Audio, PCM: pcm, Rate: 24000}
	s.events <- realtime.Event{Kind: realtime.Saying, Text: " noon."}
	s.events <- realtime.Event{Kind: realtime.Said, Text: "It is noon. Anything else?"}
	s.events <- realtime.Event{Kind: realtime.Done}
	evs := g.waitPosted(t, evRunEnd)
	var kinds []eventKind
	for _, e := range evs {
		kinds = append(kinds, e.kind)
	}
	// A question at the end opens no listening. So short a piece of audio is in the filter until the end.
	want := []eventKind{evHeard, evReplyProgress, evReplyProgress, evReplyProgress, evStreamAudio, evReplyText, evStreamEnd, evRunEnd}
	if len(kinds) != len(want) {
		t.Fatalf("posted %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("posted %v, want %v", kinds, want)
		}
	}
	if evs[0].text != "what time is it" || evs[2].text != "It is noon." ||
		evs[3].text != "It is noon. Anything else?" || evs[5].text != "It is noon. Anything else?" {
		t.Errorf("%+v", evs)
	}
	if got := binary.LittleEndian.Uint16(evs[4].audio); len(evs[4].audio) == 0 || got > 10 {
		t.Errorf("audio not brought to the voice rate: %v", evs[4].audio)
	}

	// Stopped: closed at once, and its time counted.
	_ = g.r.Stop()
	g.r.counting.Wait()
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if !closed || config.Get().Realtime.UsedSeconds < 1 {
		t.Fatalf("closed %v, used %d", closed, config.Get().Realtime.UsedSeconds)
	}

	// The next turn, a follow-up too, has a session of its own: nothing the last one read is in it.
	_ = g.r.Start("")
	if s2 := g.waitDial(t); s2 == s {
		t.Fatal("the same session")
	}
}

// The words of an answer reach the screen as they come, in the answer's phase only: not while the device
// still thinks (they come with the change to replying), and never in a turn that listens or has ended.
func TestRealtimeReplyProgress(t *testing.T) {
	t.Cleanup(func() { spoken.Store(nil) })
	var got []State
	t.Cleanup(Changed.Listen(func(s State) { got = append(got, s) }))
	every := progressEvery
	progressEvery = 0
	t.Cleanup(func() { progressEvery = every })
	c := &conversation{phase: phaseListening}
	say := func(text string) { c.turnEvent(event{kind: evReplyProgress, text: text}) }

	say("left from before")
	if c.shown.Reply != "" || len(got) != 0 {
		t.Fatalf("a fragment while listening was shown: %+v", c.shown)
	}

	// The answer before this one was said whole, and its clock says so until this one's audio plays.
	replyArrived(time.Now().Add(-time.Minute), true)
	c.phase = phaseThinking
	say("Grüße")
	if c.shown.Reply != "Grüße" || len(got) != 0 {
		t.Fatalf("while thinking: %+v, told %d times", c.shown, len(got))
	}
	if said := Spoken("Grüße", time.Now()); said > 0.5 {
		t.Errorf("a new answer starts with %.2f of it said", said)
	}

	c.phase = phaseReplying
	say("Grüße aus Deutschland. [whis")
	say("Grüße aus Deutschland. [whispers]")
	say("Grüße aus Deutschland. [whispers] Ja.")
	if len(got) != 2 || got[0].Reply != "Grüße aus Deutschland." || got[1].Reply != "Grüße aus Deutschland. Ja." {
		t.Fatalf("shown %+v", got)
	}

	// Pieces in quick succession are told together.
	progressEvery = time.Hour
	say("Grüße aus Deutschland. Ja. Bitte")
	if c.shown.Reply != "Grüße aus Deutschland. Ja. Bitte" || len(got) != 2 {
		t.Fatalf("%+v, told %d times", c.shown, len(got))
	}

	c.phase = phaseIdle
	say("late fragment")
	if c.shown.Reply != "Grüße aus Deutschland. Ja. Bitte" || len(got) != 2 {
		t.Fatalf("a late fragment replaced the finished reply: %q", c.shown.Reply)
	}
}

// The end of an answer's text comes before the end of its audio: the pages stay where the voice is.
func TestTheWholeReplyKeepsTheClockOfItsWords(t *testing.T) {
	t.Cleanup(func() { spoken.Store(nil) })
	text := strings.Repeat("word ", 60)
	c := thinkingTurn(t)
	c.turnEvent(event{kind: evReplyProgress, text: text})
	replyPlaying(time.Now(), 20, false)
	c.turnEvent(event{kind: evReplyText, text: text, spoken: true})
	if said := Spoken(text, time.Now()); said > 0.1 {
		t.Errorf("%.2f of the answer said as its audio begins", said)
	}
}

// What is said before a call and after it is one answer: the second does not take the first's place. Words
// that come after the answer's end are neither shown nor put in front of the next answer.
func TestRealtimeWordsAroundACall(t *testing.T) {
	g := newRTRig(t)
	_ = g.r.Start("")
	s := g.waitDial(t)
	for _, e := range []realtime.Event{
		{Kind: realtime.Saying, Text: "Let me"},
		{Kind: realtime.Said, Text: "Let me check."},
		{Kind: realtime.Said, Text: "One moment."},
		{Kind: realtime.Call, CallID: "a", Name: "HassTurnOn", Args: `{}`},
		{Kind: realtime.Calls},
		{Kind: realtime.Saying, Text: "It is"},
		{Kind: realtime.Saying, Text: " on."},
		{Kind: realtime.Done},
		{Kind: realtime.Saying, Text: " late"},
		{Kind: realtime.Audio, PCM: make([]int16, 2400), Rate: 24000},
	} {
		s.events <- e
	}
	texts := func(evs []event) (out []string) {
		for _, e := range evs {
			if e.kind == evReplyProgress || e.kind == evReplyText {
				out = append(out, e.text)
			}
		}
		return out
	}
	want := []string{"Let me", "Let me check.", "Let me check. One moment.",
		"Let me check. One moment. It is", "Let me check. One moment. It is on.", "Let me check. One moment. It is on."}
	if got := texts(g.waitPosted(t, evStreamAudio)); !slices.Equal(got, want) {
		t.Fatalf("posted %q, want %q", got, want)
	}

	if err := g.r.resume(g.r.generation()); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	g.posted = nil
	g.mu.Unlock()
	// Words of the last answer can still come while the device listens to the follow-up.
	s.events <- realtime.Event{Kind: realtime.Saying, Text: " later"}
	s.events <- realtime.Event{Kind: realtime.Said, Text: "It is on. late later"}
	s.events <- realtime.Event{Kind: realtime.Audio, PCM: make([]int16, 2400), Rate: 24000}
	if got := texts(g.waitPosted(t, evStreamAudio)); len(got) != 0 {
		t.Fatalf("late words posted %q", got)
	}
	if err := g.r.End(); err != nil {
		t.Fatal(err)
	}
	s.events <- realtime.Event{Kind: realtime.Saying, Text: "Yes."}
	s.events <- realtime.Event{Kind: realtime.Done}
	if got := texts(g.waitPosted(t, evRunEnd)); !slices.Equal(got, []string{"Yes.", "Yes."}) {
		t.Fatalf("the follow-up's answer posted %q", got)
	}
}

// A realtime follow-up keeps the session open (#487): resume reuses the open one for its generation,
// dialing nothing; a resume whose turn was stopped before it ran (the generation moved on) opens nothing,
// rather than dialing a session with no turn behind it.
func TestRealtimeFollowUpKeepsTheSession(t *testing.T) {
	g := newRTRig(t)
	_ = g.r.Start("")
	s := g.waitDial(t)
	waitUntilT(t, func() bool { g.r.mu.Lock(); defer g.r.mu.Unlock(); return g.r.turn != nil })

	// The follow-up reuses the open session: nothing new is dialed, and the same session is kept.
	gen := g.r.generation()
	if err := g.r.resume(gen); err != nil {
		t.Fatal(err)
	}
	select {
	case <-g.dialed:
		t.Fatal("a fresh session was dialed for a follow-up with one open")
	case <-time.After(100 * time.Millisecond):
	}
	g.r.mu.Lock()
	kept := g.r.turn != nil && g.r.turn.sess == s
	g.r.mu.Unlock()
	if !kept {
		t.Fatal("the open session was not kept for the follow-up")
	}
	s.mu.Lock()
	started := s.started
	s.mu.Unlock()
	if started != 1 {
		t.Fatalf("follow-up StartOfSpeech calls = %d, want 1", started)
	}

	// A resume for a turn stopped before it ran (a cancel, another wake, the cap or a failure moved the
	// generation on) opens nothing: no phantom session billed with no turn behind it.
	_ = g.r.Stop()
	g.r.counting.Wait()
	if err := g.r.resume(gen); err != nil {
		t.Fatal(err)
	}
	select {
	case <-g.dialed:
		t.Fatal("a phantom session was dialed for a stopped follow-up turn")
	case <-time.After(100 * time.Millisecond):
	}
}

// Calls made together are each answered, and the model told once to go on.
func TestRealtimeCallsTogether(t *testing.T) {
	g := newRTRig(t)
	_ = g.r.Start("")
	s := g.waitDial(t)
	s.events <- realtime.Event{Kind: realtime.Call, CallID: "a", Name: "HassTurnOn", Args: `{}`}
	s.events <- realtime.Event{Kind: realtime.Call, CallID: "b", Name: "HassTurnOn", Args: `{}`}
	s.events <- realtime.Event{Kind: realtime.Calls}
	waitUntilT(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.goOns == 1 })
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.results) != 2 {
		t.Fatalf("%v", s.results)
	}
}

func TestOutsideWords(t *testing.T) {
	for name, want := range map[string]bool{
		"HassTurnOn": false, "HassLightSet": false, "GetLiveContext": false, "GetDateTime": false,
		"HassGetWeather": true, "get_headlines": true, "read_inbox_summary": true, "calendar_get_events": true,
		"script_morning": true, "HassListAddItem": false, "HassBroadcast": false,
		// From Home Assistant 2026.12 on, with the integration in front (#1335).
		"intent__HassTurnOn": false, "light__HassLightSet": false, "homeassistant__GetLiveContext": false,
		"llm__GetDateTime": false, "climate__HassClimateSetTemperature": false, "todo__HassListAddItem": false,
		"assist_satellite__broadcast": false, "media_player__HassMediaSearchAndPlay": true,
		"todo__get_items": true, "calendar__get_events": true, "homeassistant__render_template": true,
		"intent__schedule_command": true,
		// Not Home Assistant's own, whatever they are called after the prefix.
		"script__HassTurnOn": true, "intent_script__HassTurnOn": true, "my-server__HassTurnOn": true,
		"my-server__GetLiveContext": true, "light__GetLiveContext": true, "my-server__light__HassLightSet": true,
		"light__other__HassLightSet": true, "__HassTurnOn": true,
	} {
		if got := bringsOutsideWords(name); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}

// Home Assistant 2026.12's names (#1335): reading the house's state holds nothing back, a calendar does, and
// the state is still read after it.
func TestRealtimeCallsWithTheIntegrationInFront(t *testing.T) {
	g := newRTRig(t)
	g.r.mcpFor = func(string) mcpClient { return prefixedMCP{g.mcp} }
	_ = g.r.Start("")
	s := g.waitDial(t)
	names := []string{"homeassistant__GetLiveContext", "light__HassLightSet", "calendar__get_events",
		"light__HassLightSet", "homeassistant__GetLiveContext"}
	for _, n := range names {
		s.events <- realtime.Event{Kind: realtime.Call, CallID: "c", Name: n, Args: `{}`}
	}
	waitUntilT(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.results) == len(names) })
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, n := range names {
		want := n + "=done " + n
		if i == 3 {
			want = n + "=refused"
		}
		if s.results[i] != want {
			t.Fatalf("%v: %d is not %s", s.results, i, want)
		}
	}
}

type prefixedMCP struct{ mcpClient }

func (prefixedMCP) Tools(context.Context) ([]mcp.Tool, mcp.Left, error) {
	return []mcp.Tool{{Name: "homeassistant__GetLiveContext"}, {Name: "light__HassLightSet"}, {Name: "calendar__get_events"}}, mcp.Left{}, nil
}

// A Home Assistant tool with the name of one of the device's own is left out, not offered twice.
func TestAToolsNameIsTakenOnce(t *testing.T) {
	g := newRTRig(t)
	clash := &clashMCP{}
	g.r.mcpFor = func(string) mcpClient { return clash }
	var fns []realtime.Function
	g.r.dial = func(ctx context.Context, c realtime.Config) (rtSession, error) {
		fns = c.Functions
		g.dialed <- struct{}{}
		return newFakeSession(), nil
	}
	_ = g.r.Start("")
	<-g.dialed
	names := map[string]int{}
	for _, f := range fns {
		names[f.Name]++
	}
	if names["set_timer"] != 1 || names["HassTurnOn"] != 1 || len(fns) != 3 {
		t.Fatalf("%v", names)
	}
}

type clashMCP struct{ fakeMCP }

func (m *clashMCP) Tools(context.Context) ([]mcp.Tool, mcp.Left, error) {
	return []mcp.Tool{{Name: "set_timer"}, {Name: "HassTurnOn"}}, mcp.Left{}, nil
}

// Audio after the reply's stream has ended is dropped, not sent into a closed queue.
func TestAStreamAfterItsEnd(t *testing.T) {
	st := newStream(0, 0, 0)
	st.done()
	st.send([]byte{1, 2}, 0, nil)
	st.done()
}

// The model's calls go through the lockout: the device's own through the gate, Home Assistant's through
// its MCP server while the gate allows; after outside words, only what looks things up.
func TestRealtimeCallsAreHeldToTheLockout(t *testing.T) {
	g := newRTRig(t)
	_ = g.r.Start("")
	s := g.waitDial(t)
	call := func(name string) {
		s.events <- realtime.Event{Kind: realtime.Call, CallID: "c", Name: name, Args: `{}`}
	}
	call("set_timer")
	call("HassTurnOn")
	call("calendar_get_events") // outside words: the lockout holds from the next call on
	call("HassTurnOn")
	call("GetLiveContext")
	waitUntilT(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.results) == 5 })
	s.mu.Lock()
	results := append([]string(nil), s.results...)
	s.mu.Unlock()
	want := []string{"set_timer=ran set_timer", "HassTurnOn=done HassTurnOn", "calendar_get_events=done calendar_get_events",
		"HassTurnOn=refused", "GetLiveContext=done GetLiveContext"}
	for i := range want {
		if results[i] != want[i] {
			t.Fatalf("%v, want %v", results, want)
		}
	}
	g.mcp.mu.Lock()
	defer g.mcp.mu.Unlock()
	if len(g.mcp.calls) != 3 {
		t.Fatalf("Home Assistant was called %v", g.mcp.calls)
	}
}

// The day's minutes: none left, not ready; a few left, the turn ends when they run out.
func TestRealtimeDailyCap(t *testing.T) {
	g := newRTRig(t)
	now := g.r.now()
	daily := config.Get().Realtime.Daily() * 60
	_ = config.Set().Realtime().Used(daily, now)
	if g.r.Ready() {
		t.Fatal("ready with no minutes left")
	}
	config.Use(filepath.Join(t.TempDir(), "fresh.json"))
	_ = config.Set().Realtime().Set("openai", "", "", "", 0)
	_ = config.Set().Realtime().SetKey("sk-test")
	_ = config.Set().Realtime().SetMCPToken("ha-token")
	_ = config.Set().Realtime().Used(daily-1, now)
	_ = g.r.Start("")
	s := g.waitDial(t)
	g.waitPosted(t, evError)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		t.Fatal("the session went on past the day's minutes")
	}
}

func TestARealtimeFailureIsSaid(t *testing.T) {
	g := newRTRig(t)
	g.r.dial = func(context.Context, realtime.Config) (rtSession, error) { return nil, errors.New("401") }
	_ = g.r.Start("")
	evs := g.waitPosted(t, evError)
	if evs[len(evs)-1].code != "realtime-failed" {
		t.Fatalf("%+v", evs)
	}
}

func TestASlotChosenForRealtime(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	c := &conversation{direct: newDirect(func(event) {}), realtime: newRealtime(func(event) {})}
	if _, rt := c.backendFor(0).(*rtBackend); rt {
		t.Fatal("realtime with no slot chosen for it")
	}
	_ = config.Set().Wake(0).Realtime(true)
	be := c.backendFor(0)
	if _, rt := be.(*rtBackend); !rt {
		t.Fatalf("%T", be)
	}
	c.be = be
	if !c.stopsAtOnce() || be.Ready() {
		t.Fatal("realtime with nothing set up is ready, or does not stop at once")
	}
	if _, rt := c.backendFor(1).(*rtBackend); rt {
		t.Fatal("another slot answered by realtime")
	}
}

func waitUntilT(t *testing.T, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("not in time")
}

// stuckSession is a session whose writes wait on a network that has stopped, until it is closed.
type stuckSession struct {
	*fakeSession
	stuck chan struct{}
	once  sync.Once
}

func (s *stuckSession) Audio([]int16) error {
	<-s.stuck
	return errors.New("closed")
}

func (s *stuckSession) Close() error {
	s.once.Do(func() { close(s.stuck) })
	return s.fakeSession.Close()
}

// A write waiting on the network does not hold Stop up: the conversation calls it, and the stop word and
// a ring wait on it.
func TestStopDoesNotWaitOnAWrite(t *testing.T) {
	g := newRTRig(t)
	stuck := &stuckSession{fakeSession: newFakeSession(), stuck: make(chan struct{})}
	g.r.dial = func(context.Context, realtime.Config) (rtSession, error) {
		g.dialed <- struct{}{}
		return stuck, nil
	}
	_ = g.r.Start("")
	<-g.dialed
	waitUntilT(t, func() bool { g.r.mu.Lock(); defer g.r.mu.Unlock(); return g.r.turn != nil })
	writing := make(chan struct{})
	go func() { close(writing); _ = g.r.Audio(frame(160)) }()
	<-writing
	time.Sleep(20 * time.Millisecond) // the write is waiting now
	start := time.Now()
	_ = g.r.Stop()
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Stop waited %v on a stuck write", d)
	}
}

// Nothing heard: the turn ends as one that heard nothing.
func TestRealtimeHeardNothing(t *testing.T) {
	g := newRTRig(t)
	_ = g.r.Start("")
	s := g.waitDial(t)
	s.events <- realtime.Event{Kind: realtime.Empty}
	evs := g.waitPosted(t, evRunEnd)
	if len(evs) != 2 || evs[0].kind != evHeard || evs[0].text != "" {
		t.Fatalf("%+v", evs)
	}
}

// countingMCP lists its tools as it is told to, counting the listings, and can be slow.
type countingMCP struct {
	fakeMCP
	mu    sync.Mutex
	lists int
	delay time.Duration
	tools []mcp.Tool
	left  mcp.Left
}

func (m *countingMCP) Tools(context.Context) ([]mcp.Tool, mcp.Left, error) {
	time.Sleep(m.delay)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lists++
	return append([]mcp.Tool(nil), m.tools...), m.left, nil
}

func (m *countingMCP) count() int { m.mu.Lock(); defer m.mu.Unlock(); return m.lists }

// Home Assistant's tools are kept: listed once, asked again in the background when stale, and listed anew
// for another token; a slow first listing is waited for haFirst at most.
func TestHomeAssistantToolsAreKept(t *testing.T) {
	g := newRTRig(t)
	m := &countingMCP{tools: []mcp.Tool{{Name: "HassTurnOn"}}}
	g.r.mcpFor = func(string) mcpClient { return m }
	now := time.Unix(1_000_000, 0)
	var clock sync.Mutex
	g.r.now = func() time.Time { clock.Lock(); defer clock.Unlock(); return now }
	advance := func(d time.Duration) { clock.Lock(); now = now.Add(d); clock.Unlock() }

	if ts := g.r.haTools("a"); len(ts) != 1 || m.count() != 1 {
		t.Fatalf("%v, %d listings", ts, m.count())
	}
	if g.r.haTools("a"); m.count() != 1 {
		t.Fatal("listed again while fresh")
	}
	// Stale: the kept list now, a new one in the background.
	m.mu.Lock()
	m.tools = append(m.tools, mcp.Tool{Name: "HassTurnOff"})
	m.mu.Unlock()
	advance(haStale + time.Second)
	if ts := g.r.haTools("a"); len(ts) != 1 {
		t.Fatalf("a stale list was not used while the new one came: %v", ts)
	}
	waitUntilT(t, func() bool { return m.count() == 2 })
	waitUntilT(t, func() bool { return len(g.r.haTools("a")) == 2 })

	// Another token: listed for it, not the other's list.
	if ts := g.r.haTools("b"); len(ts) != 2 || m.count() != 3 {
		t.Fatalf("%v, %d listings", ts, m.count())
	}

	// A slow first listing: the turn goes on without it after haFirst.
	slow := &countingMCP{delay: 300 * time.Millisecond, tools: []mcp.Tool{{Name: "HassTurnOn"}}}
	g.r.mcpFor = func(string) mcpClient { return slow }
	was := haFirst
	haFirst = 50 * time.Millisecond
	defer func() { haFirst = was }()
	start := time.Now()
	if ts := g.r.haTools("c"); len(ts) != 0 || time.Since(start) > 250*time.Millisecond {
		t.Fatalf("%v after %v", ts, time.Since(start))
	}
	waitUntilT(t, func() bool { return len(g.r.haTools("c")) == 1 })
}

// A start queued for a turn that was stopped before it ran opens nothing.
func TestAStartForAStoppedTurnOpensNothing(t *testing.T) {
	g := newRTRig(t)
	gen := g.r.generation()
	_ = g.r.Stop() // the turn ended, its start still queued
	_ = g.r.startFrom(gen, "")
	select {
	case <-g.dialed:
		t.Fatal("a session was opened for a turn already over")
	case <-time.After(100 * time.Millisecond):
	}
	// The next turn's start opens one.
	_ = g.r.startFrom(g.r.generation(), "")
	g.waitDial(t)
}

// slowMCP is Home Assistant running a script that takes longer than haToolWait: its call answers once
// released, and says whether its context was still live then, and how long it was given.
type slowMCP struct {
	fakeMCP
	release  chan struct{}
	out      string
	failed   bool
	finished chan error // the call's context's error when it answered
	gave     chan time.Duration
}

func newSlowMCP(out string, failed bool) *slowMCP {
	return &slowMCP{release: make(chan struct{}), out: out, failed: failed,
		finished: make(chan error, 1), gave: make(chan time.Duration, 1)}
}

func (m *slowMCP) Call(ctx context.Context, name string, _ map[string]any) (string, bool, error) {
	if d, ok := ctx.Deadline(); ok {
		m.gave <- time.Until(d)
	} else {
		m.gave <- 0
	}
	<-m.release
	m.finished <- ctx.Err()
	return m.out, m.failed, nil
}

// slowHA is a rig whose Home Assistant is m, with haToolWait short and haCallCap long.
func slowHA(t *testing.T, m *slowMCP) *rtRig {
	t.Helper()
	g := newRTRig(t)
	g.r.mcpFor = func(string) mcpClient { return m }
	wasWait, wasCap := haToolWait, haCallCap
	haToolWait, haCallCap = 30*time.Millisecond, 5*time.Second
	t.Cleanup(func() { haToolWait, haCallCap = wasWait, wasCap })
	return g
}

func (s *fakeSession) snapshot() (results, notes []string, ended int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.results...), append([]string(nil), s.notes...), s.ended
}

func lateKept(g *rtRig) int {
	g.r.mu.Lock()
	defer g.r.mu.Unlock()
	if g.r.turn == nil {
		return 0
	}
	return len(g.r.turn.late)
}

// A Home Assistant script slower than haToolWait (#1084) is answered as still running, not as failed; the
// call goes on in the background with haCallCap, and how it finished goes to the model with the next end
// of speech in the same session (a follow-up), before the turn's end, once.
func TestASlowHomeAssistantToolFinishesLate(t *testing.T) {
	for _, c := range []struct {
		name, out string
		failed    bool
		want      string
	}{
		{"success", "Started the truck", false, "Its result: Started the truck)"},
		{"failure", "The vehicle did not answer", true, "Its result: error: The vehicle did not answer)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newSlowMCP(c.out, c.failed)
			g := slowHA(t, m)
			_ = g.r.Start("")
			s := g.waitDial(t)
			_ = g.r.End()
			s.events <- realtime.Event{Kind: realtime.Call, CallID: "c1", Name: "HassTurnOn", Args: `{}`}
			waitUntilT(t, func() bool { r, _, _ := s.snapshot(); return len(r) == 1 })
			if r, _, _ := s.snapshot(); r[0] != "HassTurnOn="+stillRunning {
				t.Fatalf("answered %q, want it still running", r[0])
			}
			if gave := <-m.gave; gave < 4*time.Second {
				t.Errorf("the call was given %v, want haCallCap", gave)
			}

			// The model says it is under way; the follow-up keeps the session; the script finishes.
			if err := g.r.resume(g.r.generation()); err != nil {
				t.Fatal(err)
			}
			close(m.release)
			if err := <-m.finished; err != nil {
				t.Fatalf("the call was cut off: %v", err)
			}
			waitUntilT(t, func() bool { return lateKept(g) == 1 })
			if _, notes, _ := s.snapshot(); len(notes) != 0 {
				t.Fatalf("told before the turn's end: %v", notes)
			}
			_ = g.r.End()
			_, notes, ended := s.snapshot()
			if len(notes) != 1 || !strings.Contains(notes[0], "HassTurnOn") || !strings.Contains(notes[0], c.want) {
				t.Fatalf("notes %q, want one with %q", notes, c.want)
			}
			if ended != 2 {
				t.Fatalf("ends of speech %d, want 2", ended)
			}
			// Told once.
			_ = g.r.resume(g.r.generation())
			_ = g.r.End()
			if _, notes, _ := s.snapshot(); len(notes) != 1 {
				t.Fatalf("told again: %q", notes)
			}
		})
	}
}

// An add-on's command (#1191) slower than haToolWait is answered as still running too, and how it went is
// told with the next end of speech; a quick one is answered at once, and one refused does not run.
func TestAnAddonsCommandInRealtime(t *testing.T) {
	g := slowHA(t, newSlowMCP("", false))
	logs := captureInfoLogs(t)
	release := make(chan string, 3)
	g.gate.addon = func(ctx context.Context) (string, bool) {
		if d, ok := ctx.Deadline(); !ok || time.Until(d) < addonLate-5*time.Second {
			t.Errorf("the command was not given its time in the background")
		}
		out := <-release
		return out, strings.HasPrefix(out, "no ")
	}
	_ = g.r.Start("")
	s := g.waitDial(t)
	look := func() string {
		before, _, _ := s.snapshot()
		s.events <- realtime.Event{Kind: realtime.Call, CallID: "c", Name: "addon_cam_look", Args: `{}`}
		waitUntilT(t, func() bool { r, _, _ := s.snapshot(); return len(r) > len(before) })
		r, _, _ := s.snapshot()
		return r[len(before)]
	}
	if got := look(); got != "addon_cam_look="+addonRunning {
		t.Fatalf("a slow command was answered %q", got)
	}
	release <- "A red mug"
	waitUntilT(t, func() bool { return lateKept(g) == 1 })
	_ = g.r.End()
	if _, notes, _ := s.snapshot(); len(notes) != 1 || !strings.Contains(notes[0], "add-on command addon_cam_look") ||
		!strings.Contains(notes[0], "Its result: A red mug)") {
		t.Errorf("notes %q", notes)
	}
	if got := look(); got != "addon_cam_look=refused" {
		t.Errorf("a refused command was answered %q", got)
	}
	g.gate.from = false
	release <- "no camera"
	if got := look(); got != "addon_cam_look=error: no camera" {
		t.Errorf("a quick command that failed was answered %q", got)
	}
	// The answer is the add-on's words, never logged.
	if got := logs.String(); strings.Contains(got, "red mug") || strings.Contains(got, "no camera") {
		t.Errorf("an answer was logged:\n%s", got)
	}
}

// A session that ends before the script finishes does not end the call: Home Assistant would stop the
// script with it. The outcome is only logged, and never goes into a later turn's session.
func TestASlowHomeAssistantToolOutlivesItsSession(t *testing.T) {
	m := newSlowMCP("Started the truck", false)
	g := slowHA(t, m)
	_ = g.r.Start("")
	s := g.waitDial(t)
	_ = g.r.End()
	s.events <- realtime.Event{Kind: realtime.Call, CallID: "c1", Name: "HassTurnOn", Args: `{}`}
	waitUntilT(t, func() bool { r, _, _ := s.snapshot(); return len(r) == 1 })
	<-m.gave

	_ = g.r.Stop()
	g.r.counting.Wait()
	_ = g.r.Start("")
	s2 := g.waitDial(t)
	waitUntilT(t, func() bool { g.r.mu.Lock(); defer g.r.mu.Unlock(); return g.r.turn != nil })

	close(m.release)
	if err := <-m.finished; err != nil {
		t.Fatalf("the call ended with its session: %v", err)
	}
	time.Sleep(50 * time.Millisecond) // the outcome is handled on a goroutine of its own
	if n := lateKept(g); n != 0 {
		t.Fatalf("an ended session's outcome kept for the next: %d", n)
	}
	_ = g.r.End()
	_, n1, _ := s.snapshot()
	_, n2, _ := s2.snapshot()
	if len(n1)+len(n2) != 0 {
		t.Fatalf("told after its session ended: %q %q", n1, n2)
	}
}

// With Send voice text off, what a tool was asked and what it answered stay out of the log, which goes into
// the diagnostics: the device's own tools and Home Assistant's, answered in time or late. With it on, they
// are logged.
func TestRealtimeToolWordsFollowSendVoiceText(t *testing.T) {
	call := realtime.Event{Kind: realtime.Call, CallID: "c", Args: `{"name":"porch light"}`}
	for _, c := range []struct {
		name        string
		kept        bool
		args, reply int // how often each is in the log
	}{
		{"on", false, 4, 1},
		{"off", true, 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			logs := captureInfoLogs(t)
			keep := func() {
				if err := config.Set().Security().WordsKept(c.kept); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = config.Set().Security().WordsKept(false) })
			}

			g := newRTRig(t)
			keep()
			_ = g.r.Start("")
			s := g.waitDial(t)
			for _, name := range []string{"set_timer", "HassTurnOn"} {
				call.Name = name
				s.events <- call
			}
			waitUntilT(t, func() bool { r, _, _ := s.snapshot(); return len(r) == 2 })

			m := newSlowMCP("done", false)
			g = slowHA(t, m)
			keep()
			_ = g.r.Start("")
			s = g.waitDial(t)
			s.events <- call
			waitUntilT(t, func() bool { r, _, _ := s.snapshot(); return len(r) == 1 })
			close(m.release)
			waitUntilT(t, func() bool { return lateKept(g) == 1 })

			got := logs.String()
			if n := strings.Count(got, "porch light"); n != c.args {
				t.Errorf("the arguments were logged %d times, want %d:\n%s", n, c.args, got)
			}
			if n := strings.Count(got, "ran set_timer"); n != c.reply {
				t.Errorf("the tool's answer was logged %d times, want %d:\n%s", n, c.reply, got)
			}
			for name, want := range map[string]int{"set_timer": 1, "HassTurnOn": 3} {
				if n := strings.Count(got, "name="+name+" "); n != want {
					t.Errorf("%s was named %d times, want %d:\n%s", name, n, want, got)
				}
			}
		})
	}
}

// A Home Assistant tool that answers within haToolWait is answered as before, with its own result.
func TestAQuickHomeAssistantToolIsWaitedFor(t *testing.T) {
	g := newRTRig(t)
	_ = g.r.Start("")
	s := g.waitDial(t)
	s.events <- realtime.Event{Kind: realtime.Call, CallID: "c1", Name: "HassTurnOn", Args: `{}`}
	waitUntilT(t, func() bool { r, _, _ := s.snapshot(); return len(r) == 1 })
	if r, _, _ := s.snapshot(); r[0] != "HassTurnOn=done HassTurnOn" {
		t.Fatalf("answered %q", r[0])
	}
}

// The answer to what is only a stop so far is not shown either, and is once more words let it go.
func TestRealtimeWordsOfAStopAreNotShown(t *testing.T) {
	for name, c := range map[string]struct {
		evs  []realtime.Event
		ends eventKind
		want []string
	}{
		"a stop": {[]realtime.Event{saying("Aus", 4), {Kind: realtime.Saying, Text: "What should I turn off?"},
			saying("Aus", 8)}, evStopped, nil},
		"a stop whose answer's words come first": {[]realtime.Event{
			{Kind: realtime.Saying, Text: "What should I turn off?", Heard: "Aus"}, saying("Aus", 12)}, evStopped, nil},
		"one that goes on": {[]realtime.Event{saying("Aus", 4), {Kind: realtime.Saying, Text: "From here."},
			saying("Aus welchem Land", 4), {Kind: realtime.Done}}, evRunEnd, []string{"From here."}},
	} {
		g, s := openTurn(t)
		kinds, _, _ := answered(t, g, s, c.evs...)
		if got := g.progress(); kinds[len(kinds)-1] != c.ends || !slices.Equal(got, c.want) {
			t.Errorf("%s: told %v, shown %q, want %q", name, kinds, got, c.want)
		}
	}
}

// What may be the answer said again after a call is not shown until it turns out to be another, and then
// every item of it is.
func TestRealtimeWordsHeldAsARepeat(t *testing.T) {
	said := func(s string) realtime.Event { return realtime.Event{Kind: realtime.Said, Text: s} }
	audio := saying("", 2)
	for name, c := range map[string]struct {
		after []realtime.Event
		want  []string
	}{
		"said again": {[]realtime.Event{audio, said("It is on.")}, []string{"It is on."}},
		"another": {[]realtime.Event{audio, said("It is on."), said("The door is open.")},
			[]string{"It is on.", "It is on. It is on. The door is open."}},
	} {
		g, s := openTurn(t)
		evs := append([]realtime.Event{audio, said("It is on."),
			{Kind: realtime.Call, CallID: "1", Name: "HassTurnOn", Args: "{}"}, {Kind: realtime.Calls}}, c.after...)
		answered(t, g, s, append(evs, realtime.Event{Kind: realtime.Done})...)
		if got := g.progress(); !slices.Equal(got, c.want) {
			t.Errorf("%s: shown %q, want %q", name, got, c.want)
		}
	}
}

// progress is the words of the answer told as it was said.
func (g *rtRig) progress() (out []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, e := range g.posted {
		if e.kind == evReplyProgress {
			out = append(out, e.text)
		}
	}
	return out
}
