//go:build !dot

package display

import (
	"image"
	"log/slog"
	"math"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// A drawn dashboard a room at a time (Dashboard as Rooms, dashboard/lovelace_rooms.go): one page per
// room on a circle, which never scrolls. From the top: the room's name, a tap for the list of rooms;
// the sensor line; the round mode buttons; the big tile, a sideways swipe or ‹ › to the next, with a
// dial of segments along the rim for its level; the row of small tiles, a page of three at a time;
// and a pill at the foot for the device's menu. The page is laid out on a circle of radius 240 (the
// Spot's) and scaled to the circle it is given, so the Show can draw the same page at its side.

// roomsView is which room is up and how it is turned: the Display's, copied into each frame.
type roomsView struct {
	chosen  *roomChoice // the room chosen from the list; nil for none, the device's own room
	big     int         // its big tile
	page    int         // its page of small tiles
	list    bool        // the list of rooms is open
	listTop int         // the first room the list shows

	bigSlide, pageSlide roomSlide // the last turn of each, for the slide into place
}

// roomChoice is a room chosen from the list: by its name, so a room added before it does not move the
// page, and which of the rooms with that name it is, counting from 0. Two sections can have the same
// heading, or headings with no words, and the second of them is a room to go to too.
type roomChoice struct {
	name string
	nth  int
}

// roomChoiceAt is the choice of room i of the rooms named names, in order.
func roomChoiceAt(names []string, i int) roomChoice {
	c := roomChoice{name: names[i]}
	for _, n := range names[:i] {
		if n == c.name {
			c.nth++
		}
	}
	return c
}

// roomSlide is a turn of the big tile or the small ones, which slides the new one in from the side it
// came from: dir is +1 for the next (in from the right), -1 for the one before, 0 for none.
type roomSlide struct {
	dir int
	at  time.Time
}

// turnBig turns to the big tile step along of n, round from the last to the first.
func (rv *roomsView) turnBig(step, n int, now time.Time) {
	if n < 2 {
		return
	}
	rv.big = (rv.big + step + n) % n
	rv.bigSlide = roomSlide{dir: step, at: now}
}

// turnPage turns to the page of small tiles step along of pages; there is none past either end.
func (rv *roomsView) turnPage(step, pages int, now time.Time) {
	to := min(max(rv.page+step, 0), pages-1)
	if to == rv.page {
		return
	}
	rv.page = to
	rv.pageSlide = roomSlide{dir: step, at: now}
}

// roomPart is what a part of the page does when touched.
type roomPart int

const (
	roomTitle roomPart = iota + 1
	roomMode
	roomBig
	roomPrev
	roomNext
	roomSmall
	roomPill
	roomListRow
)

// roomZone is a part of the page where it was last drawn, for a tap to find.
type roomZone struct {
	part  roomPart
	r     image.Rectangle
	index int // a room's in the list
	tile  dashboard.Tile
}

// roomShown is where the page was last drawn, for the touch goroutine: its circle and its parts, and
// whether it was drawn at all (a page of cards instead, or none).
type roomShown struct {
	up     bool
	cx, cy int
	rad    int
	zones  []roomZone
	names  []string // the rooms, in order
	listN  int      // how many the list showed
	big    *dashboard.Tile
	smallN int // pages of small tiles
	bigN   int
}

// Sizes of the page, on a circle of radius 240.
const (
	roomRimSegments = 30
	roomRimFrom     = -150.0 // the dial's start and end, in degrees clockwise from the top; open at the foot
	roomRimTo       = 150.0
	roomRimGap      = 2.2 // degrees between segments
	roomRimIn       = 212
	roomRimOut      = 234
	roomSmallPer    = 3 // small tiles on a page
	roomListMax     = 5 // rooms the list shows at once
)

// roomCurrent is the room rv shows in rooms: the one chosen; with none chosen (or one gone), the
// device's own room, else the first.
func roomCurrent(rooms []dashboard.Room, rv roomsView) int {
	if c := rv.chosen; c != nil {
		nth := 0
		for i, r := range rooms {
			if r.Name != c.name {
				continue
			}
			if nth == c.nth {
				return i
			}
			nth++
		}
	}
	for i, r := range rooms {
		if r.Here {
			return i
		}
	}
	return 0
}

// rimAt is the level the rim gives a finger at x, y, from 0 at the dial's start to 1 at its end, and
// whether the finger is on the rim at all: within the band, with some slack inside it. A finger coming
// down (down) must come down on the dial itself, not in the gap at its foot, where the menu's pill is
// and a swipe up from it would set the level to one end. One already turning it that goes past an end
// stays at that end.
func (s roomShown) rimAt(x, y int, down bool) (float64, bool) {
	k := float64(s.rad) / 240
	dx, dy := float64(x-s.cx), float64(y-s.cy)
	d := math.Hypot(dx, dy)
	if d < (roomRimIn-26)*k {
		return 0, false
	}
	a := math.Atan2(dx, -dy) * 180 / math.Pi
	if down && (a < roomRimFrom || a > roomRimTo) {
		return 0, false
	}
	return min(max((a-roomRimFrom)/(roomRimTo-roomRimFrom), 0), 1), true
}

// goesInward is whether a finger that came down on the rim at from and is now at to left it for the
// middle of the page, a swipe, rather than going along it, a turn of the dial: how much nearer the
// middle it is, against how far round it went. A swipe across the small tiles, low on the circle, leaves
// the rim at a slant, so one going in by two thirds of what it goes round is a swipe already.
func (s roomShown) goesInward(from, to image.Point) bool {
	polar := func(p image.Point) (d, a float64) {
		dx, dy := float64(p.X-s.cx), float64(p.Y-s.cy)
		return math.Hypot(dx, dy), math.Atan2(dx, -dy)
	}
	d0, a0 := polar(from)
	d1, a1 := polar(to)
	round := math.Abs(math.Remainder(a1-a0, 2*math.Pi)) * d0
	return (d0-d1)*3 > round*2
}

// roomsDrawn is what setRooms kept.
func (r *paint) roomsDrawn() roomShown {
	r.zmu.Lock()
	defer r.zmu.Unlock()
	return r.roomsAt
}

// roomFinger is a finger on the rooms page: where it came down, and what it is doing.
type roomFinger struct {
	at     image.Point
	down   bool
	moved  bool
	rim    bool    // turning the dial
	frac   float64 // how far round the dial it is, 0 to 1
	value  float64
	adjust *dashboard.Adjust
	sent   float64   // the level last sent while turning, so the room can be watched as it changes
	sentAt time.Time // when; zero for none yet
}

// roomDialEvery is how often a dial being turned sends a light's level on the way, rather than only when the
// finger lifts: often enough to watch the room follow it, seldom enough not to bury a light (a Zigbee
// group especially) in levels it is already past. Only a light's: a cover would set off for each level the
// finger passes, a player get louder than was meant and a thermostat switch its heating, so everything
// else gets its level once, when the finger lifts.
const roomDialEvery = 600 * time.Millisecond

// roomSetLevel sends a dial's level; a variable so that a test can see what is sent, and when.
var roomSetLevel = func(a dashboard.Adjust, v float64) { dashboard.Get().SetLevel(a, v) }

// roomsUp is whether the page last drawn was the rooms page.
func (d *Display) roomsUp() bool {
	return d.r != nil && d.r.roomsDrawn().up
}

// roomDown is a finger coming down on the page: on the rim, it may be a turn of the dial, which roomMove
// decides by the way it sets off.
func (d *Display) roomDown(x, y int) {
	s := d.r.roomsDrawn()
	f := roomFinger{at: image.Pt(x, y), down: true}
	d.mu.Lock()
	list := d.rooms.list
	d.mu.Unlock()
	if !list && s.big != nil && s.big.Adjust != nil {
		if frac, ok := s.rimAt(x, y, true); ok {
			a := *s.big.Adjust
			f.rim, f.adjust = true, &a
			f.frac, f.value = frac, a.Snap(a.Min+frac*(a.Max-a.Min))
		}
	}
	d.mu.Lock()
	d.roomF = f
	d.mu.Unlock()
}

// roomMove is the finger moving: the dial follows it round, and anything else waits for it to lift.
func (d *Display) roomMove(x, y int) {
	s := d.r.roomsDrawn()
	d.mu.Lock()
	f := &d.roomF
	if !f.moved && (abs(x-f.at.X) > holdStill || abs(y-f.at.Y) > holdStill) {
		f.moved = true
		// Which way it set off says what it is, once and for all: a swipe begins at the screen's edge as
		// often as not, which is where the dial is.
		if f.rim && s.goesInward(f.at, image.Pt(x, y)) {
			f.rim = false
		}
	}
	var send *dashboard.Adjust
	var level float64
	if f.rim && f.moved {
		if frac, ok := s.rimAt(x, y, false); ok {
			// The gap at the foot joins the dial's two ends, so a finger going on past one would come out at the
			// other: a light turned up to full would go off, a player turned down would go to its loudest. It
			// stays at the end it went past.
			if math.Abs(frac-f.frac) > 0.5 {
				frac = math.Round(f.frac)
			}
			a := f.adjust
			f.frac, f.value = frac, a.Snap(a.Min+frac*(a.Max-a.Min))
			d.dashAdjust = dashAdjusting{entity: a.Entity, value: f.value}
			if now := time.Now(); a.Kind == "brightness" && (f.sentAt.IsZero() || f.value != f.sent) && now.Sub(f.sentAt) >= roomDialEvery {
				f.sent, f.sentAt = f.value, now
				send, level = a, f.value
			}
		}
	}
	d.mu.Unlock()
	if send != nil {
		slog.Info("dashboard rooms dial", "entity", send.Entity, "to", level, "turning", true)
		roomSetLevel(*send, level)
	}
}

// roomSwipe is how far across a finger goes to turn to the next big tile or page of small ones.
const roomSwipe = 50

// roomRelease is the finger lifting at x, y: the dial sets its level; a swipe across the big tile or
// the small ones turns to the next; one up or down the list of rooms scrolls it. A finger that hardly
// moved is a tap, at the place it came down (roomTap, from drawnTap).
func (d *Display) roomRelease(x, y int) {
	s := d.r.roomsDrawn()
	d.mu.Lock()
	f := d.roomF
	d.roomF = roomFinger{}
	d.dashAdjust = dashAdjusting{}
	d.mu.Unlock()
	if !f.down {
		return
	}
	if f.rim && f.moved {
		if f.sentAt.IsZero() || f.value != f.sent {
			slog.Info("dashboard rooms dial", "entity", f.adjust.Entity, "to", f.value)
			roomSetLevel(*f.adjust, f.value)
		}
		return
	}
	dx, dy := x-f.at.X, y-f.at.Y
	w := d.r.s(tapWander)
	if f.moved && abs(dx) <= w && abs(dy) <= w {
		d.roomTap(f.at.X, f.at.Y) // a tap that wandered
		return
	}
	if !f.moved {
		return // a tap: drawnTap does it
	}
	k := float64(s.rad) / 240
	swipe := int(roomSwipe * k)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.rooms.list {
		if abs(dy) > swipe && abs(dy) > abs(dx) {
			step := 1
			if dy > 0 {
				step = -1
			}
			d.rooms.listTop = min(max(d.rooms.listTop+step, 0), max(len(s.names)-s.listN, 0))
		}
		return
	}
	if abs(dx) < swipe || abs(dx) < abs(dy) {
		return
	}
	step := 1
	if dx > 0 {
		step = -1 // a finger moving right brings the one before
	}
	rel := float64(f.at.Y-s.cy) / k
	switch {
	case rel > 0 && rel < 100 && s.bigN > 1:
		d.rooms.turnBig(step, s.bigN, time.Now())
	case rel >= 100 && s.smallN > 1:
		d.rooms.turnPage(step, s.smallN, time.Now())
	}
}

// roomTap is a tap at x, y on the page.
func (d *Display) roomTap(x, y int) {
	s := d.r.roomsDrawn()
	var z *roomZone
	for i := range s.zones {
		if image.Pt(x, y).In(s.zones[i].r) {
			z = &s.zones[i]
			break
		}
	}
	d.mu.Lock()
	list := d.rooms.list
	d.mu.Unlock()
	if z == nil {
		if list {
			d.withRooms(func(rv *roomsView) { rv.list = false })
		}
		return
	}
	switch z.part {
	case roomTitle:
		d.withRooms(func(rv *roomsView) { rv.list, rv.listTop = true, 0 })
	case roomListRow:
		if z.index < len(s.names) {
			c := roomChoiceAt(s.names, z.index)
			d.withRooms(func(rv *roomsView) { *rv = roomsView{chosen: &c} })
		}
	case roomPill:
		if list {
			d.withRooms(func(rv *roomsView) { rv.list = false })
			return
		}
		d.roomMenu()
	case roomPrev, roomNext:
		step := 1
		if z.part == roomPrev {
			step = -1
		}
		d.withRooms(func(rv *roomsView) { rv.turnBig(step, s.bigN, time.Now()) })
	case roomMode, roomBig, roomSmall:
		// Only a tile's own tap is done. The cards layout's fallbacks for a tile with none are left out:
		// a thermostat's steps its temperature by the third of the tile tapped, for the − and + drawn
		// there, which the room does not draw.
		t := z.tile
		if t.Tap == nil {
			return
		}
		slog.Info("dashboard rooms tap", "entity", t.Entity)
		d.tileTap(&dashTile{r: z.r, action: t.Tap, adjust: t.Adjust, entity: t.Entity, name: t.Name}, x)
	}
}

// withRooms changes which room is up, and how, under d.mu, and draws the change.
func (d *Display) withRooms(f func(rv *roomsView)) {
	d.mu.Lock()
	f(&d.rooms)
	d.mu.Unlock()
	d.wake()
}
