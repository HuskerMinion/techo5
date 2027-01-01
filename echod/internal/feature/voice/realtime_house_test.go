package voice

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/mcp"
	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
)

// scriptMCP is a Home Assistant whose Assist tools are scripts, as 2026.12 names them.
type scriptMCP struct{ mcpClient }

func (scriptMCP) Tools(context.Context) ([]mcp.Tool, mcp.Left, error) {
	return []mcp.Tool{{Name: "script__movie_night"}, {Name: "script__volume"}, {Name: "script__read_news"}}, mcp.Left{}, nil
}

// houseRig is a turn open on scriptMCP's tools, with these house tools.
func houseRig(t *testing.T, house ...string) (*rtRig, *fakeSession) {
	t.Helper()
	g := newRTRig(t)
	if err := config.Set().Realtime().SetHouseTools(house); err != nil {
		t.Fatal(err)
	}
	g.r.mcpFor = func(string) mcpClient { return scriptMCP{g.mcp} }
	_ = g.r.Start("")
	return g, g.waitDial(t)
}

// callAll calls names one after another, and is what each came to.
func (s *fakeSession) callAll(t *testing.T, names ...string) []string {
	t.Helper()
	s.mu.Lock()
	had := len(s.results)
	s.mu.Unlock()
	for _, n := range names {
		s.events <- realtime.Event{Kind: realtime.Call, CallID: "c", Name: n, Args: `{}`}
	}
	waitUntilT(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.results) == had+len(names) })
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.results[had:]...)
}

// followUp is the turn listening again with its session kept open, as after an answer that asks something.
func (g *rtRig) followUp(t *testing.T) {
	t.Helper()
	waitUntilT(t, func() bool { g.r.mu.Lock(); defer g.r.mu.Unlock(); return g.r.turn != nil })
	if err := g.r.resume(g.r.generation()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-g.dialed:
		t.Fatal("the follow-up dialed a session of its own")
	case <-time.After(50 * time.Millisecond):
	}
}

// With no house tools, a script is taken to bring outside words in, as before there was a list: the
// second one of a turn is refused.
func TestAScriptHoldsTheTurnBackWithNoHouseTools(t *testing.T) {
	_, s := houseRig(t)
	got := s.callAll(t, "script__movie_night", "script__movie_night")
	if got[0] != "script__movie_night=done script__movie_night" || got[1] != "script__movie_night=refused" {
		t.Fatalf("%v", got)
	}
}

// A house tool does not: it runs twice in a turn, and another after it. One that is not on the list still
// runs once and holds back what comes after it, a house tool too.
func TestHouseToolsRunAfterOneAnother(t *testing.T) {
	g, s := houseRig(t, "script__movie_night")
	got := s.callAll(t, "script__movie_night", "script__movie_night", "script__volume", "script__movie_night")
	want := []string{"script__movie_night=done script__movie_night", "script__movie_night=done script__movie_night",
		"script__volume=done script__volume", "script__movie_night=refused"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v, want %v", got, want)
		}
	}
	g.mcp.mu.Lock()
	defer g.mcp.mu.Unlock()
	if len(g.mcp.calls) != 3 {
		t.Fatalf("Home Assistant was called %v", g.mcp.calls)
	}
}

// A follow-up is the same turn: house tools go on running in it, and what a tool that is not on the list
// held back stays held back, a house tool with it.
func TestHouseToolsInAFollowUp(t *testing.T) {
	const done, refused = "script__movie_night=done script__movie_night", "script__movie_night=refused"
	g, s := houseRig(t, "script__movie_night")
	if got := s.callAll(t, "script__movie_night"); got[0] != done {
		t.Fatalf("%v", got)
	}
	g.followUp(t)
	if got := s.callAll(t, "script__movie_night", "script__volume"); got[0] != done || got[1] != "script__volume=done script__volume" {
		t.Fatalf("in the follow-up: %v", got)
	}
	g.followUp(t)
	if got := s.callAll(t, "script__movie_night", "script__volume"); got[0] != refused || got[1] != "script__volume=refused" {
		t.Fatalf("in the follow-up after a script that is not a house tool: %v", got)
	}
}

// The provider's own model, answering for a chosen one it refused, is the same turn with the same house tools.
func TestHouseToolsWhenTheChosenModelIsRefused(t *testing.T) {
	g := newChosenRig(t, func() (rtSession, error) { return nil, errQuota })
	if err := config.Set().Realtime().SetHouseTools([]string{"script__movie_night"}); err != nil {
		t.Fatal(err)
	}
	g.r.mcpFor = func(string) mcpClient { return scriptMCP{g.mcp} }
	_ = g.r.Start("")
	s := g.waitDial(t)
	g.open(t)
	g.tried(t, "the-new-one", "")
	got := s.callAll(t, "script__movie_night", "script__movie_night", "script__volume", "script__volume")
	if got[1] != "script__movie_night=done script__movie_night" || got[2] != "script__volume=done script__volume" || got[3] != "script__volume=refused" {
		t.Fatalf("%v", got)
	}
}

// A name that says it reads from outside holds the turn back whatever the list says.
func TestAHouseToolNamedForOutsideWordsStillHoldsTheTurnBack(t *testing.T) {
	_, s := houseRig(t, "script__movie_night", "script__read_news")
	got := s.callAll(t, "script__read_news", "script__movie_night")
	if got[0] != "script__read_news=done script__read_news" || got[1] != "script__movie_night=refused" {
		t.Fatalf("%v", got)
	}
}

func TestHouseToolsAndOutsideWords(t *testing.T) {
	turn := &rtTurn{house: map[string]bool{"script__movie_night": true, "script__read_news": true,
		"script__Calendar_lights": true, "todo__get_items": true, "light__HassLightSet": true}}
	for name, want := range map[string]bool{
		"script__movie_night": false, "light__HassLightSet": false,
		// Not on the list, or not as it is written there.
		"script__volume": true, "script__movie_night_2": true, "Script__movie_night": true, "movie_night": true,
		// On it, and named for what they read.
		"script__read_news": true, "script__Calendar_lights": true, "todo__get_items": true,
	} {
		if got := turn.bringsOutside(name); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
	// A turn with no list is bringsOutsideWords and nothing else.
	none := &rtTurn{}
	for _, name := range []string{"script__movie_night", "HassTurnOn", "calendar__get_events", "homeassistant__GetLiveContext"} {
		if got, want := none.bringsOutside(name), bringsOutsideWords(name); got != want {
			t.Errorf("%s with no house tools: %v, want %v", name, got, want)
		}
	}
}

// The list is read as a turn opens: one changed while it is open is the next turn's.
func TestHouseToolsAreTheTurnsOwn(t *testing.T) {
	g, s := houseRig(t, "script__movie_night")
	if err := config.Set().Realtime().SetHouseTools(nil); err != nil {
		t.Fatal(err)
	}
	if got := s.callAll(t, "script__movie_night", "script__movie_night"); got[1] != "script__movie_night=done script__movie_night" {
		t.Fatalf("%v", got)
	}
	_ = g.r.Stop()
	g.gate.from, g.gate.read = false, false
	_ = g.r.Start("")
	s = g.waitDial(t)
	if got := s.callAll(t, "script__movie_night", "script__movie_night"); got[1] != "script__movie_night=refused" {
		t.Fatalf("the next turn: %v", got)
	}
}

// What is said again after a call (realtime_repeat.go): a house tool acts, as one of Home Assistant's own
// intents does, so the start of the answer said once more is cut; any other script is taken to have looked
// something up, and the shorter sentence is its answer.
func TestAHouseToolActsForWhatIsSaidAgain(t *testing.T) {
	const before, after = "Movie night is on for the evening.", "Movie night is on."
	for name, c := range map[string]struct {
		house  []string
		tool   string
		pieces int
		text   string
	}{
		"a house tool":    {[]string{"script__movie_night"}, "script__movie_night", 1, before},
		"no house tools":  {nil, "script__movie_night", 2, before + after},
		"named for news":  {[]string{"script__read_news"}, "script__read_news", 2, before + after},
		"another's on it": {[]string{"script__volume"}, "script__movie_night", 2, before + after},
	} {
		t.Run(name, func(t *testing.T) {
			g, s := houseRig(t, c.house...)
			audio := realtime.Event{Kind: realtime.Audio, PCM: make([]int16, 2400), Rate: 24000}
			for _, e := range []realtime.Event{audio, {Kind: realtime.Saying, Text: before},
				{Kind: realtime.Call, CallID: "c", Name: c.tool, Args: "{}"}, audio, {Kind: realtime.Saying, Text: after},
				{Kind: realtime.Done}} {
				s.events <- e
			}
			var text string
			var bytes, rate int
			for _, e := range g.waitPosted(t, evRunEnd) {
				switch e.kind {
				case evStreamAudio:
					bytes, rate = bytes+len(e.audio), e.rate
				case evReplyText:
					text = strings.TrimSpace(e.text)
				}
			}
			if text != c.text {
				t.Errorf("shown %q, want %q", text, c.text)
			}
			// Each piece of speech sent is a tenth of a second, so the seconds played times ten is how many
			// came through, with a little added so that a count a hair under a whole one is not cut down.
			if got := (float64(bytes)/2/float64(rate) + 0.02) * 10; int(got) != c.pieces {
				t.Errorf("%.2f pieces of speech played, want %d", got, c.pieces)
			}
		})
	}

	turn := &rtTurn{tools: map[string]mcp.Tool{"script__movie_night": {}, "script__volume": {}},
		house: map[string]bool{"script__movie_night": true}}
	if !turn.acts("script__movie_night", "done") || turn.acts("script__volume", "done") || turn.acts("script__movie_night", "error: no") {
		t.Error("a house tool that worked acts, and no other script")
	}
}
