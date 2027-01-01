//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/mdi"
)

// thermostats is a view of three thermostats: one holding to a temperature, one keeping a range, one
// off; and one whose card sets a tap of its own (none).
func thermostats() dashboard.Drawn {
	tile := func(entity, name, value string, on bool, adj *dashboard.Adjust, tap *dashboard.Action) dashboard.Tile {
		return dashboard.Tile{Entity: entity, Name: name, Icon: "thermostat", Value: value, On: on, Adjust: adj, Tap: tap}
	}
	return dashboard.Drawn{Sections: []dashboard.Section{{Blocks: []dashboard.Block{
		{Heading: "Climate"},
		{Tiles: []dashboard.Tile{
			tile("climate.hall", "Hall", "68° · Heat to 70°", true,
				&dashboard.Adjust{Entity: "climate.hall", Kind: "temperature", Value: 70, Min: 45, Max: 95, Step: 1}, nil),
			tile("climate.den", "Den", "Heat cool", true, nil, nil),
			tile("climate.attic", "Attic", "Off", false, nil, nil),
			tile("climate.garage", "Garage", "Off", false, nil, &dashboard.Action{}),
		}},
	}}}}
}

var climateStates = map[string]dashboard.ClimateNow{
	"climate.hall": {Entity: "climate.hall", Name: "Hall", State: "heat", Current: 68, HasCurrent: true, Target: 70, HasTarget: true,
		Min: 45, Max: 95, Step: 1, Modes: []string{"off", "heat", "cool", "heat_cool", "auto"}},
	"climate.den": {Entity: "climate.den", Name: "Den", State: "heat_cool", Current: 21.5, HasCurrent: true, Low: 20, High: 24, HasRange: true,
		Min: 7, Max: 35, Step: 0.5, Modes: []string{"off", "heat", "cool", "heat_cool"}},
	"climate.attic":  {Entity: "climate.attic", Name: "Attic", State: "off", Min: 45, Max: 95, Step: 1, Modes: []string{"off", "heat"}},
	"climate.garage": {Entity: "climate.garage", Name: "Garage", State: "off", Min: 45, Max: 95, Step: 1, Modes: []string{"off", "heat"}},
	// A Wiser room on a 1-hour boost: its presets are its boosts, its cancel and its schedule's next step,
	// and what it says it is on ("Boost 42m") is none of them.
	"climate.study": {Entity: "climate.study", Name: "Study", State: "heat", Current: 20.6, HasCurrent: true, Target: 22.5, HasTarget: true,
		Min: 5, Max: 30, Step: 0.5, Modes: []string{"auto", "heat", "off"},
		Presets:     []string{"advance_schedule", "cancel_overrides", "boost_30m", "boost_1h", "boost_2h", "boost_3h"},
		Preset:      "Boost 42m",
		PresetWords: map[string]string{"cancel_overrides": "Cancel Overrides", "boost_1h": "Boost 1h"}},
	// A thermostat with a range, six modes and eight presets, which must all still fit on a Show 5.
	"climate.loft": {Entity: "climate.loft", Name: "Loft", State: "heat_cool", Current: 21, HasCurrent: true, Low: 19, High: 24, HasRange: true,
		Min: 7, Max: 35, Step: 0.5, Modes: []string{"off", "heat", "cool", "heat_cool", "auto", "dry"},
		Presets: []string{"none", "eco", "away", "boost", "comfort", "home", "sleep", "activity"}, Preset: "eco"},
	// More presets than a Show 5 holds under a range and all seven modes: they go a page at a time.
	"climate.annex": {Entity: "climate.annex", Name: "Annex", State: "heat_cool", Current: 21, HasCurrent: true, Low: 19, High: 24, HasRange: true,
		Min: 7, Max: 35, Step: 0.5, Modes: []string{"off", "heat", "cool", "heat_cool", "auto", "dry", "fan_only"},
		Presets: []string{"none", "eco", "away", "boost", "comfort", "home", "sleep", "activity", "holiday", "frost", "night", "party"},
		Preset:  "party"},
	// On its "none" preset, which is one of its chips like any other.
	"climate.porch": {Entity: "climate.porch", Name: "Porch", State: "heat", Current: 16, HasCurrent: true, Target: 18, HasTarget: true,
		Min: 5, Max: 30, Step: 0.5, Modes: []string{"off", "heat"}, Presets: []string{"none", "eco"}, Preset: "none"},
}

// fakeClimate stands in for Home Assistant: what the sheet reads, and what it asks for.
func fakeClimate(t *testing.T) (set *[][3]any, modes *[][2]string) {
	set, modes, _ = fakeClimatePresets(t)
	return set, modes
}

// climateWake is a redraw the sheet asked for, after how long (climateAfter); climateWakes holds them
// while fakeClimatePresets stands in, so no test leaves a timer running.
type climateWake struct {
	after time.Duration
	then  func()
}

var climateWakes []climateWake

// fakeClimatePresets is fakeClimate with the presets it asks for too.
func fakeClimatePresets(t *testing.T) (set *[][3]any, modes, presets *[][2]string) {
	set, modes, presets = &[][3]any{}, &[][2]string{}, &[][2]string{}
	prevNow, prevSet, prevMode, prevPreset, prevAfter := climateNow, climateSet, climateMode, climatePreset, climateAfter
	climateWakes = nil
	climateAfter = func(after time.Duration, then func()) *time.Timer {
		climateWakes = append(climateWakes, climateWake{after, then})
		return nil
	}
	climateNow = func(entity string) (dashboard.ClimateNow, bool) {
		c, ok := climateStates[entity]
		return c, ok
	}
	climateSet = func(entity string, low, high float64) { *set = append(*set, [3]any{entity, low, high}) }
	climateMode = func(entity, mode string) { *modes = append(*modes, [2]string{entity, mode}) }
	climatePreset = func(entity, preset string) { *presets = append(*presets, [2]string{entity, preset}) }
	t.Cleanup(func() {
		climateNow, climateSet, climateMode, climatePreset, climateAfter = prevNow, prevSet, prevMode, prevPreset, prevAfter
		climateWakes = nil
	})
	return set, modes, presets
}

// The sheet has a step down and up for the one temperature, two of each for a range, none for a
// thermostat that is off, a mode for each it has and a preset for each of those (a page of them and
// More when there are more than fit), every part on the sheet and the sheet on the panel. With
// SHOW_PREVIEW set, each is written there.
func TestTheThermostatSheetOffersWhatTheThermostatCanDo(t *testing.T) {
	for _, icon := range []string{"minus", "plus", "thermostat"} {
		if _, ok := mdi.Rune(icon); !ok {
			t.Errorf("no icon %q", icon)
		}
	}
	dir := os.Getenv("SHOW_PREVIEW")
	at := time.Date(2026, 10, 17, 7, 30, 0, 0, time.Local)
	for _, c := range []struct {
		entity     string
		steps      int
		modes      int
		presets    int
		more       int
		wide, high int
	}{
		{"climate.hall", 2, 5, 0, 0, showWide, showHigh},
		{"climate.den", 4, 4, 0, 0, showWide, showHigh},
		{"climate.attic", 0, 2, 0, 0, showWide, showHigh},
		{"climate.den", 4, 4, 0, 0, 1280, 800},
		{"climate.den", 4, 4, 0, 0, skylightWide, skylightHigh},
		{"climate.study", 2, 3, 6, 0, showWide, showHigh},
		{"climate.loft", 4, 6, 8, 0, showWide, showHigh},
		{"climate.study", 2, 3, 6, 0, 1280, 800},
		{"climate.annex", 4, 7, 7, 1, showWide, showHigh},
	} {
		img := image.NewRGBA(image.Rect(0, 0, c.wide, c.high))
		r := newRenderer(img)
		r.draw(scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: thermostats(),
			dashClimate: &climateView{now: climateStates[c.entity]}})
		r.zmu.Lock()
		zones, card := r.climateZones, r.climateCard
		r.zmu.Unlock()
		count := map[int]int{}
		for _, z := range zones {
			count[z.kind]++
			if !z.r.In(card) {
				t.Errorf("%s: part %d at %v outside the sheet %v", c.entity, z.kind, z.r, card)
			}
		}
		if !card.In(img.Bounds()) {
			t.Errorf("%s: the sheet %v is bigger than the panel", c.entity, card)
		}
		steps := count[climatePartDown] + count[climatePartUp] + count[climatePartHighDown] + count[climatePartHighUp]
		if steps != c.steps || count[climatePartMode] != c.modes || count[climatePartPreset] != c.presets ||
			count[climatePartMorePresets] != c.more || count[climatePartDone] != 1 {
			t.Errorf("%s at %d wide: parts %v, want %d steps, %d modes, %d presets, %d more, done",
				c.entity, c.wide, count, c.steps, c.modes, c.presets, c.more)
		}
		for i, a := range zones {
			for _, b := range zones[i+1:] {
				if a.r.Overlaps(b.r) {
					t.Errorf("%s at %d wide: parts %d and %d overlap", c.entity, c.wide, a.kind, b.kind)
				}
			}
		}
		if dir != "" {
			f, err := os.Create(filepath.Join(dir, "climate-sheet-"+c.entity[len("climate."):]+"-"+strconv.Itoa(c.wide)+".png"))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, img)
			f.Close()
		}
	}
}

// A tap on a thermostat whose card sets no tap opens its sheet, off or keeping a range as much as
// holding to one temperature; one whose card says none does nothing. On the sheet a step up sets the
// next temperature, a step down a range's low, and a mode sets the mode; Done puts it away.
func TestATapOnAThermostatOpensItsSheet(t *testing.T) {
	set, modes := fakeClimate(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: thermostats()})
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	tiles, _ := r.dash()
	at := map[string]image.Point{}
	for _, tl := range tiles {
		at[tl.entity] = image.Pt((tl.r.Min.X+tl.r.Max.X)/2, (tl.r.Min.Y+tl.r.Max.Y)/2)
	}
	for _, e := range []string{"climate.hall", "climate.den", "climate.attic", "climate.garage"} {
		if _, ok := at[e]; !ok {
			t.Fatalf("%s can't be pressed", e)
		}
	}

	d.drawnTap(at["climate.garage"].X, at["climate.garage"].Y)
	if d.colorOpen() {
		t.Error("a card whose tap is none opened the sheet")
	}

	tapPart := func(entity string, kind, index int) {
		t.Helper()
		r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: thermostats(),
			dashClimate: d.climateViewNow()})
		r.zmu.Lock()
		zones := r.climateZones
		r.zmu.Unlock()
		for _, z := range zones {
			if z.kind == kind && z.index == index {
				d.drawnTap((z.r.Min.X+z.r.Max.X)/2, (z.r.Min.Y+z.r.Max.Y)/2)
				return
			}
		}
		t.Fatalf("%s: no part %d/%d", entity, kind, index)
	}

	for _, e := range []string{"climate.hall", "climate.den", "climate.attic"} {
		d.drawnTap(at[e].X, at[e].Y)
		d.mu.Lock()
		c := d.dashClimate
		d.mu.Unlock()
		if c == nil || c.entity != e {
			t.Fatalf("a tap on %s opened %+v", e, c)
		}
		switch e {
		case "climate.hall":
			tapPart(e, climatePartUp, 0)
			tapPart(e, climatePartUp, 0) // from what it showed after the first
		case "climate.den":
			tapPart(e, climatePartDown, 0)
		case "climate.attic":
			tapPart(e, climatePartMode, 1)
		}
		tapPart(e, climatePartDone, 0)
		if d.colorOpen() {
			t.Errorf("%s: Done left the sheet up", e)
		}
	}
	want := [][3]any{{"climate.hall", 71.0, 0.0}, {"climate.hall", 72.0, 0.0}, {"climate.den", 19.5, 24.0}}
	if len(*set) != len(want) {
		t.Fatalf("set %v, want %v", *set, want)
	}
	for i := range want {
		if (*set)[i] != want[i] {
			t.Errorf("set %v, want %v", *set, want)
		}
	}
	if len(*modes) != 1 || (*modes)[0] != [2]string{"climate.attic", "heat"} {
		t.Errorf("modes %v", *modes)
	}

	// A long press on one does the same.
	d.longPress(&dashTile{entity: "climate.attic"})
	if !d.colorOpen() {
		t.Error("a long press on a thermostat did not open its sheet")
	}
}

// On a Wiser room's sheet a preset is a tap: a boost for an hour is asked of Home Assistant by its
// own name, and the sheet stays up to show what Home Assistant says it did. The line under the name
// says the boost it is on, in the words it said it.
func TestAThermostatsPresetIsATapOnItsSheet(t *testing.T) {
	_, modes, presets := fakeClimatePresets(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	if !d.openClimate("climate.study", "") {
		t.Fatal("the study's sheet did not open")
	}
	r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: thermostats(),
		dashClimate: d.climateViewNow()})
	r.zmu.Lock()
	zones := r.climateZones
	r.zmu.Unlock()
	tapped := false
	for _, z := range zones {
		if z.kind == climatePartPreset && z.index == 3 {
			d.drawnTap((z.r.Min.X+z.r.Max.X)/2, (z.r.Min.Y+z.r.Max.Y)/2)
			tapped = true
		}
	}
	if !tapped {
		t.Fatal("no fourth preset on the sheet")
	}
	if len(*presets) != 1 || (*presets)[0] != [2]string{"climate.study", "boost_1h"} {
		t.Errorf("presets asked %v, want the study's boost_1h", *presets)
	}
	if len(*modes) != 0 {
		t.Errorf("a preset set a mode too: %v", *modes)
	}
	if !d.colorOpen() {
		t.Error("the sheet went away on a preset")
	}

	c := climateStates["climate.study"]
	if w := c.PresetWord("advance_schedule"); w != "Advance schedule" {
		t.Errorf("a preset with no words of Home Assistant's reads %q", w)
	}
	if w := c.PresetWord(c.PresetOn()); w != "Boost 42m" {
		t.Errorf("the boost it is on reads %q", w)
	}
}

// drawnClimate draws d's thermostat sheet on its own panel and gives back the panel, the sheet's
// parts and where the sheet is.
func drawnClimate(t *testing.T, d *Display) (*image.RGBA, []mediaZone, image.Rectangle) {
	t.Helper()
	img := d.r.dst
	d.r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: thermostats(),
		dashClimate: d.climateViewNow()})
	d.r.zmu.Lock()
	defer d.r.zmu.Unlock()
	return img, slices.Clone(d.r.climateZones), d.r.climateCard
}

// tapPart taps the middle of the sheet's part of kind and index, failing when the sheet has none.
func tapPart(t *testing.T, d *Display, zones []mediaZone, kind, index int) {
	t.Helper()
	for _, z := range zones {
		if z.kind == kind && z.index == index {
			d.drawnTap((z.r.Min.X+z.r.Max.X)/2, (z.r.Min.Y+z.r.Max.Y)/2)
			return
		}
	}
	t.Fatalf("no part %d/%d on the sheet", kind, index)
}

// More presets than a Show 5 holds go a page at a time, the sheet on the screen with each: More turns
// to the next page, and from the last back to the first, and a preset on a later page is the one
// asked for.
func TestManyPresetsGoAPageAtATime(t *testing.T) {
	_, _, presets := fakeClimatePresets(t)
	d := &Display{r: newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh))), poke: make(chan struct{}, 1)}
	if !d.openClimate("climate.annex", "") {
		t.Fatal("the annex's sheet did not open")
	}
	page := func() (shown []int, more bool, zones []mediaZone) {
		img, zones, card := drawnClimate(t, d)
		if !card.In(img.Bounds()) {
			t.Errorf("the sheet %v runs off the screen %v", card, img.Bounds())
		}
		for _, z := range zones {
			switch z.kind {
			case climatePartPreset:
				shown = append(shown, z.index)
			case climatePartMorePresets:
				more = true
			}
		}
		return shown, more, zones
	}
	shown, more, zones := page()
	if !slices.Equal(shown, []int{0, 1, 2, 3, 4, 5, 6}) || !more {
		t.Fatalf("first page %v, more %v", shown, more)
	}
	tapPart(t, d, zones, climatePartMorePresets, 0)
	shown, more, zones = page()
	if !slices.Equal(shown, []int{7, 8, 9, 10, 11}) || !more {
		t.Fatalf("second page %v, more %v", shown, more)
	}
	tapPart(t, d, zones, climatePartPreset, 9)
	if len(*presets) != 1 || (*presets)[0] != [2]string{"climate.annex", "frost"} {
		t.Errorf("presets asked %v, want the annex's frost", *presets)
	}
	_, _, zones = page()
	tapPart(t, d, zones, climatePartMorePresets, 0)
	if shown, _, _ = page(); !slices.Equal(shown, []int{0, 1, 2, 3, 4, 5, 6}) {
		t.Errorf("after the last page %v, want the first", shown)
	}
}

// A step or a mode tapped on the sheet is shown ahead of Home Assistant; a preset tapped after them
// clears both, so the sheet shows what Home Assistant says the preset did rather than the older tap.
func TestAPresetTapLetsHomeAssistantsValuesShow(t *testing.T) {
	fakeClimatePresets(t)
	d := &Display{r: newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh))), poke: make(chan struct{}, 1)}
	if !d.openClimate("climate.study", "") {
		t.Fatal("the study's sheet did not open")
	}
	_, zones, _ := drawnClimate(t, d)
	tapPart(t, d, zones, climatePartUp, 0)
	_, zones, _ = drawnClimate(t, d)
	tapPart(t, d, zones, climatePartMode, 0) // auto
	if v := d.climateViewNow(); v.now.State != "auto" || v.now.Target == climateStates["climate.study"].Target {
		t.Fatalf("the step and the mode are not shown ahead of Home Assistant: %+v", v.now)
	}
	_, zones, _ = drawnClimate(t, d)
	tapPart(t, d, zones, climatePartPreset, 3) // boost_1h
	want := climateStates["climate.study"]
	if v := d.climateViewNow(); v.now.State != want.State || v.now.Target != want.Target {
		t.Errorf("after a preset the sheet shows %s to %v, want Home Assistant's %s to %v",
			v.now.State, v.now.Target, want.State, want.Target)
	}
}

// The preset a thermostat is on is lit like its mode, "none" too; the line under its name says a
// preset only when it is none of its chips, as a Wiser boost's minutes left are.
func TestThePresetItIsOnIsLitAndSaidOnce(t *testing.T) {
	fakeClimatePresets(t)
	d := &Display{r: newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh))), poke: make(chan struct{}, 1)}
	if !d.openClimate("climate.porch", "") {
		t.Fatal("the porch's sheet did not open")
	}
	img, zones, _ := drawnClimate(t, d)
	fill := func(kind, index int) color.RGBA {
		for _, z := range zones {
			if z.kind == kind && z.index == index {
				return img.RGBAAt(z.r.Min.X+z.r.Dx()/8, z.r.Min.Y+z.r.Dy()/2)
			}
		}
		t.Fatalf("no part %d/%d", kind, index)
		return color.RGBA{}
	}
	lit, none, eco := fill(climatePartMode, 1), fill(climatePartPreset, 0), fill(climatePartPreset, 1) // heat, none, eco
	if none != lit || eco == lit {
		t.Errorf("none %v and eco %v, want none lit like the mode it is on %v and eco not", none, eco, lit)
	}

	for _, c := range []struct {
		entity, says string
		saysIt       bool
	}{
		{"climate.study", "Boost 42m", true}, // none of its chips
		{"climate.loft", "Eco", false},       // a chip, lit
		{"climate.porch", "None", false},
	} {
		if got := climateLine(climateStates[c.entity]); strings.Contains(got, c.says) != c.saysIt {
			t.Errorf("%s: the line reads %q", c.entity, got)
		}
	}
}

// A sheet opened from a tile is headed with the tile's name, the card's own where it sets one: a Wiser
// room Home Assistant calls "Wiser Room Heating", as it calls every room, reads as the card names it,
// by a tap or a long press. Opened with no name, it keeps Home Assistant's.
func TestAThermostatsSheetIsHeadedWithItsTilesName(t *testing.T) {
	fakeClimatePresets(t)
	prev := climateNow
	climateNow = func(entity string) (dashboard.ClimateNow, bool) {
		c, ok := prev(entity)
		if entity == "climate.study" {
			c.Name = "Wiser Room Heating"
		}
		return c, ok
	}
	room := dashboard.Drawn{Sections: []dashboard.Section{{Blocks: []dashboard.Block{{Tiles: []dashboard.Tile{
		{Entity: "climate.study", Name: "Study", Icon: "thermostat", Value: "21° · Boost 42m to 22°", On: true},
	}}}}}}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: room})
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	tiles, _ := r.dash()
	if len(tiles) != 1 || tiles[0].name != "Study" {
		t.Fatalf("tiles %+v, want the study's, named", tiles)
	}
	mid := image.Pt((tiles[0].r.Min.X+tiles[0].r.Max.X)/2, (tiles[0].r.Min.Y+tiles[0].r.Max.Y)/2)

	d.drawnTap(mid.X, mid.Y)
	if v := d.climateViewNow(); v == nil || v.now.Name != "Study" {
		t.Fatalf("a tap opened %+v, want the sheet headed Study", v)
	}
	closeIt := func() { d.mu.Lock(); d.dashClimate = nil; d.mu.Unlock() }
	closeIt()
	d.longPress(&tiles[0])
	if v := d.climateViewNow(); v == nil || v.now.Name != "Study" {
		t.Fatalf("a long press opened %+v, want the sheet headed Study", v)
	}
	closeIt()
	d.openClimate("climate.study", "")
	if v := d.climateViewNow(); v == nil || v.now.Name != "Wiser Room Heating" {
		t.Errorf("opened with no name: %+v, want Home Assistant's", v)
	}
}

// A tap on a preset chip whose place Home Assistant gave to another preset since the sheet was drawn
// asks for nothing: the finger was on the one drawn there, not on whatever sits at that place now.
func TestAPresetThatMovedSinceItWasDrawnIsNotAsked(t *testing.T) {
	_, _, presets := fakeClimatePresets(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	if !d.openClimate("climate.study", "") {
		t.Fatal("the study's sheet did not open")
	}
	_, zones, _ := drawnClimate(t, d)

	was := climateStates["climate.study"]
	moved := was
	moved.Presets = slices.Clone(was.Presets)
	moved.Presets[2], moved.Presets[3] = moved.Presets[3], moved.Presets[2]
	climateStates["climate.study"] = moved
	t.Cleanup(func() { climateStates["climate.study"] = was })

	tapPart(t, d, zones, climatePartPreset, 3)
	if len(*presets) != 0 {
		t.Errorf("a tap on a moved preset asked %v, want nothing", *presets)
	}
}

// A preset tapped on a sheet is lit at once, and stays lit while what it set runs though Home Assistant
// names it otherwise (a Wiser room's "Boost 59m" for the Boost 1h tapped), the sheet put away and
// opened again too; it goes out when Home Assistant says the room is on no preset, and once the
// preset has run as long as its name says. A preset Home Assistant says it is on, one of the chips, is
// the one lit.
func TestATappedPresetStaysLitWhileItRuns(t *testing.T) {
	fakeClimatePresets(t)
	at := time.Date(2026, 12, 15, 21, 0, 0, 0, time.Local)
	prevClock, prevNow := climateClock, climateNow
	climateClock = func() time.Time { return at }
	says := "none"
	climateNow = func(entity string) (dashboard.ClimateNow, bool) {
		c, ok := prevNow(entity)
		if entity == "climate.study" {
			c.Preset = says
		}
		return c, ok
	}
	t.Cleanup(func() { climateClock, climateNow = prevClock, prevNow })

	d := &Display{r: newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh))), poke: make(chan struct{}, 1)}
	if !d.openClimate("climate.study", "Study") {
		t.Fatal("the study's sheet did not open")
	}
	lit := func() string { return d.climateViewNow().lit }
	if got := lit(); got != "" {
		t.Fatalf("on no preset, %q is lit", got)
	}
	img, zones, _ := drawnClimate(t, d)
	tapPart(t, d, zones, climatePartPreset, 3) // Boost 1h
	if got := lit(); got != "boost_1h" {
		t.Fatalf("just tapped, %q is lit, want boost_1h", got)
	}

	// Home Assistant says the boost, in words none of the chips has; the chip tapped is drawn lit, as
	// the mode the room is in is.
	at, says = at.Add(5*time.Minute), "Boost 55m"
	if got := lit(); got != "boost_1h" {
		t.Fatalf("five minutes into the boost, %q is lit, want boost_1h", got)
	}
	img, zones, _ = drawnClimate(t, d)
	fill := func(kind, index int) color.RGBA {
		for _, z := range zones {
			if z.kind == kind && z.index == index {
				return img.RGBAAt(z.r.Min.X+z.r.Dx()/8, z.r.Min.Y+z.r.Dy()/2)
			}
		}
		t.Fatalf("no part %d/%d", kind, index)
		return color.RGBA{}
	}
	if boost, other, mode := fill(climatePartPreset, 3), fill(climatePartPreset, 2), fill(climatePartMode, 1); boost != mode || other == mode {
		t.Errorf("Boost 1h %v and Boost 30m %v, want Boost 1h lit as the mode it is in %v and the other not", boost, other, mode)
	}

	// Put away and opened again, it is still lit.
	d.mu.Lock()
	d.dashClimate = nil
	d.mu.Unlock()
	d.openClimate("climate.study", "Study")
	if got := lit(); got != "boost_1h" {
		t.Errorf("opened again, %q is lit, want boost_1h", got)
	}

	// Past its hour, a boost Home Assistant still says (one set elsewhere since) does not light it.
	at = at.Add(time.Hour)
	if got := lit(); got != "" {
		t.Errorf("an hour and five minutes on, %q is lit", got)
	}

	// Tapped again, then canceled elsewhere: on no preset, nothing is lit.
	_, zones, _ = drawnClimate(t, d)
	tapPart(t, d, zones, climatePartPreset, 3)
	at, says = at.Add(time.Minute), "none"
	if got := lit(); got != "" {
		t.Errorf("canceled, %q is lit", got)
	}

	// A preset Home Assistant says, one of the chips, is the one lit, once the tap is not just made.
	d.openClimate("climate.loft", "")
	_, zones, _ = drawnClimate(t, d)
	tapPart(t, d, zones, climatePartPreset, 2) // away
	if got := lit(); got != "away" {
		t.Errorf("just tapped on the loft, %q is lit, want away", got)
	}
	at = at.Add(time.Minute)
	if got := lit(); got != "eco" {
		t.Errorf("a minute on, with Home Assistant still saying eco, %q is lit, want eco", got)
	}
}

func TestAPresetSaysHowLongItLasts(t *testing.T) {
	for preset, want := range map[string]time.Duration{
		"boost_30m": 30 * time.Minute, "boost_1h": time.Hour, "boost_3h": 3 * time.Hour,
		"boost_90min": 90 * time.Minute, "boost_45mins": 45 * time.Minute, "boost_30_minutes": 30 * time.Minute,
		"Boost 2 hours": 2 * time.Hour, "boost_1hr": time.Hour, "boost_2hrs": 2 * time.Hour, "boost_1h30m": 90 * time.Minute,
		"eco": 0, "boost": 0, "away": 0, "comfort_2": 0,
	} {
		got, ok := presetLasts(preset)
		if got != want || ok != (want != 0) {
			t.Errorf("presetLasts(%q) = %v, %v; want %v", preset, got, ok, want)
		}
	}
}

// followTap walks a tap through what Home Assistant says after it, a step at a time, and says which
// chip is lit at each.
func followTap(tap climateTap, steps []climateStep) []string {
	var lit []string
	for _, s := range steps {
		c := dashboard.ClimateNow{State: "heat", Presets: []string{"none", "eco", "away", "boost_30m", "boost_1h", "boost_2h"}, Preset: s.says}
		if s.state != "" {
			c.State = s.state
		}
		var l string
		l, tap = tap.follow(c, tap.at.Add(s.at))
		lit = append(lit, l)
	}
	return lit
}

// climateStep is what Home Assistant says a thermostat is on, so long after a tap.
type climateStep struct {
	at    time.Duration
	says  string
	state string // "" for heat
}

// A preset whose name says no length goes out once Home Assistant says anything else after it, and
// stays out: it does not come back lit when the same words come back.
func TestAPresetWithNoLengthGoesOutWhenItChanges(t *testing.T) {
	tap := climateTap{preset: "away", at: time.Date(2026, 12, 17, 9, 0, 0, 0, time.Local), before: ""}
	got := followTap(tap, []climateStep{
		{5 * time.Second, "Away until 18:00", ""},
		{time.Hour, "Away until 18:00", ""},
		{2 * time.Hour, "Holiday", ""},
		{3 * time.Hour, "Away until 18:00", ""},
	})
	if want := []string{"away", "away", "", ""}; !slices.Equal(got, want) {
		t.Errorf("lit %q, want %q", got, want)
	}
	// Turned off, it goes out too.
	got = followTap(tap, []climateStep{{5 * time.Second, "Away until 18:00", ""}, {time.Minute, "Away until 18:00", "off"}, {2 * time.Minute, "Away until 18:00", ""}})
	if want := []string{"away", "", ""}; !slices.Equal(got, want) {
		t.Errorf("turned off and on, lit %q, want %q", got, want)
	}
}

// A tap Home Assistant doesn't take goes out once the 10 seconds are up: the room still says the boost
// set at the wall, counting down, as before the tap. One it does take, over a boost already running,
// says more time than before, and stays lit.
func TestARefusedPresetTapGoesOut(t *testing.T) {
	tap := climateTap{preset: "boost_1h", at: time.Date(2026, 12, 17, 9, 0, 0, 0, time.Local), before: "Boost 42m"}
	got := followTap(tap, []climateStep{
		{3 * time.Second, "Boost 42m", ""},
		{8 * time.Second, "Boost 41m", ""},
		{11 * time.Second, "Boost 41m", ""},
		{20 * time.Minute, "Boost 21m", ""},
	})
	if want := []string{"boost_1h", "boost_1h", "", ""}; !slices.Equal(got, want) {
		t.Errorf("refused, lit %q, want %q", got, want)
	}
	got = followTap(tap, []climateStep{
		{3 * time.Second, "Boost 59m", ""},
		{11 * time.Second, "Boost 59m", ""},
		{2 * time.Minute, "Boost 58m", ""},
	})
	if want := []string{"boost_1h", "boost_1h", "boost_1h"}; !slices.Equal(got, want) {
		t.Errorf("taken over a boost running, lit %q, want %q", got, want)
	}
	// A shorter boost over a longer one is taken too, though it reads as less time left.
	got = followTap(climateTap{preset: "boost_30m", at: tap.at, before: "Boost 45m"}, []climateStep{
		{3 * time.Second, "Boost 29m", ""},
		{11 * time.Second, "Boost 29m", ""},
		{2 * time.Minute, "Boost 28m", ""},
	})
	if want := []string{"boost_30m", "boost_30m", "boost_30m"}; !slices.Equal(got, want) {
		t.Errorf("a shorter boost, lit %q, want %q", got, want)
	}
	// Nothing said at all, as when Home Assistant is away: out once the 10 seconds are up.
	got = followTap(climateTap{preset: "away", at: tap.at}, []climateStep{{5 * time.Second, "", ""}, {11 * time.Second, "", ""}})
	if want := []string{"away", ""}; !slices.Equal(got, want) {
		t.Errorf("unanswered, lit %q, want %q", got, want)
	}
}

// A boost counting down stays lit through its hours and minutes ("Boost 1h 59m", "Boost 58m"), and goes
// out when the same boost is said with more time left (set again, elsewhere) or ends.
func TestABoostCountingDownStaysLitUntilItEnds(t *testing.T) {
	tap := climateTap{preset: "boost_2h", at: time.Date(2026, 12, 17, 9, 0, 0, 0, time.Local), before: "none"}
	got := followTap(tap, []climateStep{
		{4 * time.Second, "Boost 1h 59m", ""},
		{time.Hour + time.Minute, "Boost 58m", ""},
		{time.Hour + 2*time.Minute, "Boost 2h", ""},
		{time.Hour + 3*time.Minute, "Boost 1h 59m", ""},
	})
	if want := []string{"boost_2h", "boost_2h", "", ""}; !slices.Equal(got, want) {
		t.Errorf("set again elsewhere, lit %q, want %q", got, want)
	}
	// Run out, the room says none, one of its chips, which is the one lit.
	got = followTap(tap, []climateStep{{4 * time.Second, "Boost 1h 59m", ""}, {2 * time.Hour, "none", ""}})
	if want := []string{"boost_2h", "none"}; !slices.Equal(got, want) {
		t.Errorf("run out, lit %q, want %q", got, want)
	}
}

// A tapped chip can go out with nothing from Home Assistant to draw the sheet again (a tap it never
// answers), so a tap asks for the sheet to be drawn again once the 10 seconds are up, and once what a
// preset's name says it lasts is over.
func TestTheSheetIsDrawnAgainWhenATappedChipMayGoOut(t *testing.T) {
	fakeClimatePresets(t)
	d := &Display{r: newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh))), poke: make(chan struct{}, 1)}
	if !d.openClimate("climate.study", "Study") {
		t.Fatal("the study's sheet did not open")
	}
	_, zones, _ := drawnClimate(t, d)
	tapPart(t, d, zones, climatePartPreset, 3) // Boost 1h
	var afters []time.Duration
	for _, w := range climateWakes {
		afters = append(afters, w.after)
	}
	want := []time.Duration{climateTapFresh + 50*time.Millisecond, time.Hour + time.Minute + 50*time.Millisecond}
	if !slices.Equal(afters, want) {
		t.Fatalf("drawn again after %v, want %v", afters, want)
	}
	select {
	case <-d.poke:
	default:
	}
	climateWakes[0].then()
	select {
	case <-d.poke:
	default:
		t.Error("the redraw asked for does not wake the screen")
	}
}
