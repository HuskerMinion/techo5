//go:build spot

package display

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// roomsSample is two rooms as the dashboard package makes them from a dashboard with two sections.
func roomsSample() dashboard.Drawn {
	light := func(name string, on bool, pct float64) dashboard.Tile {
		t := dashboard.Tile{Entity: "light." + name, Name: name, Icon: "ceiling-light", Value: "Off", On: on,
			Tap:    &dashboard.Action{Entity: "light." + name, Service: "light.toggle"},
			Adjust: &dashboard.Adjust{Entity: "light." + name, Kind: "brightness", Value: pct, Min: 0, Max: 100, Step: 1}}
		if on {
			t.Value = "On · 65%"
		}
		return t
	}
	scene := func(name string) dashboard.Tile {
		return dashboard.Tile{Entity: "scene." + name, Name: name, Icon: "palette-outline", Value: "Scene",
			Tap: &dashboard.Action{Entity: "scene." + name, Service: "scene.turn_on"}}
	}
	office := dashboard.Room{
		Name: "Office",
		Sensors: []dashboard.Tile{
			{Entity: "sensor.t", Icon: "thermometer", Value: "19.9 °C"},
			{Entity: "sensor.h", Icon: "water-percent", Value: "54%"},
			{Entity: "binary_sensor.desk", Icon: "motion-sensor-off", Value: "Clear"},
		},
		Modes: []dashboard.Tile{scene("workbench"), scene("accent")},
		Big:   []dashboard.Tile{light("Overhead", true, 65), light("Desk", false, 40)},
		Small: []dashboard.Tile{scene("workbench"), scene("accent"), light("Overhead", true, 65), scene("reading")},
	}
	living := dashboard.Room{Name: "Living Room", Big: []dashboard.Tile{light("Lamp", true, 30)}}
	return dashboard.Drawn{Rooms: []dashboard.Room{office, living}}
}

// roomsRig is a Spot display with the rooms page drawn once.
func roomsRig(t *testing.T) (*Display, dashboard.Drawn) {
	t.Helper()
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	v := roomsSample()
	d.r.roomPage(v, d.rooms, d.dashAdjust, side/2, side/2, roomsRad, time.Now())
	return d, v
}

// redraw draws the page again as d now has it, as the next frame would.
func redraw(d *Display, v dashboard.Drawn) {
	d.mu.Lock()
	rv, adj := d.rooms, d.dashAdjust
	d.mu.Unlock()
	d.r.roomPage(v, rv, adj, side/2, side/2, roomsRad, time.Now())
}

// keepPNG writes the frame to $TECHO5_ROOMS_PNG/name.png when that is set, to look at.
func keepPNG(t *testing.T, img image.Image, name string) {
	dir := os.Getenv("TECHO5_ROOMS_PNG")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func zonesOf(s roomShown, part roomPart) []roomZone {
	var out []roomZone
	for _, z := range s.zones {
		if z.part == part {
			out = append(out, z)
		}
	}
	return out
}

func middle(r image.Rectangle) image.Point { return image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2) }

// The page draws each part where a finger can find it: the name (a list of rooms to go to), a button
// for each mode, the big tile with arrows to the next, a page of three small tiles, and the pill. The
// rim is lit to the big light's level.
func TestTheRoomsPageHasItsParts(t *testing.T) {
	d, _ := roomsRig(t)
	keepPNG(t, d.r.dst, "office")
	s := d.r.roomsDrawn()
	if !s.up || len(s.names) != 2 {
		t.Fatalf("drawn %+v", s)
	}
	for part, want := range map[roomPart]int{roomTitle: 1, roomMode: 2, roomBig: 1, roomPrev: 1, roomNext: 1, roomSmall: 3, roomPill: 1} {
		if got := len(zonesOf(s, part)); got != want {
			t.Errorf("part %d: %d zones, want %d", part, got, want)
		}
	}
	if s.smallN != 2 || s.bigN != 2 {
		t.Errorf("pages of small tiles %d, big tiles %d", s.smallN, s.bigN)
	}
	// Along the rim at a quarter of the dial (lit, the light at 65%) and at nine tenths (not).
	pal := d.r.palette(dashboard.Theme{})
	at := func(frac float64) image.Point {
		a := (roomRimFrom + frac*(roomRimTo-roomRimFrom)) * math.Pi / 180
		rad := float64(roomRimIn+roomRimOut) / 2 * roomsRad / 240
		return image.Pt(side/2+int(rad*math.Sin(a)), side/2-int(rad*math.Cos(a)))
	}
	if p := at(0.25); d.r.dst.RGBAAt(p.X, p.Y) != pal.active {
		t.Errorf("rim at a quarter is %v, want lit %v", d.r.dst.RGBAAt(p.X, p.Y), pal.active)
	}
	if p := at(0.9); d.r.dst.RGBAAt(p.X, p.Y) == pal.active {
		t.Errorf("rim at nine tenths is lit")
	}
}

// A tap on the name opens the list of rooms, and a tap on a room there opens it; the pill closes the
// list without choosing.
func TestTheRoomListGoesToAnotherRoom(t *testing.T) {
	d, v := roomsRig(t)
	d.roomTap(middle(zonesOf(d.r.roomsDrawn(), roomTitle)[0].r).X, middle(zonesOf(d.r.roomsDrawn(), roomTitle)[0].r).Y)
	if !d.rooms.list {
		t.Fatal("the name did not open the list")
	}
	redraw(d, v)
	keepPNG(t, d.r.dst, "list")
	rows := zonesOf(d.r.roomsDrawn(), roomListRow)
	if len(rows) != 2 {
		t.Fatalf("list rows %+v", rows)
	}
	p := middle(rows[1].r)
	d.roomTap(p.X, p.Y)
	if d.rooms.list || roomCurrent(v.Rooms, d.rooms) != 1 {
		t.Fatalf("after choosing: %+v", d.rooms)
	}
	redraw(d, v)
	keepPNG(t, d.r.dst, "living")
	if s := d.r.roomsDrawn(); s.bigN != 1 || len(zonesOf(s, roomPrev)) != 0 || len(zonesOf(s, roomTitle)) != 1 {
		t.Errorf("living room drawn %+v", s)
	}
}

// A swipe across the big tile goes to the next one, and back; one across the small tiles to their
// next page, and no further than the last.
func TestSwipesTurnTheBigTileAndTheSmallOnes(t *testing.T) {
	d, v := roomsRig(t)
	swipe := func(y, from, to int) {
		d.roomDown(from, y)
		d.roomMove((from+to)/2, y)
		d.roomMove(to, y)
		d.roomRelease(to, y)
		redraw(d, v)
	}
	swipe(282, 330, 200)
	if d.rooms.big != 1 {
		t.Fatalf("big tile %d after a swipe left", d.rooms.big)
	}
	keepPNG(t, d.r.dst, "desk")
	swipe(282, 200, 330)
	if d.rooms.big != 0 {
		t.Fatalf("big tile %d after a swipe back", d.rooms.big)
	}
	swipe(377, 330, 150)
	swipe(377, 330, 150)
	if d.rooms.page != 1 {
		t.Fatalf("small page %d, want the last (1)", d.rooms.page)
	}
	if n := len(zonesOf(d.r.roomsDrawn(), roomSmall)); n != 1 {
		t.Errorf("the last page has %d tiles, want 1", n)
	}
}

// A finger along the rim turns the dial: the level follows it, drawn as it goes.
func TestTheRimSetsTheLevel(t *testing.T) {
	d, v := roomsRig(t)
	at := func(frac float64) (int, int) {
		a := (roomRimFrom + frac*(roomRimTo-roomRimFrom)) * math.Pi / 180
		rad := float64(roomRimIn+roomRimOut) / 2 * roomsRad / 240
		return side/2 + int(rad*math.Sin(a)), side/2 - int(rad*math.Cos(a))
	}
	x, y := at(0.65)
	d.roomDown(x, y)
	x, y = at(0.2)
	d.roomMove(x, y)
	if d.dashAdjust.entity != "light.Overhead" || d.dashAdjust.value < 18 || d.dashAdjust.value > 22 {
		t.Fatalf("while turning: %+v", d.dashAdjust)
	}
	d.mu.Lock()
	adj := d.dashAdjust
	d.mu.Unlock()
	d.r.roomPage(v, d.rooms, adj, side/2, side/2, roomsRad, time.Now())
	keepPNG(t, d.r.dst, "dial")
}

// A dial being turned sends its level on the way, at most every roomDialEvery, so the room can be
// watched following the finger; the level where the finger lifts goes too, unless it was the last sent.
func TestTheDialSendsAsItTurns(t *testing.T) {
	d, _ := roomsRig(t)
	var sent []float64
	was := roomSetLevel
	roomSetLevel = func(_ dashboard.Adjust, v float64) { sent = append(sent, v) }
	t.Cleanup(func() { roomSetLevel = was })
	at := func(frac float64) (int, int) {
		a := (roomRimFrom + frac*(roomRimTo-roomRimFrom)) * math.Pi / 180
		rad := float64(roomRimIn+roomRimOut) / 2 * roomsRad / 240
		return side/2 + int(rad*math.Sin(a)), side/2 - int(rad*math.Cos(a))
	}
	x, y := at(0.65)
	d.roomDown(x, y)
	x, y = at(0.2)
	d.roomMove(x, y) // the first level goes at once
	x, y = at(0.3)
	d.roomMove(x, y) // too soon after it
	if len(sent) != 1 || sent[0] < 18 || sent[0] > 22 {
		t.Fatalf("sent while turning %v, want one near 20", sent)
	}
	d.roomRelease(x, y)
	if len(sent) != 2 || sent[1] < 28 || sent[1] > 32 {
		t.Fatalf("sent %v, want the level where it lifted (near 30) last", sent)
	}

	// Lifted where the last level sent was: nothing more to send.
	sent = nil
	x, y = at(0.65)
	d.roomDown(x, y)
	x, y = at(0.5)
	d.roomMove(x, y)
	d.roomRelease(x, y)
	if len(sent) != 1 {
		t.Errorf("sent %v, want the one level once", sent)
	}
}

// A turn of the big tile or of the small ones slides the new one in from the side it came from, and
// the loop draws quickly until it is in place.
func TestATurnSlidesInFromItsSide(t *testing.T) {
	d, v := roomsRig(t)
	d.roomDown(330, 282)
	d.roomMove(200, 282)
	d.roomRelease(200, 282)
	slide := d.rooms.bigSlide
	if slide.dir != 1 || !d.rooms.sliding(slide.at) {
		t.Fatalf("after a swipe left: %+v", slide)
	}
	if shift, fade := slide.progress(slide.at); shift != 1 || fade >= 1 {
		t.Errorf("at its start: shift %v fade %v, want 1 and faded", shift, fade)
	}
	if shift, fade := slide.progress(slide.at.Add(roomSlideFor)); shift != 0 || fade != 1 {
		t.Errorf("once over: shift %v fade %v", shift, fade)
	}
	if d.rooms.sliding(slide.at.Add(roomSlideFor)) {
		t.Error("still sliding once over")
	}
	d.r.roomPage(v, d.rooms, dashAdjusting{}, side/2, side/2, roomsRad, slide.at.Add(roomSlideFor/4))
	keepPNG(t, d.r.dst, "sliding")

	// Back the other way: in from the left. A page of small tiles past the last is no turn at all.
	d.withRooms(func(rv *roomsView) { rv.turnBig(-1, 2, time.Now()) })
	if d.rooms.bigSlide.dir != -1 {
		t.Errorf("the one before slides %d", d.rooms.bigSlide.dir)
	}
	d.withRooms(func(rv *roomsView) { rv.turnPage(-1, 2, time.Now()) })
	if d.rooms.pageSlide.dir != 0 {
		t.Error("a turn before the first page slid")
	}
}

// A long name is drawn a little smaller to fit whole, down to a least size, and cut only past it.
func TestALongNameShrinksThenIsCut(t *testing.T) {
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	room := 190
	if f, w := r.shrunk(false, "Desk", room, 36, 28); w != "Desk" || f != r.textFacePx(false, 36) {
		t.Errorf("a short name: %q, not at full size", w)
	}
	long := "Overhead Office"
	if r.width(r.textFacePx(false, 36), long) <= room {
		t.Skip("the font fits it at full size")
	}
	f, w := r.shrunk(false, long, room, 36, 28)
	if r.width(f, w) > room {
		t.Errorf("%q is %d wide, room %d", w, r.width(f, w), room)
	}
	if r.width(r.textFacePx(false, 28), long) <= room && w != long {
		t.Errorf("%q cut, though it fits at the least size", w)
	}
	f, w = r.shrunk(false, "Overhead Office Lights And The Lamp Beside The Door", room, 36, 28)
	if f != r.textFacePx(false, 28) || w == "" || r.width(f, w) > room {
		t.Errorf("a name too long for any size: %q", w)
	}
}

func BenchmarkRoomsPage(b *testing.B) {
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	v := roomsSample()
	r.roomPage(v, roomsView{}, dashAdjusting{}, side/2, side/2, roomsRad, time.Now())
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.roomPage(v, roomsView{}, dashAdjusting{}, side/2, side/2, roomsRad, time.Now())
	}
}

// A section with a background tints its room's ground: the section's color over the page's at its
// opacity, the unlit dial following it; a room without one keeps the page's own.
func TestASectionsBackgroundTintsItsRoom(t *testing.T) {
	d, v := roomsRig(t)
	pal := d.r.palette(dashboard.Theme{})
	plain := d.r.dst.RGBAAt(side/2, 236) // between the big tile and the small ones: ground
	if plain != pal.bg {
		t.Fatalf("ground %v, want the page's %v", plain, pal.bg)
	}
	purple := dashboard.RoomBackground{Set: true, Color: rgb(0x6e41ab), Opacity: 0.3}
	v.Rooms[0].Background = purple
	redraw(d, v)
	if got, want := d.r.dst.RGBAAt(side/2, 236), lerp(pal.bg, purple.Color, 0.3); got != want {
		t.Errorf("tinted ground %v, want %v", got, want)
	}
	keepPNG(t, d.r.dst, "tinted")
	v.Rooms[0].Background = dashboard.RoomBackground{Set: true, Opacity: 0.5}
	redraw(d, v)
	if got, want := d.r.dst.RGBAAt(side/2, 236), lerp(pal.bg, pal.card, 0.5); got != want {
		t.Errorf("a background with no color: %v, want the card color's %v", got, want)
	}
}

// A finger that comes down in the gap at the dial's foot, where the menu's pill is, does not turn the
// dial: a swipe up from the pill leaves the light as it was. One that comes down on the dial and goes
// past its end stays at that end.
func TestTheDialIgnoresAFingerInItsGap(t *testing.T) {
	d, _ := roomsRig(t)
	var sent []float64
	was := roomSetLevel
	roomSetLevel = func(_ dashboard.Adjust, v float64) { sent = append(sent, v) }
	t.Cleanup(func() { roomSetLevel = was })
	pill := middle(zonesOf(d.r.roomsDrawn(), roomPill)[0].r)
	if _, ok := d.r.roomsDrawn().rimAt(pill.X, pill.Y, false); !ok {
		t.Fatal("the pill is not in reach of the rim: the test proves nothing")
	}
	d.roomDown(pill.X, pill.Y)
	for _, dx := range []int{-30, 30} { // up and to either side, toward each end of the dial
		d.roomMove(pill.X+dx/2, pill.Y-10)
		d.roomMove(pill.X+dx, pill.Y-20)
	}
	d.roomRelease(pill.X+30, pill.Y-20)
	if len(sent) != 0 {
		t.Errorf("a swipe from the pill sent %v", sent)
	}

	at := func(frac float64) (int, int) {
		a := (roomRimFrom + frac*(roomRimTo-roomRimFrom)) * math.Pi / 180
		rad := float64(roomRimIn+roomRimOut) / 2 * roomsRad / 240
		return side/2 + int(rad*math.Sin(a)), side/2 - int(rad*math.Cos(a))
	}
	x, y := at(0.05)
	d.roomDown(x, y)
	x, y = at(-0.05) // past the start, into the gap
	d.roomMove(x, y)
	d.roomRelease(x, y)
	if len(sent) != 1 || sent[0] != 0 {
		t.Errorf("turned past the start: sent %v, want [0]", sent)
	}
}

// A finger that goes on past an end of the dial, through the gap at the foot and up the other side, stays at
// the end it went past, slowly or in one jump; coming back, it turns the dial again.
func TestTheDialStaysAtTheEndItWasTurnedPast(t *testing.T) {
	var sent []float64
	was := roomSetLevel
	roomSetLevel = func(_ dashboard.Adjust, v float64) { sent = append(sent, v) }
	t.Cleanup(func() { roomSetLevel = was })
	for _, c := range []struct {
		name string
		deg  []float64
		want float64 // of the whole dial
	}{
		{"past full, slowly", []float64{130, 145, 160, 175, 185, 200, 215, 230}, 1},
		{"past full, in one jump", []float64{140, 215}, 1},
		{"past the start, slowly", []float64{-130, -145, -160, -175, -185, -200, -215, -230}, 0},
		{"past the start, in one jump", []float64{-140, -215}, 0},
		{"past full and back", []float64{130, 160, 200, 160, 120}, 0.9},
	} {
		d, _ := roomsRig(t)
		at := func(deg float64) (int, int) {
			a, rad := deg*math.Pi/180, float64(roomRimIn+roomRimOut)/2*roomsRad/240
			return side/2 + int(rad*math.Sin(a)), side/2 - int(rad*math.Cos(a))
		}
		sent = nil
		d.roomDown(at(c.deg[0]))
		a := d.roomF.adjust
		if a == nil {
			t.Fatal("the big tile has no dial: the test proves nothing")
		}
		for _, deg := range c.deg[1:] {
			d.roomMove(at(deg))
		}
		d.roomRelease(at(c.deg[len(c.deg)-1]))
		want := a.Min + c.want*(a.Max-a.Min)
		if len(sent) == 0 || math.Abs(sent[len(sent)-1]-want) > (a.Max-a.Min)*0.02 {
			t.Errorf("%s: sent %v, want %v at the end", c.name, sent, want)
		}
	}
}

// A long name widens the big tile's zone over the inner edge of the ‹ › arrows; a tap there turns to
// the next tile rather than toggling this one.
func TestTheArrowsAreTappedBeforeALongBigTile(t *testing.T) {
	d, v := roomsRig(t)
	v.Rooms[0].Big[0].Name = "Overhead Office Lights By The Window"
	v.Rooms[0].Big[0].Value = "On · 65% · Warm white"
	redraw(d, v)
	s := d.r.roomsDrawn()
	big, next := zonesOf(s, roomBig)[0].r, zonesOf(s, roomNext)[0].r
	both := big.Intersect(next)
	if both.Empty() {
		t.Fatalf("the big tile %v does not reach the arrow %v: the test proves nothing", big, next)
	}
	p := middle(both)
	d.roomTap(p.X, p.Y)
	if d.rooms.big != 1 {
		t.Errorf("a tap on the arrow's inner edge left the big tile at %d", d.rooms.big)
	}
}

// A thermostat with no tap of its own is not stepped by a tap on its left or right third, as the cards
// layout steps it: the room draws no − or + to tap. A badge that only holds does nothing either.
func TestARoomThermostatIsNotSteppedByATap(t *testing.T) {
	d, v := roomsRig(t)
	var set []float64
	prevSet, prevNow := climateSet, climateNow
	climateSet = func(_ string, low, _ float64) { set = append(set, low) }
	climateNow = func(string) (dashboard.ClimateNow, bool) {
		return dashboard.ClimateNow{State: "heat", HasTarget: true, Target: 21, Step: 0.5}, true
	}
	t.Cleanup(func() { climateSet, climateNow = prevSet, prevNow })
	thermostat := dashboard.Tile{Entity: "climate.office", Name: "Heating", Icon: "thermostat", Value: "21 °C"}
	v.Rooms[0].Big = []dashboard.Tile{thermostat}
	v.Rooms[0].Modes = []dashboard.Tile{thermostat}
	redraw(d, v)
	s := d.r.roomsDrawn()
	for _, part := range []roomPart{roomBig, roomMode} {
		r := zonesOf(s, part)[0].r
		for _, x := range []int{r.Min.X + 2, r.Max.X - 2} {
			d.roomTap(x, middle(r).Y)
		}
	}
	if len(set) != 0 {
		t.Errorf("taps set the thermostat to %v", set)
	}
}

// A second room with the same name as another opens from the list, as one with no name does.
func TestTheListOpensASecondRoomOfTheSameName(t *testing.T) {
	d, v := roomsRig(t)
	v.Rooms = append(v.Rooms, dashboard.Room{Name: "Office", Big: v.Rooms[1].Big}, dashboard.Room{Big: v.Rooms[1].Big})
	for _, want := range []int{2, 3} {
		d.withRooms(func(rv *roomsView) { rv.list, rv.listTop = true, 0 })
		redraw(d, v)
		rows := zonesOf(d.r.roomsDrawn(), roomListRow)
		if len(rows) != 4 {
			t.Fatalf("list rows %+v", rows)
		}
		p := middle(rows[want].r)
		d.roomTap(p.X, p.Y)
		if got := roomCurrent(v.Rooms, d.rooms); got != want {
			t.Errorf("chose row %d, room %d up", want, got)
		}
	}
}

// A swipe often begins at the screen's edge, on the dial: going inward it turns the big tile or the small
// ones, and leaves the level alone. One that goes along the rim is a turn of the dial, and stays one when
// it cuts the corner later.
func TestASwipeInFromTheRimTurnsTheTile(t *testing.T) {
	d, v := roomsRig(t)
	var sent []float64
	was := roomSetLevel
	roomSetLevel = func(_ dashboard.Adjust, v float64) { sent = append(sent, v) }
	t.Cleanup(func() { roomSetLevel = was })
	swipe := func(y, from, to int) {
		t.Helper()
		if _, ok := d.r.roomsDrawn().rimAt(from, y, true); !ok {
			t.Fatalf("%d,%d is not on the rim: the test proves nothing", from, y)
		}
		d.roomDown(from, y)
		step := 15
		if to < from {
			step = -step
		}
		for x := from + step; abs(to-x) > abs(step); x += step {
			d.roomMove(x, y)
			if d.dashAdjust.entity != "" {
				t.Fatalf("a swipe at %d,%d turns the dial: %+v", x, y, d.dashAdjust)
			}
		}
		d.roomMove(to, y)
		d.roomRelease(to, y)
		redraw(d, v)
	}
	swipe(282, 450, 250) // in from the right edge
	if d.rooms.big != 1 {
		t.Errorf("big tile %d after a swipe in from the right, want 1", d.rooms.big)
	}
	swipe(282, 30, 230) // and from the left
	if d.rooms.big != 0 {
		t.Errorf("big tile %d after a swipe in from the left, want 0", d.rooms.big)
	}
	swipe(377, 405, 200) // the small tiles, where the rim slants
	if d.rooms.page != 1 {
		t.Errorf("small page %d after a swipe in from the right, want 1", d.rooms.page)
	}
	if len(sent) != 0 {
		t.Errorf("swipes sent levels %v", sent)
	}

	// Down along the rim from the right, then straight across.
	d.roomDown(450, 240)
	d.roomMove(448, 270)
	d.roomMove(420, 330)
	d.roomRelease(420, 330)
	if len(sent) == 0 || d.rooms.big != 0 {
		t.Errorf("a turn of the dial sent %v and left the big tile at %d", sent, d.rooms.big)
	}
}

// Only a light is sent its level as the dial turns: a cover, a thermostat and the rest get theirs once,
// where the finger lifts.
func TestOnlyALightFollowsTheDial(t *testing.T) {
	for _, kind := range []string{"position", "temperature", "speed", "volume"} {
		d, v := roomsRig(t)
		v.Rooms[0].Big[0].Adjust.Kind = kind
		redraw(d, v)
		var sent []float64
		was := roomSetLevel
		roomSetLevel = func(_ dashboard.Adjust, v float64) { sent = append(sent, v) }
		t.Cleanup(func() { roomSetLevel = was })
		at := func(frac float64) (int, int) {
			a := (roomRimFrom + frac*(roomRimTo-roomRimFrom)) * math.Pi / 180
			rad := float64(roomRimIn+roomRimOut) / 2 * roomsRad / 240
			return side/2 + int(rad*math.Sin(a)), side/2 - int(rad*math.Cos(a))
		}
		x, y := at(0.65)
		d.roomDown(x, y)
		x, y = at(0.6)
		d.roomMove(x, y)
		x, y = at(0.3)
		d.roomMove(x, y)
		if len(sent) != 0 || d.dashAdjust.value < 28 || d.dashAdjust.value > 32 {
			t.Errorf("%s while turning: sent %v, drawn %+v; want nothing sent and near 30 drawn", kind, sent, d.dashAdjust)
		}
		d.roomRelease(x, y)
		if len(sent) != 1 || sent[0] < 28 || sent[0] > 32 {
			t.Errorf("%s: sent %v, want once, near 30", kind, sent)
		}
	}
}

// A long room name stays inside the dial: the frame from the dial outward is the same whatever the room
// is called, with the list's chevron after the name or without.
func TestALongRoomNameStaysInsideTheDial(t *testing.T) {
	for _, rooms := range []int{1, 2} {
		d, v := roomsRig(t)
		v.Rooms = v.Rooms[:rooms]
		v.Rooms[0].Name = ""
		redraw(d, v)
		plain := append([]byte{}, d.r.dst.Pix...)
		for _, name := range []string{"Living Room", "Master Bedroom", "Upstairs Guest Bathroom", "WWWWWWWWWWWWWWWWWWWW"} {
			v.Rooms[0].Name = name
			redraw(d, v)
			keepPNG(t, d.r.dst, "name-"+name)
			over := 0
			for y := 0; y < side; y++ {
				for x := 0; x < side; x++ {
					if math.Hypot(float64(x)+0.5-side/2, float64(y)+0.5-side/2) < roomRimIn*roomsRad/240.0-1 {
						continue
					}
					i := d.r.dst.PixOffset(x, y)
					if string(plain[i:i+4]) != string(d.r.dst.Pix[i:i+4]) {
						over++
					}
				}
			}
			if over > 0 {
				t.Errorf("%q with %d rooms: %d pixels over the dial", name, rooms, over)
			}
		}
	}
}

// With the menu button off, the foot of the page is empty to the eye and the finger; the list of rooms
// keeps the button that closes it (#1286).
func TestTheRoomsMenuButtonCanBeOff(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { config.Use(filepath.Join(t.TempDir(), "state.json")) })
	d, v := roomsRig(t)
	pill := zonesOf(d.r.roomsDrawn(), roomPill)[0].r
	at := middle(pill)
	if err := config.Set().Dashboard().HideRoomsMenu(true); err != nil {
		t.Fatal(err)
	}
	redraw(d, v)
	keepPNG(t, d.r.dst, "nomenu")
	if n := len(zonesOf(d.r.roomsDrawn(), roomPill)); n != 0 {
		t.Fatalf("%d pills to tap with the menu button off", n)
	}
	name := middle(zonesOf(d.r.roomsDrawn(), roomTitle)[0].r)
	d.roomTap(name.X, name.Y)
	redraw(d, v)
	if n := len(zonesOf(d.r.roomsDrawn(), roomPill)); n != 1 {
		t.Fatalf("%d close buttons on the list of rooms, want 1", n)
	}
	d.roomTap(at.X, at.Y)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.rooms.list {
		t.Error("the close button left the list up")
	}
}
