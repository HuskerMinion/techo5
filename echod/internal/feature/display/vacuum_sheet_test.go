//go:build !dot && !spot

package display

import (
	"encoding/json"
	"image"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
)

// The sheet has a run key and a dock key only where the vacuum takes them, the run key pausing it (or
// stopping it, where it cannot pause) while it cleans; every part is on the sheet and the sheet on the
// panel.
func TestTheVacuumSheetOffersWhatTheVacuumTakes(t *testing.T) {
	for _, c := range []struct {
		name       string
		now        vacuumNow
		run, dock  int
		service    string
		wide, high int
	}{
		{"every feature, docked", vacuumNow{Entity: "vacuum.a", State: "docked", Features: 31676}, 1, 1, "vacuum.start", showWide, showHigh},
		{"every feature, cleaning", vacuumNow{Entity: "vacuum.a", State: "cleaning", Features: 31676}, 1, 1, "vacuum.pause", showWide, showHigh},
		{"no pause, cleaning", vacuumNow{Entity: "vacuum.b", State: "cleaning", Features: vacuumStop | vacuumStart}, 1, 0, "vacuum.stop", showWide, showHigh},
		{"start and dock only, cleaning", vacuumNow{Entity: "vacuum.c", State: "cleaning", Features: vacuumStart | vacuumReturnHome}, 0, 1, "", showWide, showHigh},
		{"says nothing", vacuumNow{Entity: "vacuum.d", State: "idle", Features: -1}, 1, 1, "vacuum.start", 1280, 800},
	} {
		img := image.NewRGBA(image.Rect(0, 0, c.wide, c.high))
		r := newRenderer(img)
		r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardTessera, tessOn: true,
			dashVacuum: &vacuumView{now: c.now}})
		r.zmu.Lock()
		zones, card := r.vacuumZones, r.vacuumCard
		r.zmu.Unlock()
		count := map[int]int{}
		for _, z := range zones {
			count[z.kind]++
			if !z.r.In(card) {
				t.Errorf("%s: part %d at %v outside the sheet %v", c.name, z.kind, z.r, card)
			}
		}
		if card.Empty() || !card.In(img.Bounds()) {
			t.Errorf("%s: the sheet %v is not on the panel", c.name, card)
		}
		if count[vacuumPartRun] != c.run || count[vacuumPartDock] != c.dock || count[vacuumPartDone] != 1 {
			t.Errorf("%s: parts %v, want %d run, %d dock, done", c.name, count, c.run, c.dock)
		}
		if service, _, _, _ := c.now.runService(); service != c.service {
			t.Errorf("%s: the run key calls %q, want %q", c.name, service, c.service)
		}
	}
}

// What a key asked for is shown while Home Assistant still says what it said, and for vacuumHold at
// most: a vacuum that never does it is not shown doing it.
func TestTheVacuumSheetShowsWhatWasAskedForAWhile(t *testing.T) {
	docked := vacuumNow{State: "docked"}
	s := vacuumSheet{asked: "cleaning", from: "docked", at: time.Now()}
	if got := s.over(docked).State; got != "cleaning" {
		t.Errorf("just asked: %q", got)
	}
	if got := s.over(vacuumNow{State: "error"}).State; got != "error" {
		t.Errorf("Home Assistant said another: %q", got)
	}
	s.at = time.Now().Add(-vacuumHold - time.Second)
	if got := s.over(docked).State; got != "docked" {
		t.Errorf("asked long ago: %q", got)
	}
}

// A vacuum's state and attributes as its tile carries them: the name and the features, every one where
// it says none.
func TestVacuumOf(t *testing.T) {
	v := vacuumOf("vacuum.robot", "docked", map[string]any{"friendly_name": "Robot", "supported_features": 31676.0})
	if v.Name != "Robot" || v.Features != 31676 || !v.has(vacuumReturnHome) {
		t.Errorf("got %+v", v)
	}
	v = vacuumOf("vacuum.x", "idle", map[string]any{})
	if v.Features != -1 || !v.has(vacuumStart) || !v.has(vacuumPause) {
		t.Errorf("got %+v", v)
	}
}

// vacuumLayout is a Tessera layout with a vacuum, docked, beside a light.
func vacuumLayout() *tessera.Layout {
	slot := func(n int) *int { return &n }
	return &tessera.Layout{
		Rev:   "0123456789abcdef",
		Begin: tessera.Begin{Pages: 1, Tiles: 2},
		Pages: []tessera.Page{{P: 0, Title: "Home", Items: json.RawMessage(`[]`)}},
		Tiles: []tessera.Tile{
			{I: 0, Slot: slot(0), Entity: "vacuum.robot", Name: "Robot", State: "docked", O: json.RawMessage(`{}`),
				A: json.RawMessage(`{"supported_features":31676}`)},
			{I: 1, Slot: slot(1), Entity: "light.desk", Name: "Desk", State: "on", O: json.RawMessage(`{}`), A: json.RawMessage(`{}`)},
		},
	}
}

// A tap on a vacuum's tile opens its sheet and calls nothing; on the sheet start and dock call their
// actions on the vacuum, the sheet shows what start asked until Home Assistant says (dock asks a docked
// vacuum for nothing it would show), and Done puts it away.
func TestATapOnAVacuumOpensItsSheet(t *testing.T) {
	if !slices.Contains(dashboard.Modes(), config.DashboardTessera) {
		t.Skip("no Tessera on this device: the dashboard is Off in that mode")
	}
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardTessera); err != nil {
		t.Fatal(err)
	}
	tessera.Preview(vacuumLayout(), 4, 2)
	t.Cleanup(func() { tessera.Preview(nil, 0, 0) })
	got := tessCalls(t)

	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	draw := func(d *Display) {
		v, on := tessera.Current()
		s := scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardTessera, tessera: v, tessOn: on}
		d.tessSheetViews(&s)
		r.draw(s)
	}
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	draw(d)
	var at image.Point
	zones, _ := r.dash()
	for _, z := range zones {
		if z.entity == "vacuum.robot" {
			at = image.Pt((z.r.Min.X+z.r.Max.X)/2, (z.r.Min.Y+z.r.Max.Y)/2)
		}
	}
	d.tessTap(at.X, at.Y)
	v := d.vacuumViewNow()
	if v == nil || v.now.Name != "Robot" || v.now.State != "docked" {
		t.Fatalf("a tap on the vacuum opened %+v", v)
	}
	if c := got(); len(c) != 0 {
		t.Fatalf("the tap called %+v", c)
	}

	part := func(kind int) image.Point {
		t.Helper()
		draw(d)
		r.zmu.Lock()
		defer r.zmu.Unlock()
		for _, z := range r.vacuumZones {
			if z.kind == kind {
				return image.Pt((z.r.Min.X+z.r.Max.X)/2, (z.r.Min.Y+z.r.Max.Y)/2)
			}
		}
		t.Fatalf("the sheet has no part %d", kind)
		return image.Point{}
	}
	p := part(vacuumPartRun)
	d.tessTap(p.X, p.Y)
	if c := got(); len(c) != 1 || c[0].Service != "vacuum.start" || c[0].Data["entity_id"] != "vacuum.robot" {
		t.Fatalf("start called %+v", c)
	}
	if v := d.vacuumViewNow(); v == nil || v.now.State != "cleaning" {
		t.Fatalf("after start the sheet shows %+v", v)
	}
	if _, _, ok := tessera.Entity("vacuum.robot"); !ok {
		t.Fatal("the vacuum's tile went")
	}

	p = part(vacuumPartDock)
	d.tessTap(p.X, p.Y)
	if c := got(); len(c) != 2 || c[1].Service != "vacuum.return_to_base" || c[1].Data["entity_id"] != "vacuum.robot" {
		t.Fatalf("dock called %+v", c)
	}
	if v := d.vacuumViewNow(); v == nil || v.now.State != "docked" {
		t.Fatalf("after dock the docked vacuum's sheet shows %+v", v)
	}

	p = part(vacuumPartDone)
	d.tessTap(p.X, p.Y)
	if d.colorOpen() {
		t.Fatal("Done left the sheet up")
	}
	if c := got(); len(c) != 2 {
		t.Fatalf("Done called %+v", c[2:])
	}
}
