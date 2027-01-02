package voice

import (
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/mcp"
	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
)

// sizeTold is the instructions of these tests' sessions, and sizeTools Home Assistant's tools: one with a
// description past what a tool may bring, and parameters. None of their words may reach the log.
const sizeTold = "You are a voice assistant. Never open the garage door after ten in the evening."

func sizeTools() []mcp.Tool {
	return []mcp.Tool{
		{Name: "HassTurnOn", Description: "Turns on a device or entity"},
		{Name: "script__set_volume", Description: strings.Repeat("Lauter oder leiser für den genannten Raum. ", 30),
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{
				"volume_level": map[string]any{"type": "integer", "description": "The volume in percent"}}}},
		{Name: "script__movie_night", Description: "Dims the lights and turns the television on for a film."},
	}
}

// sizeRig is a rig whose sessions open with sizeTold and sizeTools, its log kept, on a clock that stands
// until it is moved.
type sizeRig struct {
	*rtRig
	log   *syncBuffer
	ha    *countingMCP
	opens int
	clock sync.Mutex
	at    time.Time
}

func newSizeRig(t *testing.T) *sizeRig {
	t.Helper()
	g := &sizeRig{rtRig: newRTRig(t), log: &syncBuffer{}, ha: &countingMCP{tools: sizeTools()},
		at: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)}
	g.r.mcpFor = func(string) mcpClient { return g.ha }
	g.r.now = func() time.Time { g.clock.Lock(); defer g.clock.Unlock(); return g.at }
	wasTold := instructions
	instructions = func(time.Time) string { return sizeTold }
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(g.log, nil)))
	t.Cleanup(func() { instructions = wasTold; slog.SetDefault(old) })
	return g
}

func (g *sizeRig) advance(d time.Duration) { g.clock.Lock(); g.at = g.at.Add(d); g.clock.Unlock() }

// open is a turn's session, open and logged as such.
func (g *sizeRig) open(t *testing.T) *fakeSession {
	t.Helper()
	_ = g.r.Start("")
	s := g.waitDial(t)
	g.opens++
	waitUntilT(t, func() bool { return len(g.lines("session open")) == g.opens })
	return s
}

// answers waits until n answers of the rig's sessions have ended.
func (g *sizeRig) answers(t *testing.T, n int) {
	t.Helper()
	waitUntilT(t, func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		ended := 0
		for _, e := range g.posted {
			if e.kind == evRunEnd {
				ended++
			}
		}
		return ended >= n
	})
}

// lines is the log's lines that say msg, without the time in front.
func (g *sizeRig) lines(msg string) []string {
	var out []string
	for _, l := range strings.Split(g.log.String(), "\n") {
		if _, rest, ok := strings.Cut(l, " level="); ok && strings.Contains(rest, `msg="realtime: `+msg+`"`) {
			out = append(out, "level="+rest)
		}
	}
	return out
}

// only is the one line of the log that says msg.
func (g *sizeRig) only(t *testing.T, msg string) string {
	t.Helper()
	l := g.lines(msg)
	if len(l) != 1 {
		t.Fatalf("%d lines say %q in\n%s", len(l), msg, g.log.String())
	}
	return l[0]
}

// A session's size is logged as it opens, that the provider took it when it says so, and what the provider
// counted with its first answer, once: in sizes and names, never the instructions, a description, the key or
// the token.
func TestASessionsSizeIsLogged(t *testing.T) {
	g := newSizeRig(t)
	s := g.open(t)
	if got, want := g.only(t, "Home Assistant's tools listed"), `level=INFO msg="realtime: Home Assistant's tools listed" `+
		`tools=3 chars=1480 cut=1 largest="script__set_volume 1183, script__movie_night 167, HassTurnOn 130"`; got != want {
		t.Errorf("listed\n%s\nwant\n%s", got, want)
	}
	if got, want := g.only(t, "session open"), `level=INFO msg="realtime: session open" provider=openai model=gpt-realtime `+
		`functions=5 instructions_chars=79 tools_chars=1699 about_tokens=511`; got != want {
		t.Errorf("open\n%s\nwant\n%s", got, want)
	}
	if l := g.lines("session accepted"); len(l) != 0 {
		t.Errorf("accepted before the provider said so: %q", l)
	}

	g.advance(212 * time.Millisecond)
	s.events <- realtime.Event{Kind: realtime.Accepted}
	s.events <- realtime.Event{Kind: realtime.Counted, TextTokens: 450, CachedTokens: 64}
	s.events <- realtime.Event{Kind: realtime.Done}
	g.answers(t, 1)
	if got, want := g.only(t, "session accepted"), `level=INFO msg="realtime: session accepted" after=212ms`; got != want {
		t.Errorf("accepted\n%s\nwant\n%s", got, want)
	}
	measured := `level=INFO msg="realtime: session start measured" text_tokens=450 cached_tokens=64 about_tokens=511 factor=0.88`
	if got := g.only(t, "session start measured"); got != measured {
		t.Errorf("measured\n%s\nwant\n%s", got, measured)
	}

	// A follow-up's answer has the conversation in it: it is not the session's start, and is not logged.
	if err := g.r.resume(g.r.generation()); err != nil {
		t.Fatal(err)
	}
	s.events <- realtime.Event{Kind: realtime.Counted, TextTokens: 900, CachedTokens: 450}
	s.events <- realtime.Event{Kind: realtime.Done}
	g.answers(t, 2)
	if got := g.only(t, "session start measured"); got != measured {
		t.Errorf("after the follow-up\n%s", got)
	}

	for _, secret := range []string{"garage", "genannten", "television", "percent", "sk-test", "ha-token"} {
		if strings.Contains(g.log.String(), secret) {
			t.Errorf("%q is in the log:\n%s", secret, g.log.String())
		}
	}
}

// A session whose first answer comes with no count logs none: not for that answer, and not from a later
// one, which is no longer the session's start. An answer that called a function is the first as well.
func TestASessionWithNoCountLogsNoneMeasured(t *testing.T) {
	for _, c := range []struct {
		first string
		ends  int // answers ended once the next one has
	}{{realtime.Done, 2}, {realtime.Interrupt, 2}, {realtime.Calls, 1}} {
		t.Run(c.first, func(t *testing.T) {
			g := newSizeRig(t)
			s := g.open(t)
			s.events <- realtime.Event{Kind: c.first}
			s.events <- realtime.Event{Kind: realtime.Counted, TextTokens: 900}
			s.events <- realtime.Event{Kind: realtime.Done}
			g.answers(t, c.ends)
			if l := g.lines("session start measured"); len(l) != 0 {
				t.Errorf("%q", l)
			}
		})
	}
}

// A count with the first answer of each session is logged for each: the next wake word's session is
// measured anew.
func TestEachSessionIsMeasured(t *testing.T) {
	g := newSizeRig(t)
	for i := range 2 {
		s := g.open(t)
		s.events <- realtime.Event{Kind: realtime.Counted, TextTokens: 500}
		s.events <- realtime.Event{Kind: realtime.Calls}
		s.events <- realtime.Event{Kind: realtime.Counted, TextTokens: 600}
		s.events <- realtime.Event{Kind: realtime.Done}
		g.answers(t, i+1)
		if l := g.lines("session start measured"); len(l) != i+1 || !strings.Contains(l[i], "text_tokens=500 ") {
			t.Fatalf("session %d: %q", i+1, l)
		}
		_ = g.r.Stop()
		g.r.counting.Wait()
	}
}

// A session told the last exchanges as it opens is measured as any other: the device's estimate is of the
// instructions and the functions, the same as the session before it, and the provider's count, which has the
// note in it, is logged with that session's first answer. None of what was remembered is logged for it.
func TestASessionToldTheLastExchangesIsMeasured(t *testing.T) {
	g := newSizeRig(t)
	if err := config.Set().Security().WordsKept(true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = config.Set().Security().WordsKept(false) })
	s := g.open(t)
	s.events <- realtime.Event{Kind: realtime.Heard, Text: "open the awning"}
	s.events <- realtime.Event{Kind: realtime.Counted, TextTokens: 450}
	s.events <- realtime.Event{Kind: realtime.Said, Text: "The awning is open."}
	s.events <- realtime.Event{Kind: realtime.Done}
	g.answers(t, 1)
	_ = g.r.Stop()
	g.r.counting.Wait()

	s = g.open(t)
	g.opened(t, s)
	if note := toldAtOpen(t, s); !strings.Contains(note, "awning") {
		t.Fatalf("the second session was told %q", note)
	}
	waitUntilT(t, func() bool { return len(g.lines("the session has the last exchanges")) == 1 })
	s.events <- realtime.Event{Kind: realtime.Counted, TextTokens: 520, CachedTokens: 384}
	s.events <- realtime.Event{Kind: realtime.Done}
	g.answers(t, 2)
	l := g.lines("session start measured")
	if len(l) != 2 || !strings.HasSuffix(l[0], "text_tokens=450 cached_tokens=0 about_tokens=511 factor=0.88") ||
		!strings.HasSuffix(l[1], "text_tokens=520 cached_tokens=384 about_tokens=511 factor=1.02") {
		t.Fatalf("measured: %q", l)
	}
	if open := g.lines("session open"); len(open) != 2 || !strings.HasSuffix(open[1], "about_tokens=511") {
		t.Errorf("open: %q", open)
	}
	if strings.Contains(g.log.String(), "awning") {
		t.Errorf("what was remembered is in the log:\n%s", g.log.String())
	}
}

// Home Assistant's tools are measured as they are listed, and logged when the list is another than the last:
// not at each wake word, and not for a listing that brought the same.
func TestHomeAssistantsToolsAreLoggedWhenTheyChange(t *testing.T) {
	g := newSizeRig(t)
	relist := func(lists int) {
		t.Helper()
		g.advance(haStale + time.Second)
		g.r.haTools("ha-token")
		waitUntilT(t, func() bool { return g.ha.count() == lists })
		waitUntilT(t, func() bool { g.r.haMu.Lock(); defer g.r.haMu.Unlock(); return !g.r.haBusy })
	}
	g.r.haTools("ha-token")
	g.r.haTools("ha-token")
	relist(2)
	if l := g.lines("Home Assistant's tools listed"); len(l) != 1 {
		t.Fatalf("the same list logged %d times", len(l))
	}

	// A description changed, with nothing else: the list is another.
	g.ha.mu.Lock()
	g.ha.tools[0].Description = "Turns on a device, an entity or an area"
	g.ha.mu.Unlock()
	relist(3)
	l := g.lines("Home Assistant's tools listed")
	if len(l) != 2 || !strings.Contains(l[1], "tools=3 chars=1492 cut=1 ") {
		t.Fatalf("after a change: %q", l)
	}
	relist(4)
	if l := g.lines("Home Assistant's tools listed"); len(l) != 2 {
		t.Fatalf("the same list logged again: %q", l)
	}
}

// A tool left out for its parameters, or for a name the list had before, is in none of the numbers; the
// largest are three at most, largest first, by name and size alone.
func TestMeasureHA(t *testing.T) {
	long := map[string]any{"type": "object", "description": strings.Repeat("x", maxToolSchema)}
	list := append(sizeTools(), mcp.Tool{Name: "script__too_long", InputSchema: long},
		mcp.Tool{Name: "GetLiveContext", Description: strings.Repeat("語", 400)},
		mcp.Tool{Name: "HassTurnOn", Description: strings.Repeat("The second of a name. ", 100)})
	m := measureHA(realtime.OpenAI, list)
	if m.tools != 4 || m.cut != 2 || m.largest != "script__set_volume 1183, GetLiveContext 448, script__movie_night 167" {
		t.Errorf("%+v", m)
	}
	// Characters, not bytes, of what goes: the description cut to 1,024 bytes is 341 of these.
	if want := 1480 + 448; m.chars != want {
		t.Errorf("%d characters, want %d", m.chars, want)
	}
	if again := measureHA(realtime.OpenAI, list); !again.same(m) {
		t.Errorf("the same list measured as another: %+v", again)
	}
	// Gemini is sent a function with less around it.
	if other := measureHA(realtime.Gemini, list); other.same(m) || other.tools != m.tools || other.chars >= m.chars {
		t.Errorf("Gemini is sent the same as OpenAI: %+v", other)
	}
	if none := measureHA(realtime.OpenAI, nil); none.tools != 0 || none.chars != 0 || none.largest != "" {
		t.Errorf("no tools: %+v", none)
	}
}

// A session's size is its instructions' characters and its functions' as they go, and about how many tokens
// both are.
func TestSessionSize(t *testing.T) {
	c := realtime.Config{Provider: realtime.OpenAI, Instructions: "Antworte kurz, höchstens zwei Sätze.",
		Functions: []realtime.Function{{Name: "set_timer", Description: "a timer"}}}
	// {"description":"a timer","name":"set_timer","parameters":{"properties":{},"type":"object"},"type":"function"}
	if instr, tools, about := sessionSize(c); instr != 36 || tools != 109 || about != 11+32 {
		t.Errorf("%d characters of instructions, %d of tools, about %d tokens", instr, tools, about)
	}
	if instr, tools, about := sessionSize(realtime.Config{Provider: realtime.OpenAI}); instr != 0 || tools != 0 || about != 0 {
		t.Errorf("nothing: %d, %d, %d", instr, tools, about)
	}
}

// That the provider took the session, and what it counted, are none of an answer: a chosen model refused
// after them still gives way to the provider's own, and what was said goes to that one.
func TestAModelRefusedAfterItTookTheSession(t *testing.T) {
	old := newFakeSession()
	g := newChosenRig(t, func() (rtSession, error) { return old, nil })
	_ = g.r.Start("")
	g.open(t)
	_ = g.r.Audio(frame(800))
	_ = g.r.End()
	old.events <- realtime.Event{Kind: realtime.Accepted}
	old.events <- realtime.Event{Kind: realtime.Counted, TextTokens: 450}
	waitUntilT(t, func() bool { return strings.Contains(g.log.String(), "session start measured") })
	old.events <- realtime.Event{Kind: realtime.Failed, Err: errQuota}
	s := g.waitDial(t)
	waitUntilT(t, s.has(800, 1))
	s.events <- realtime.Event{Kind: realtime.Said, Text: "It is noon."}
	s.events <- realtime.Event{Kind: realtime.Done}
	g.waitPosted(t, evRunEnd)
	if l := g.log.String(); strings.Count(l, "session accepted") != 1 || strings.Count(l, "session open") != 2 ||
		strings.Count(l, "answered=gpt-realtime refused=the-new-one") != 1 {
		t.Errorf("the log says\n%s", l)
	}
	if g.errors() != 0 {
		t.Error("the turn failed")
	}
	g.tried(t, "the-new-one", "")
}
