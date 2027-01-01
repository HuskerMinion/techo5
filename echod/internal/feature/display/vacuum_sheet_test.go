//go:build !dot && !spot

package display

import (
	"encoding/json"
	"fmt"
	"image"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"unicode/utf8"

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
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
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

// vacuumRooms is n rooms, the first half on floor 0 and the rest on floor 1 when floors is set.
func vacuumRooms(n int, floors bool) []vacuumRoom {
	var out []vacuumRoom
	for i := range n {
		r := vacuumRoom{ID: fmt.Sprintf("area_%d", i), Name: fmt.Sprintf("Room %d", i)}
		if floors && i >= n/2 {
			r.Floor = 1
		}
		if i%2 == 0 {
			r.Icon = "sofa"
		}
		out = append(out, r)
	}
	return out
}

// Spot, Locate, the suction speeds and the rooms are each on the sheet only where the vacuum says it
// takes them, and never while it is unavailable; with rooms the sheet still fits the panel, every part
// on it and none over another, and shows a floor at a time and a page of rooms at a time.
func TestTheVacuumSheetOffersRoomsSpotLocateAndSuction(t *testing.T) {
	all := 31676 | vacuumCleanSpot
	speeds := []string{"silent", "standard", "strong", "turbo", "max"}
	for _, c := range []struct {
		name                                          string
		now                                           vacuumNow
		picks                                         []string
		spot, locate, speed, room, floor, more, clean int
	}{
		{"everything, one floor", vacuumNow{Entity: "vacuum.a", State: "docked", Features: all, Speeds: speeds, Speed: "turbo",
			Rooms: vacuumRooms(7, false)}, []string{"area_3"}, 1, 1, 5, 7, 0, 0, 1},
		{"two floors", vacuumNow{Entity: "vacuum.a", State: "docked", Features: all, Speeds: speeds,
			Rooms: vacuumRooms(10, true), Floors: []string{"Ground", ""}}, nil, 1, 1, 5, 5, 2, 0, 0},
		{"more rooms than fit", vacuumNow{Entity: "vacuum.a", State: "cleaning", Features: all,
			Rooms: vacuumRooms(24, false)}, []string{"area_0", "area_23"}, 1, 1, 0, -1, 0, -1, 1},
		{"no clean_area", vacuumNow{Entity: "vacuum.a", State: "docked", Features: all &^ vacuumCleanArea, Speeds: speeds,
			Rooms: vacuumRooms(7, false)}, nil, 1, 1, 5, 0, 0, 0, 0},
		{"says nothing", vacuumNow{Entity: "vacuum.a", State: "docked", Features: -1, Speeds: speeds,
			Rooms: vacuumRooms(7, false)}, nil, 0, 0, 0, 0, 0, 0, 0},
		{"unavailable", vacuumNow{Entity: "vacuum.a", State: "unavailable", Features: all, Speeds: speeds,
			Rooms: vacuumRooms(7, false)}, nil, 0, 0, 0, 0, 0, 0, 0},
		{"unlinked", vacuumNow{Entity: "vacuum.a", State: "docked", Features: 28700, Unmapped: true}, nil, 0, 0, 0, 0, 0, 0, 0},
	} {
		for _, size := range []image.Point{{showWide, showHigh}, {1280, 800}, {1920, 1080}} {
			img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
			r := newRenderer(img)
			r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardTessera, tessOn: true,
				dashVacuum: &vacuumView{now: c.now, picks: c.picks}})
			r.zmu.Lock()
			zones, card := r.vacuumZones, r.vacuumCard
			r.zmu.Unlock()
			name := fmt.Sprintf("%s at %v", c.name, size)
			if card.Empty() || !card.In(img.Bounds()) {
				t.Errorf("%s: the sheet %v is not on the panel", name, card)
			}
			count := map[int]int{}
			for i, z := range zones {
				count[z.kind]++
				if !z.r.In(card) {
					t.Errorf("%s: part %d at %v outside the sheet %v", name, z.kind, z.r, card)
				}
				for _, o := range zones[i+1:] {
					if z.r.Overlaps(o.r) {
						t.Errorf("%s: part %d at %v over part %d at %v", name, z.kind, z.r, o.kind, o.r)
					}
				}
			}
			want := map[int]int{vacuumPartSpot: c.spot, vacuumPartLocate: c.locate, vacuumPartSpeed: c.speed,
				vacuumPartFloor: c.floor, vacuumPartMore: c.more, vacuumPartClean: c.clean, vacuumPartDone: 1}
			if c.room >= 0 {
				want[vacuumPartRoom] = c.room
			} else {
				// As many as fit: a page of them and the key to the next on the Show 5, all of them
				// where there is room.
				delete(want, vacuumPartMore)
				paged := count[vacuumPartMore] == 1 && count[vacuumPartRoom] >= 3 && count[vacuumPartRoom] < len(c.now.Rooms)
				whole := count[vacuumPartMore] == 0 && count[vacuumPartRoom] == len(c.now.Rooms)
				if !(paged || whole) || (size.Y == showHigh && !paged) {
					t.Errorf("%s: %d rooms of %d, %d keys to the next page", name, count[vacuumPartRoom], len(c.now.Rooms), count[vacuumPartMore])
				}
			}
			for kind, n := range want {
				if count[kind] != n {
					t.Errorf("%s: %d of part %d, want %d (parts %v)", name, count[kind], kind, n, count)
				}
			}
		}
	}
	if !(vacuumNow{State: "docked", Features: 28700, Unmapped: true}).unlinked() {
		t.Error("a robot with no room linked does not say where to link them")
	}
	if (vacuumNow{State: "docked", Features: 28700 &^ vacuumCleanArea, Unmapped: true}).unlinked() {
		t.Error("a robot that cannot clean by area says to link its rooms")
	}
}

// Rooms that do not fit come a page at a time, the last place a key to the next page, and the pages
// go round; rooms that fit come all at once.
func TestRoomPage(t *testing.T) {
	rooms := []int{0, 1, 2, 3, 4, 5, 6}
	if got, more := roomPage(rooms, 9, 0); !slices.Equal(got, rooms) || more {
		t.Errorf("all fit: %v %v", got, more)
	}
	for page, want := range [][]int{{0, 1, 2}, {3, 4, 5}, {6}, {0, 1, 2}} {
		if got, more := roomPage(rooms, 4, page); !slices.Equal(got, want) || !more {
			t.Errorf("page %d: %v %v, want %v", page, got, more, want)
		}
	}
}

// vacuumRoomsLayout is a Tessera layout with a vacuum that offers everything, its rooms on two floors
// and its suction speeds with the add-on's words.
func vacuumRoomsLayout() *tessera.Layout {
	slot := func(n int) *int { return &n }
	x, _ := json.Marshal(map[string]any{
		"fan": map[string]any{"o": []string{"quiet", "max"}, "l": []string{"Quiet", "Max"}},
		"vc": map[string]any{
			"rooms": []any{
				[]any{"kitchen", "Kitchen", "", 0}, []any{"hall", "Hall", "", 0}, []any{"bath", "Bath", "", 0},
				[]any{"attic", "Attic", "", 1},
			},
			"floors": []string{"Ground", "Top"},
		},
	})
	a, _ := json.Marshal(map[string]any{"supported_features": 31676 | vacuumCleanSpot, "fan_speed": "quiet"})
	return &tessera.Layout{
		Rev:   "0123456789abcdef",
		Begin: tessera.Begin{Pages: 1, Tiles: 1},
		Pages: []tessera.Page{{P: 0, Title: "Home", Items: json.RawMessage(`[]`)}},
		Tiles: []tessera.Tile{{I: 0, Slot: slot(0), Entity: "vacuum.robot", Name: "Robot", State: "docked",
			O: json.RawMessage(`{}`), A: a, X: x}},
	}
}

// Rooms are picked in the order they are tapped, each showing its place, and a second tap lets one go;
// the floors show their own rooms; the clean key cleans the ones picked in that order and lets them all
// go. Spot, Locate and a suction speed each call their own action, and the speed asked for is shown.
func TestTheVacuumSheetCleansTheRoomsPicked(t *testing.T) {
	if !slices.Contains(dashboard.Modes(), config.DashboardTessera) {
		t.Skip("no Tessera on this device: the dashboard is Off in that mode")
	}
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardTessera); err != nil {
		t.Fatal(err)
	}
	tessera.Preview(vacuumRoomsLayout(), 4, 2)
	t.Cleanup(func() { tessera.Preview(nil, 0, 0) })
	got := tessCalls(t)

	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	if !d.openVacuum("vacuum.robot") {
		t.Fatal("no sheet")
	}
	draw := func() {
		s := scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardTessera, tessOn: true}
		s.tessera, _ = tessera.Current()
		d.tessSheetViews(&s)
		r.draw(s)
	}
	tap := func(kind, index int) {
		t.Helper()
		draw()
		r.zmu.Lock()
		zones := slices.Clone(r.vacuumZones)
		r.zmu.Unlock()
		for _, z := range zones {
			if z.kind == kind && z.index == index {
				d.tessTap((z.r.Min.X+z.r.Max.X)/2, (z.r.Min.Y+z.r.Max.Y)/2)
				return
			}
		}
		t.Fatalf("the sheet has no part %d/%d in %v", kind, index, zones)
	}
	rooms := func() (ids []int) {
		draw()
		r.zmu.Lock()
		defer r.zmu.Unlock()
		for _, z := range r.vacuumZones {
			if z.kind == vacuumPartRoom {
				ids = append(ids, z.index)
			}
		}
		return ids
	}
	if ids := rooms(); !slices.Equal(ids, []int{0, 1, 2}) {
		t.Fatalf("the first floor shows rooms %v", ids)
	}
	tap(vacuumPartRoom, 2) // Bath
	tap(vacuumPartRoom, 0) // Kitchen
	tap(vacuumPartRoom, 1) // Hall
	tap(vacuumPartRoom, 0) // Kitchen again: let go
	tap(vacuumPartFloor, 1)
	if ids := rooms(); !slices.Equal(ids, []int{3}) {
		t.Fatalf("the top floor shows rooms %v", ids)
	}
	tap(vacuumPartRoom, 3) // Attic
	if v := d.vacuumViewNow(); v == nil || !slices.Equal(v.picks, []string{"bath", "hall", "attic"}) {
		t.Fatalf("picked %+v", v)
	}
	if c := got(); len(c) != 0 {
		t.Fatalf("picking called %+v", c)
	}
	tap(vacuumPartClean, 0)
	c := got()
	if len(c) != 1 || c[0].Service != "vacuum.clean_area" || c[0].Data["entity_id"] != "vacuum.robot" ||
		c[0].Templates["cleaning_area_id"] != `{{ ["bath","hall","attic"] }}` {
		t.Fatalf("clean called %+v", c)
	}
	if v := d.vacuumViewNow(); v == nil || len(v.picks) != 0 || v.now.State != "cleaning" {
		t.Fatalf("after clean the sheet shows %+v", v)
	}

	tap(vacuumPartSpot, 0)
	tap(vacuumPartLocate, 0)
	tap(vacuumPartSpeed, 1)
	c = got()
	if len(c) != 4 || c[1].Service != "vacuum.clean_spot" || c[2].Service != "vacuum.locate" ||
		c[3].Service != "vacuum.set_fan_speed" || c[3].Data["fan_speed"] != "max" {
		t.Fatalf("spot, locate and max called %+v", c[1:])
	}
	if v := d.vacuumViewNow(); v == nil || v.now.Speed != "max" || v.now.speedWord(1) != "Max" {
		t.Fatalf("after max the sheet shows %+v", v)
	}
}

// vacuumParts draws the sheet for v on a panel of size and gives its parts and the sheet.
func vacuumPartsOn(size image.Point, v *vacuumView) ([]mediaZone, image.Rectangle, image.Rectangle) {
	img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
	r := newRenderer(img)
	r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardTessera, tessOn: true, dashVacuum: v})
	r.zmu.Lock()
	defer r.zmu.Unlock()
	return slices.Clone(r.vacuumZones), r.vacuumCard, img.Bounds()
}

// With rooms and long suction words, at every text size and on every Show, the sheet stays on the
// panel with Done and the clean key on it: speeds that do not fit the left column come a page at a
// time, at least two to a page, and every one of them is on a page. Four or five floors wrap to a second row.
func TestTheVacuumSheetFitsAtEveryTextSize(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { _ = config.Set().Screen().TextSize(100) })
	all := 31676 | vacuumCleanSpot
	german := []string{"quiet", "balanced", "turbo", "max", "max_plus"}
	words := []string{"Leise", "Ausgewogen", "Turbo", "Maximum", "Maximum plus"}
	power := []string{"maximum_power_1", "maximum_power_2", "maximum_power_3", "maximum_power_4", "maximum_power_5", "maximum_power_6"}
	for _, c := range []struct {
		name string
		now  vacuumNow
	}{
		{"German words", vacuumNow{Entity: "vacuum.a", State: "docked", Features: all, Speeds: german, SpeedWords: words,
			Speed: "max_plus", Rooms: vacuumRooms(10, true), Floors: []string{"Erdgeschoss", "Obergeschoss"}}},
		{"long names", vacuumNow{Entity: "vacuum.a", State: "docked", Features: all, Speeds: power,
			Rooms: vacuumRooms(7, false)}},
		{"five floors", vacuumNow{Entity: "vacuum.a", State: "docked", Features: all, Speeds: german, SpeedWords: words,
			Rooms: vacuumRooms(10, true), Floors: []string{"Keller", "Erdgeschoss", "Obergeschoss", "Dachgeschoss", ""}}},
		{"no rooms", vacuumNow{Entity: "vacuum.a", State: "docked", Features: all &^ vacuumCleanArea, Speeds: power}},
	} {
		for _, size := range textSteps {
			_ = config.Set().Screen().TextSize(size)
			for _, panel := range []image.Point{{showWide, showHigh}, {1280, 800}} {
				name := fmt.Sprintf("%s at %d%% on %v", c.name, size, panel)
				seen := map[string]bool{}
				for page := range len(c.now.Speeds) {
					zones, card, screen := vacuumPartsOn(panel, &vacuumView{now: c.now, picks: []string{"area_0"}, speedPage: page})
					if card.Empty() || !card.In(screen) {
						t.Fatalf("%s: the sheet %v is not on the panel %v", name, card, screen)
					}
					count := map[int]int{}
					floorRows := map[int]bool{}
					for i, z := range zones {
						count[z.kind]++
						if !z.r.In(card) {
							t.Errorf("%s: part %d at %v outside the sheet %v", name, z.kind, z.r, card)
						}
						for _, o := range zones[i+1:] {
							if z.r.Overlaps(o.r) {
								t.Errorf("%s: part %d at %v over part %d at %v", name, z.kind, z.r, o.kind, o.r)
							}
						}
						switch z.kind {
						case vacuumPartSpeed:
							if z.id != c.now.Speeds[z.index] {
								t.Errorf("%s: speed %d carries %q", name, z.index, z.id)
							}
							seen[z.id] = true
						case vacuumPartFloor:
							floorRows[z.r.Min.Y] = true
							if z.r.Dx() < card.Dx()/6 {
								t.Errorf("%s: floor chip %v is narrow", name, z.r)
							}
						}
					}
					if count[vacuumPartDone] != 1 || (len(c.now.Rooms) > 0 && count[vacuumPartClean] != 1) {
						t.Errorf("%s: parts %v, want Done and the clean key", name, count)
					}
					if len(c.now.Floors) > 3 && len(floorRows) != 2 {
						t.Errorf("%s: %d floors on %d rows", name, len(c.now.Floors), len(floorRows))
					}
					if count[vacuumPartSpeedMore] == 0 && count[vacuumPartSpeed] != len(c.now.Speeds) {
						t.Errorf("%s: %d of %d speeds and no key to the rest", name, count[vacuumPartSpeed], len(c.now.Speeds))
					}
					if page == 0 && count[vacuumPartSpeedMore] == 1 && count[vacuumPartSpeed] < 2 {
						t.Errorf("%s: %d speed to a page", name, count[vacuumPartSpeed])
					}
				}
				if len(seen) != len(c.now.Speeds) {
					t.Errorf("%s: pages show speeds %v of %v", name, seen, c.now.Speeds)
				}
			}
		}
	}
}

// An unavailable vacuum has no keys and opens no sheet; one that goes unavailable while its sheet is
// up keeps only Done.
func TestAnUnavailableVacuumHasNoKeys(t *testing.T) {
	v := vacuumNow{Entity: "vacuum.a", State: "unavailable", Features: -1}
	if _, _, _, ok := v.runService(); ok || v.canDock() {
		t.Errorf("unavailable: run %v, dock %v", ok, v.canDock())
	}
	zones, _, _ := vacuumPartsOn(image.Pt(showWide, showHigh), &vacuumView{now: v})
	for _, z := range zones {
		if z.kind != vacuumPartDone {
			t.Errorf("unavailable: part %d on the sheet", z.kind)
		}
	}
	old := vacuumState
	t.Cleanup(func() { vacuumState = old })
	vacuumState = func(string) (vacuumNow, bool) { return v, true }
	d := &Display{poke: make(chan struct{}, 1)}
	if d.openVacuum("vacuum.a") || d.dashVacuum != nil {
		t.Error("an unavailable vacuum opened its sheet")
	}
}

// A state Home Assistant names that the sheet has no word for is capitalized by its first letter, not
// its first byte.
func TestVacuumWordCapitalizesByRune(t *testing.T) {
	for in, want := range map[string]string{"éco": "Éco", "über_leise": "Über leise", "тихий": "Тихий", "max": "Max", "": ""} {
		if got := vacuumWord(in); got != want || !utf8.ValidString(got) {
			t.Errorf("vacuumWord(%q) = %q, want %q", in, got, want)
		}
	}
}

// A room on a floor past the floors there are is on the first floor, not on none.
func TestARoomPastTheFloorsIsOnTheFirst(t *testing.T) {
	v := vacuumOf("vacuum.a", "docked", map[string]any{
		"supported_features": float64(31676),
		"techo5_rooms":       []any{[]any{"a", "A", "", 0.0}, []any{"b", "B", "", 1.0}, []any{"c", "C", "", 5.0}},
		"techo5_floors":      []any{"Ground", "Top"},
	})
	if len(v.Rooms) != 3 || v.Rooms[1].Floor != 1 || v.Rooms[2].Floor != 0 {
		t.Fatalf("rooms %+v", v.Rooms)
	}
	rooms, _ := (&vacuumView{now: v}).onFloor()
	if !slices.Equal(rooms, []int{0, 2}) {
		t.Errorf("the first floor shows %v", rooms)
	}
}

// A vacuum whose tile goes while its sheet is up takes the sheet with it, and a tap then only puts it
// away.
func TestTheVacuumSheetGoesWithItsTile(t *testing.T) {
	old, oldCall := vacuumState, vacuumCall
	t.Cleanup(func() { vacuumState, vacuumCall = old, oldCall })
	there := true
	vacuumState = func(e string) (vacuumNow, bool) {
		return vacuumNow{Entity: e, State: "docked", Features: -1}, there
	}
	var calls []string
	vacuumCall = func(_, service string, _ map[string]any) { calls = append(calls, service) }
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	if !d.openVacuum("vacuum.a") || d.vacuumViewNow() == nil {
		t.Fatal("no sheet")
	}
	there = false
	if d.vacuumTap(showWide/2, showHigh/2) != true || d.dashVacuum != nil || len(calls) != 0 {
		t.Errorf("a tap on a gone vacuum's sheet: up %v, calls %v", d.dashVacuum != nil, calls)
	}
	there = true
	d.openVacuum("vacuum.a")
	there = false
	if d.vacuumViewNow() != nil || d.dashVacuum != nil {
		t.Error("the sheet of a vacuum whose tile went is still up")
	}
}

// A tap acts on what was drawn under the finger: a suction speed or a room that moved between the
// frame and the tap is not mistaken for the one now at its place.
func TestAVacuumTapActsOnWhatWasDrawn(t *testing.T) {
	old, oldCall := vacuumState, vacuumCall
	t.Cleanup(func() { vacuumState, vacuumCall = old, oldCall })
	all := 31676 | vacuumCleanSpot
	now := vacuumNow{Entity: "vacuum.a", State: "docked", Features: all, Speeds: []string{"quiet", "max"},
		Rooms: []vacuumRoom{{ID: "kitchen", Name: "Kitchen"}, {ID: "hall", Name: "Hall"}}}
	vacuumState = func(string) (vacuumNow, bool) { return now, true }
	var speeds []any
	vacuumCall = func(_, service string, data map[string]any) {
		if service == "vacuum.set_fan_speed" {
			speeds = append(speeds, data["fan_speed"])
		}
	}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	d.openVacuum("vacuum.a")
	r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardTessera, tessOn: true, dashVacuum: d.vacuumViewNow()})
	at := func(kind, index int) (int, int) {
		r.zmu.Lock()
		defer r.zmu.Unlock()
		for _, z := range r.vacuumZones {
			if z.kind == kind && z.index == index {
				return (z.r.Min.X + z.r.Max.X) / 2, (z.r.Min.Y + z.r.Max.Y) / 2
			}
		}
		t.Fatalf("no part %d/%d", kind, index)
		return 0, 0
	}
	sx, sy := at(vacuumPartSpeed, 0)
	rx, ry := at(vacuumPartRoom, 0)
	// Home Assistant's lists change before the finger lifts.
	now.Speeds = []string{"max", "quiet"}
	now.Rooms = []vacuumRoom{{ID: "hall", Name: "Hall"}, {ID: "kitchen", Name: "Kitchen"}}
	d.vacuumTap(sx, sy)
	d.vacuumTap(rx, ry)
	if !slices.Equal(speeds, []any{"quiet"}) {
		t.Errorf("the speed tapped set %v, want quiet", speeds)
	}
	if v := d.vacuumViewNow(); v == nil || !slices.Equal(v.picks, []string{"kitchen"}) {
		t.Errorf("the room tapped picked %+v", v)
	}
	// One that is gone by the tap does nothing.
	now.Speeds = []string{"max"}
	d.vacuumTap(sx, sy)
	if len(speeds) != 1 {
		t.Errorf("a gone speed set %v", speeds)
	}
}

// The run key does what it showed: Pause drawn while it cleaned, then the vacuum stopped before the
// tap, does not start it.
func TestTheVacuumRunKeyDoesWhatItShowed(t *testing.T) {
	old, oldCall := vacuumState, vacuumCall
	t.Cleanup(func() { vacuumState, vacuumCall = old, oldCall })
	now := vacuumNow{Entity: "vacuum.a", State: "cleaning", Features: 31676}
	vacuumState = func(string) (vacuumNow, bool) { return now, true }
	var calls []string
	vacuumCall = func(_, service string, _ map[string]any) { calls = append(calls, service) }
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	d.openVacuum("vacuum.a")
	r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardTessera, tessOn: true, dashVacuum: d.vacuumViewNow()})
	var x, y int
	r.zmu.Lock()
	for _, z := range r.vacuumZones {
		if z.kind == vacuumPartRun {
			x, y = (z.r.Min.X+z.r.Max.X)/2, (z.r.Min.Y+z.r.Max.Y)/2
		}
	}
	r.zmu.Unlock()
	if x == 0 {
		t.Fatal("no run key")
	}
	now.State = "idle"
	d.vacuumTap(x, y)
	if len(calls) != 0 {
		t.Fatalf("a tap on Pause after it stopped called %v", calls)
	}
	now.State = "cleaning"
	d.vacuumTap(x, y)
	if !slices.Equal(calls, []string{"vacuum.pause"}) {
		t.Errorf("a tap on Pause while it cleans called %v, want vacuum.pause", calls)
	}
}

// On a drawn dashboard, a vacuum tile with no custom tap action is hit-tested by zone() and opens
// the vacuum sheet on tap or long press; a vacuum tile with a custom tap action keeps its own tap
// and opens no sheet.
func TestTapAndLongPressOnADrawnVacuumTile(t *testing.T) {
	old := vacuumState
	t.Cleanup(func() { vacuumState = old })
	vacuumState = func(entity string) (vacuumNow, bool) {
		return vacuumNow{Entity: entity, Name: "Robot", State: "docked", Features: vacuumStart | vacuumReturnHome | vacuumPause}, true
	}
	page := dashboard.Drawn{Sections: []dashboard.Section{{Blocks: []dashboard.Block{
		{Heading: "Cleaning"},
		{Tiles: []dashboard.Tile{
			{Entity: "vacuum.robot", Name: "Robot", Icon: "robot-vacuum", Value: "Docked"},
			{Entity: "vacuum.custom", Name: "Custom", Icon: "robot-vacuum", Value: "Docked",
				Tap: &dashboard.Action{Entity: "script.clean_kitchen", Service: "script.turn_on"}},
		}},
	}}}}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: page})
	d := &Display{r: r, on: true, poke: make(chan struct{}, 1)}

	tiles, _ := r.dash()
	var seenRobot, seenCustom bool
	for _, tl := range tiles {
		pt := image.Pt((tl.r.Min.X+tl.r.Max.X)/2, (tl.r.Min.Y+tl.r.Max.Y)/2)
		d.dashVacuum = nil
		d.drawnTap(pt.X, pt.Y)
		switch tl.entity {
		case "vacuum.robot":
			seenRobot = true
			if d.dashVacuum == nil || d.dashVacuum.entity != "vacuum.robot" {
				t.Fatalf("tap on default vacuum tile did not open vacuum sheet: %+v", d.dashVacuum)
			}
			d.dashVacuum = nil
			d.longPress(&tl)
			if d.dashVacuum == nil || d.dashVacuum.entity != "vacuum.robot" {
				t.Fatalf("long press on default vacuum tile did not open vacuum sheet: %+v", d.dashVacuum)
			}
		case "vacuum.custom":
			seenCustom = true
			if d.dashVacuum != nil {
				t.Errorf("tap on custom-action vacuum tile opened vacuum sheet: %+v", d.dashVacuum)
			}
			d.longPress(&tl)
			if d.dashVacuum != nil {
				t.Errorf("long press on custom-action vacuum tile opened vacuum sheet: %+v", d.dashVacuum)
			}
		}
	}
	if !seenRobot || !seenCustom {
		t.Fatalf("expected both vacuum tiles in drawn hit zones (robot=%v, custom=%v)", seenRobot, seenCustom)
	}
}
