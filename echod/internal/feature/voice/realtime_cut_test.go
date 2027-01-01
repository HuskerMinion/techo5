package voice

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/mcp"
)

// cutRig is a rig whose Home Assistant lists what m is given, with a clock to make a list stale and the
// log kept.
type cutRig struct {
	*rtRig
	m   *countingMCP
	log *syncBuffer

	clock sync.Mutex
	now   time.Time
}

func newCutRig(t *testing.T, tools ...mcp.Tool) *cutRig {
	t.Helper()
	g := &cutRig{rtRig: newRTRig(t), m: &countingMCP{tools: tools}, log: &syncBuffer{}, now: time.Unix(1_000_000, 0)}
	g.r.mcpFor = func(string) mcpClient { return g.m }
	g.r.now = func() time.Time { g.clock.Lock(); defer g.clock.Unlock(); return g.now }
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(g.log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return g
}

// listed has Home Assistant's tools listed once more, as a wake word does once the list is stale, and
// waits for the listing to be kept.
func (g *cutRig) listed(t *testing.T) {
	t.Helper()
	before := g.m.count()
	g.clock.Lock()
	g.now = g.now.Add(haStale + time.Second)
	g.clock.Unlock()
	g.r.haTools("ha-token")
	waitUntilT(t, func() bool {
		g.r.haMu.Lock()
		defer g.r.haMu.Unlock()
		return g.m.count() == before+1 && !g.r.haBusy
	})
}

// set changes what Home Assistant lists.
func (g *cutRig) set(left mcp.Left, tools ...mcp.Tool) {
	g.m.mu.Lock()
	defer g.m.mu.Unlock()
	g.m.tools, g.m.left = tools, left
}

// lines is the log's lines about tools cut or left out, without their time.
func (g *cutRig) lines() []string {
	var out []string
	for _, l := range strings.Split(g.log.String(), "\n") {
		if _, rest, ok := strings.Cut(l, " level="); ok && (strings.Contains(rest, "is cut") || strings.Contains(rest, "left out")) {
			out = append(out, "level="+rest)
		}
	}
	return out
}

func sameCutLines(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("logged %d lines, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d:\n%s\nwant\n%s", i, got[i], want[i])
		}
	}
}

// A description longer than the model is given is named in the log with its length, once: not again while
// the list stays as it is, however often it is listed and whatever wake words come, and again once the
// list has changed. None of a description's words are logged.
func TestACutDescriptionIsLoggedOncePerList(t *testing.T) {
	long := mcp.Tool{Name: "script__set_volume", Description: "Sets the volume. " + strings.Repeat("private words ", 100)}
	short := mcp.Tool{Name: "script__movie_night", Description: "Starts the movie night."}
	// Exactly the most a description may be is not cut.
	fits := mcp.Tool{Name: "script__fits", Description: strings.Repeat("a", maxToolDescription)}
	g := newCutRig(t, long, short, fits)
	const cut = `level=WARN msg="realtime: a Home Assistant tool's description is cut, the model sees only its start" name=script__set_volume bytes=1417 limit=1024`

	if ts := g.r.haTools("ha-token"); len(ts) != 3 {
		t.Fatalf("%v", ts)
	}
	sameCutLines(t, g.lines(), cut)

	// Wake words on the kept list, and the same list listed again.
	g.r.haTools("ha-token")
	g.r.haTools("ha-token")
	g.listed(t)
	g.listed(t)
	sameCutLines(t, g.lines(), cut)

	// The list changes: another tool comes, and one more description is too long.
	longer := mcp.Tool{Name: "script__scene", Description: strings.Repeat("é", 600)}
	g.set(mcp.Left{}, long, short, fits, longer)
	g.listed(t)
	const cutScene = `level=WARN msg="realtime: a Home Assistant tool's description is cut, the model sees only its start" name=script__scene bytes=1200 limit=1024`
	sameCutLines(t, g.lines(), cut, cut, cutScene)

	// A tool left out for its parameters is the turn's to log, not named here for its description too.
	wide := mcp.Tool{Name: "script__wide", Description: long.Description,
		InputSchema: map[string]any{"description": strings.Repeat("p", maxToolSchema)}}
	g.set(mcp.Left{}, short, wide)
	g.listed(t)
	sameCutLines(t, g.lines(), cut, cut, cutScene)

	// So is a tool left out for its name: one of the device's own, or one the list has had already.
	g.set(mcp.Left{}, short, mcp.Tool{Name: "set_timer", Description: long.Description},
		mcp.Tool{Name: short.Name, Description: long.Description})
	g.listed(t)
	sameCutLines(t, g.lines(), cut, cut, cutScene)

	if strings.Contains(g.log.String(), "private") || strings.Contains(g.log.String(), "Sets the volume") {
		t.Fatalf("a description's words were logged:\n%s", g.log.String())
	}
}

// Tools the listing left out are logged with it, once per list as well: those past the most taken, and
// those with names that are not tool names, quoted, since they are whatever the server sent.
func TestToolsLeftOutOfTheListAreLogged(t *testing.T) {
	g := newCutRig(t, mcp.Tool{Name: "script__movie_night"})
	g.r.haTools("ha-token")
	sameCutLines(t, g.lines())

	left := mcp.Left{
		Over: 2, OverNames: []string{"script__scene_128", "script__scene_129"},
		Misnamed: 3, MisnamedNames: []string{"turn on", "", "x\nlevel=WARN msg=forged"},
	}
	g.set(left, mcp.Tool{Name: "script__movie_night"})
	g.listed(t)
	want := []string{
		`level=WARN msg="realtime: Home Assistant tools left out: more than the device takes" limit=128 left_out=2 first="script__scene_128 script__scene_129"`,
		`level=WARN msg="realtime: Home Assistant tools left out: their names are not tool names" left_out=3 first="\"turn on\" \"\" \"x\\nlevel=WARN msg=forged\""`,
	}
	sameCutLines(t, g.lines(), want...)
	if strings.Contains(g.log.String(), "\nlevel=WARN msg=forged") {
		t.Fatalf("a name wrote a line of its own:\n%s", g.log.String())
	}

	// The same list again says nothing; one more left out does.
	g.listed(t)
	sameCutLines(t, g.lines(), want...)
	left.Over = 3
	g.set(left, mcp.Tool{Name: "script__movie_night"})
	g.listed(t)
	if got := g.lines(); len(got) != 4 || !strings.Contains(got[2], "left_out=3") {
		t.Fatalf("%s", strings.Join(got, "\n"))
	}
}

// Another token's list is a new list: what is cut in it is logged for it.
func TestACutDescriptionIsLoggedForAnotherToken(t *testing.T) {
	g := newCutRig(t, mcp.Tool{Name: "script__set_volume", Description: strings.Repeat("a", maxToolDescription+1)})
	g.r.haTools("ha-token")
	g.r.haTools("another")
	if got := g.lines(); len(got) != 2 || !strings.HasSuffix(got[1], fmt.Sprintf("bytes=%d limit=%d", maxToolDescription+1, maxToolDescription)) {
		t.Fatalf("%s", strings.Join(got, "\n"))
	}
}
