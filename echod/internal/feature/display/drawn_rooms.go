//go:build !dot

package display

import (
	"fmt"
	"image"
	"image/color"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/mdi"
	"golang.org/x/image/font"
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

// roomSlideFor is how long a slide takes: long enough to say which way the row went, short enough not
// to hold up the next swipe. roomSlideFrame is the loop's pace while one runs.
const (
	roomSlideFor   = 220 * time.Millisecond
	roomSlideFrame = 20 * time.Millisecond
)

// progress is how far the slide has come at now: shift, from dir (just begun) to 0 (in place), as a
// fraction of the distance it slides; and fade, from 0 to 1, how much of its color it has yet.
func (s roomSlide) progress(now time.Time) (shift, fade float64) {
	if s.dir == 0 {
		return 0, 1
	}
	t := float64(now.Sub(s.at)) / float64(roomSlideFor)
	if t >= 1 || t < 0 {
		return 0, 1
	}
	e := 1 - (1-t)*(1-t)*(1-t) // quick, then settling
	return float64(s.dir) * (1 - e), 0.25 + 0.75*e
}

// sliding is whether either row is still sliding at now, for the loop to keep drawing it.
func (rv roomsView) sliding(now time.Time) bool {
	for _, s := range []roomSlide{rv.bigSlide, rv.pageSlide} {
		if s.dir != 0 && now.Sub(s.at) < roomSlideFor {
			return true
		}
	}
	return false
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

// roomLightsOn is how many of a room's lights are on, each counted once: for the list of rooms.
func roomLightsOn(r dashboard.Room) int {
	seen := map[string]bool{}
	n := 0
	for _, t := range append(append([]dashboard.Tile{}, r.Big...), r.Small...) {
		if strings.HasPrefix(t.Entity, "light.") && !seen[t.Entity] {
			seen[t.Entity] = true
			if t.On {
				n++
			}
		}
	}
	return n
}

// roomPage draws the room rv shows of v on the circle at cx, cy of radius rad, as it is at now (a row
// sliding into place).
func (r *paint) roomPage(v dashboard.Drawn, rv roomsView, adj dashAdjusting, cx, cy, rad int, now time.Time) {
	pal := r.palette(v.Theme)
	k := float64(rad) / 240
	px := func(n float64) int { return int(math.Round(n * k)) }
	at := func(x, y float64) image.Point { return image.Pt(cx+px(x-240), cy+px(y-240)) }
	shown := roomShown{up: true, cx: cx, cy: cy, rad: rad}
	for _, room := range v.Rooms {
		shown.names = append(shown.names, room.Name)
	}

	i := roomCurrent(v.Rooms, rv)
	room := v.Rooms[i]
	pal.bg = roomGround(pal, room.Background)
	fillCanvas(r.dst, pal.bg)
	shown.bigN = len(room.Big)
	var big *dashboard.Tile
	if n := len(room.Big); n > 0 {
		t := room.Big[min(max(rv.big, 0), n-1)]
		big = &t
		shown.big = big
	}

	// The rim: the big tile's level, or nothing lit for one without a level. While a finger turns it,
	// the tile says the level under the finger.
	lit, thumb := 0, -1
	if big != nil && big.Adjust != nil {
		a := big.Adjust
		val := a.Value
		if adj.entity == a.Entity {
			val = adj.value
			big.Value = a.Label(val)
		} else if a.Kind == "brightness" && !big.On {
			val = a.Min
		}
		frac := 0.0
		if a.Max > a.Min {
			frac = min(max((val-a.Min)/(a.Max-a.Min), 0), 1)
		}
		lit = int(math.Round(frac * roomRimSegments))
		thumb = max(lit-1, 0)
	}
	unlit := lerp(pal.bg, pal.text, 0.13)
	r.roomRim(cx, cy, k, lit, thumb, pal.active, lerp(pal.active, pal.text, 0.6), unlit)

	// The name, with a chevron when there are rooms to go to.
	chev := px(24)
	if len(v.Rooms) < 2 {
		chev = 0
	}
	title, name := r.roomTitleFit(room.Name, k, chev)
	nw := r.width(title, name)
	tx := cx - (nw+chev)/2
	base := at(0, 112).Y
	r.text(title, name, tx, base, pal.accent)
	if chev > 0 {
		r.roomIcon("chevron-down", image.Pt(tx+nw+chev/2+px(4), base-px(14)), px(24), pal.sub)
		shown.zones = append(shown.zones, roomZone{part: roomTitle,
			r: image.Rect(tx-px(16), base-px(50), tx+nw+chev+px(20), base+px(12))})
	}

	// The sensor line: as many as fit whole across the circle there.
	r.roomSensors(room.Sensors, cx, at(0, 155).Y, k, pal)

	// The mode buttons.
	modes := room.Modes
	if len(modes) > 4 {
		modes = modes[:4]
	}
	step := px(64)
	mx := cx - (len(modes)-1)*step/2
	my := at(0, 200).Y
	for j, m := range modes {
		c := image.Pt(mx+j*step, my)
		fill, ink := lerp(pal.bg, pal.text, 0.16), pal.sub
		if m.On {
			fill, ink = pal.active, pal.bg
		}
		r.roomDisc(c, px(27), fill)
		r.roomIcon(m.Icon, c, px(24), ink)
		shown.zones = append(shown.zones, roomZone{part: roomMode, r: image.Rect(c.X-px(30), c.Y-px(30), c.X+px(30), c.Y+px(30)), tile: m})
	}

	// The big tile: its round button, its name and what it is doing.
	if big != nil {
		textRoom := px(190)
		nameF, bn := r.shrunk(false, big.Name, textRoom, px(36), px(28))
		valF, bv := r.shrunk(false, big.Value, textRoom, px(22), px(18))
		textW := max(r.width(nameF, bn), r.width(valF, bv))
		disc := px(44)
		gw := 2*disc + px(16) + textW
		gx := cx - gw/2
		gy := at(0, 282).Y
		// Sliding in: drawn off to the side it came from and faded toward the page, its zone where it
		// will settle.
		shift, fade := rv.bigSlide.progress(now)
		dx := int(math.Round(shift * float64(px(56))))
		in := func(c color.RGBA) color.RGBA { return lerp(pal.bg, c, fade) }
		c := image.Pt(gx+disc+dx, gy)
		fill, ink := lerp(pal.bg, pal.text, 0.16), pal.sub
		if big.On {
			fill, ink = pal.active, pal.bg
		}
		r.roomDisc(c, disc, in(fill))
		r.roomIcon(big.Icon, c, px(40), in(ink))
		x := gx + 2*disc + px(16) + dx
		r.text(nameF, bn, x, gy+px(2), in(pal.text))
		r.text(valF, bv, x, gy+px(30), in(pal.sub))
		// The arrows' zones go before the tile's, as a tap takes the first zone it is in: a long name
		// widens the tile's over their inner edge.
		if len(room.Big) > 1 {
			for _, side := range []struct {
				part roomPart
				x    float64
				icon string
			}{{roomPrev, 76, "chevron-left"}, {roomNext, 404, "chevron-right"}} {
				p := at(side.x, 282)
				r.roomIcon(side.icon, p, px(26), lerp(pal.bg, pal.sub, 0.6))
				shown.zones = append(shown.zones, roomZone{part: side.part, r: image.Rect(p.X-px(28), p.Y-px(36), p.X+px(28), p.Y+px(36))})
			}
		}
		shown.zones = append(shown.zones, roomZone{part: roomBig, r: image.Rect(gx-px(8), gy-disc-px(6), gx+gw+px(8), gy+disc+px(6)), tile: *big})
	}

	// The small tiles, a page at a time.
	if n := len(room.Small); n > 0 {
		pages := (n + roomSmallPer - 1) / roomSmallPer
		shown.smallN = pages
		pg := min(max(rv.page, 0), pages-1)
		row := room.Small[pg*roomSmallPer : min(n, (pg+1)*roomSmallPer)]
		shift, fade := rv.pageSlide.progress(now)
		dx := int(math.Round(shift * float64(px(72))))
		in := func(c color.RGBA) color.RGBA { return lerp(pal.bg, c, fade) }
		for j, t := range row {
			c := at(152+float64(j)*88, 377)
			if len(row) < roomSmallPer {
				// A short page is centered.
				c.X = cx + (2*j-(len(row)-1))*px(88)/2
			}
			b := image.Rect(c.X-px(40), c.Y-px(33), c.X+px(40), c.Y+px(33))
			card := lerp(pal.bg, pal.text, 0.07)
			if t.On {
				card = lerp(card, pal.active, 0.18)
			}
			drawn := b.Add(image.Pt(dx, 0))
			r.roundFill(drawn, float64(px(14)), in(card), in(card))
			ink := pal.sub
			if t.On {
				ink = pal.active
			}
			r.roomIcon(t.Icon, image.Pt(c.X+dx, c.Y-px(11)), px(26), in(ink))
			label, words := r.shrunk(false, t.Name, px(76), px(14), px(12))
			r.text(label, words, c.X+dx-r.width(label, words)/2, c.Y+px(23), in(pal.sub))
			shown.zones = append(shown.zones, roomZone{part: roomSmall, r: b, tile: t})
		}
		if pages > 1 {
			dot := at(240, 426)
			for j := 0; j < pages; j++ {
				p := image.Pt(dot.X+(2*j-(pages-1))*px(12)/2, dot.Y)
				if j == pg {
					r.roomDisc(p, px(4), pal.accent)
				} else {
					r.roomDisc(p, px(3), lerp(pal.bg, pal.sub, 0.45))
				}
			}
		}
	}

	// The list of rooms, over the page.
	if rv.list && len(v.Rooms) > 1 {
		shown.zones = shown.zones[:0]
		shown.listN = r.roomList(v.Rooms, i, rv.listTop, cx, cy, k, pal, &shown.zones)
	}

	// The pill: the device's menu, or the list closed.
	pill := image.Rect(cx-px(52), at(0, 440).Y, cx+px(52), at(0, 472).Y)
	r.roundFill(pill, float64(pill.Dy())/2, pal.sub, pal.sub)
	icon := "chevron-up"
	if rv.list && len(v.Rooms) > 1 {
		icon = "close"
	}
	r.roomIcon(icon, image.Pt(pill.Min.X+pill.Dx()/2, pill.Min.Y+pill.Dy()/2), px(24), pal.bg)
	shown.zones = append(shown.zones, roomZone{part: roomPill, r: pill.Inset(-px(8))})

	r.setRooms(shown)
}

// roomGround is the page's ground for a room with background b: the section's color laid over the
// page's at its opacity, as Home Assistant lays it over the view. Whatever else the page draws is mixed
// from the ground, so the unlit dial and the cards follow it. It is the room's own choice, so it is
// drawn whatever skin is worn.
func roomGround(pal dashPal, b dashboard.RoomBackground) color.RGBA {
	if !b.Set {
		return pal.bg
	}
	c := pal.card
	switch {
	case b.Accent:
		c = pal.accent
	case b.Color.A != 0:
		c = b.Color
	}
	return lerp(pal.bg, c, b.Opacity)
}

// shrunk is the face to draw words in to fit room: the largest of from down to least, in steps of two
// pixels, that holds them whole, or at least with the words cut to fit. A long name is better a little
// smaller than missing its end, but not so small it cannot be read across the room.
func (r *paint) shrunk(bold bool, words string, room, from, least int) (font.Face, string) {
	for px := from; px > least; px -= 2 {
		if f := r.textFacePx(bold, px); r.width(f, words) <= room {
			return f, words
		}
	}
	f := r.textFacePx(bold, least)
	return f, r.fit(f, words, room)
}

// roomTitleFit is the face and words of a room's name, drawn on baseline 112 of the page with a chevron
// chev wide after it. The dial curves in over it from both sides, so what holds it is the width between
// the dial at the top of its letters: a smaller name is lower there, and has a little more room.
func (r *paint) roomTitleFit(name string, k float64, chev int) (font.Face, string) {
	const (
		baseline = 112
		clear    = 8.0 // between the words and the dial
		least    = 28
	)
	for size := 46.0; ; size -= 2 {
		up := 240 - baseline + 0.75*size // the middle of the page to the top of a capital
		half := math.Sqrt((roomRimIn-clear)*(roomRimIn-clear) - up*up)
		// The chevron is drawn 4 past its place (roomPage), which the name gives up on both sides.
		room := int((2*half-8)*k) - chev
		f := r.textFacePx(true, int(math.Round(size*k)))
		if r.width(f, name) <= room {
			return f, name
		}
		if size <= least {
			return f, r.fit(f, name, room)
		}
	}
}

// roomList draws the list of rooms over the page, room i lit, and says how many it showed.
func (r *paint) roomList(rooms []dashboard.Room, i, top, cx, cy int, k float64, pal dashPal, zones *[]roomZone) int {
	px := func(n float64) int { return int(math.Round(n * k)) }
	bg := color.RGBAModel.Convert(color.NRGBA{pal.bg.R, pal.bg.G, pal.bg.B, 230}).(color.RGBA)
	washOver(r.dst, r.dst.Rect, bg)
	head := r.textFacePx(false, px(18))
	heading := tr("dashboard_rooms_head")
	r.text(head, heading, cx-r.width(head, heading)/2, cy-px(148), pal.sub)
	n := min(len(rooms), roomListMax)
	top = min(max(top, 0), len(rooms)-n)
	nameF, boldF, countF := r.textFacePx(false, px(32)), r.textFacePx(true, px(32)), r.textFacePx(false, px(18))
	step := px(54)
	first := cy - n*step/2 + px(28)
	for j := 0; j < n; j++ {
		ri := top + j
		base := first + j*step
		row := image.Rect(cx-px(156), base-px(36), cx+px(156), base+px(12))
		face, ink := nameF, pal.text
		if ri == i {
			r.roundFill(row, float64(row.Dy())/2, lerp(pal.bg, pal.text, 0.14), lerp(pal.bg, pal.text, 0.14))
			face, ink = boldF, pal.accent
		}
		count := ""
		if on := roomLightsOn(rooms[ri]); on > 0 {
			count = fmt.Sprintf(tr("dashboard_rooms_on"), on)
		}
		cw := r.width(countF, count)
		words := r.fit(face, rooms[ri].Name, row.Dx()-px(56)-cw)
		r.text(face, words, row.Min.X+px(30), base, ink)
		if count != "" {
			r.text(countF, count, row.Max.X-px(28)-cw, base-px(2), pal.sub)
		}
		*zones = append(*zones, roomZone{part: roomListRow, r: row, index: ri})
	}
	return n
}

// roomSensors draws the sensor line centered at cx on baseline y: icon and words for each, as many as
// fit whole across the circle.
func (r *paint) roomSensors(sensors []dashboard.Tile, cx, y int, k float64, pal dashPal) {
	px := func(n float64) int { return int(math.Round(n * k)) }
	face := r.textFacePx(false, px(24))
	isz, gap, room := px(20), px(18), px(340)
	type item struct {
		icon, words string
		w           int
	}
	var items []item
	total := 0
	for _, s := range sensors {
		it := item{icon: s.Icon, words: s.Value}
		if it.icon != "" {
			it.w = isz + px(4)
		}
		it.w += r.width(face, it.words)
		if it.w == 0 {
			continue
		}
		add := it.w
		if len(items) > 0 {
			add += gap
		}
		if total+add > room {
			break
		}
		total += add
		items = append(items, it)
	}
	x := cx - total/2
	for _, it := range items {
		if it.icon != "" {
			r.roomIcon(it.icon, image.Pt(x+isz/2, y-px(9)), isz, pal.sub)
			x += isz + px(4)
		}
		r.text(face, it.words, x, y, pal.sub)
		x += r.width(face, it.words) + gap
	}
}

// roomIcon draws an icon centered on c, px tall.
func (r *paint) roomIcon(name string, c image.Point, size int, col color.RGBA) {
	face := iconFacePx(size)
	g, ok := mdi.Rune(name)
	if face == nil || !ok || name == "" {
		return
	}
	b, adv, ok := face.GlyphBounds(g)
	if !ok {
		return
	}
	midY := ((b.Min.Y + b.Max.Y) / 2).Round()
	r.text(face, string(g), c.X-adv.Round()/2, c.Y-midY, col)
}

// roomDisc fills a circle of radius rad at c.
func (r *paint) roomDisc(c image.Point, rad int, col color.RGBA) {
	r.roundFill(image.Rect(c.X-rad, c.Y-rad, c.X+rad, c.Y+rad), float64(rad), col, col)
}

// The rim's pixels: each pixel of its band once, with the segment it belongs to and how much of it
// the segment covers, worked out once for a circle and then only colored. Drawing thirty arcs, each
// walking the square round the circle with an angle a pixel, would cost the frame many times over.
type rimPixel struct {
	x, y  int16
	seg   int8
	cover uint8
}

type rimKey struct {
	cx, cy int
	k      float64
}

var rimTables sync.Map // rimKey → []rimPixel

// rimTable is the rim's pixels for a circle at cx, cy scaled by k.
func rimTable(cx, cy int, k float64) []rimPixel {
	key := rimKey{cx, cy, k}
	if t, ok := rimTables.Load(key); ok {
		return t.([]rimPixel)
	}
	in, out := roomRimIn*k, roomRimOut*k
	span := (roomRimTo - roomRimFrom) / roomRimSegments
	var t []rimPixel
	for y := int(float64(cy) - out - 1); y <= int(float64(cy)+out+1); y++ {
		dy := float64(y) + 0.5 - float64(cy)
		if math.Abs(dy) > out+1 {
			continue
		}
		// Only across the band: from the outer edge to the inner one, on both sides.
		xo := math.Sqrt(max((out+1)*(out+1)-dy*dy, 0))
		xi := math.Sqrt(max((in-1)*(in-1)-dy*dy, 0))
		for _, run := range [][2]float64{{-xo, -xi}, {xi, xo}} {
			for x := int(math.Floor(float64(cx) + run[0])); x <= int(math.Ceil(float64(cx)+run[1])); x++ {
				dx := float64(x) + 0.5 - float64(cx)
				d := math.Hypot(dx, dy)
				radial := min(d-in+0.5, out-d+0.5, 1)
				if radial <= 0 {
					continue
				}
				a := math.Atan2(dx, -dy) * 180 / math.Pi // clockwise from the top
				pos := (a - roomRimFrom) / span
				seg := int(math.Floor(pos))
				if seg < 0 || seg >= roomRimSegments {
					continue
				}
				// How far inside its segment the pixel is, along the rim, in pixels.
				from := roomRimFrom + float64(seg)*span + roomRimGap/2
				to := roomRimFrom + float64(seg+1)*span - roomRimGap/2
				edge := min(a-from, to-a) * math.Pi / 180 * d
				cover := min(radial, edge+0.5, 1)
				if cover <= 0 {
					continue
				}
				t = append(t, rimPixel{x: int16(x), y: int16(y), seg: int8(seg), cover: uint8(cover*255 + 0.5)})
			}
		}
	}
	rimTables.Store(key, t)
	return t
}

// roomRim draws the dial: segments up to lit in on, the one at thumb in thumbC, the rest in off.
func (r *paint) roomRim(cx, cy int, k float64, lit, thumb int, on, thumbC, off color.RGBA) {
	for _, p := range rimTable(cx, cy, k) {
		c := off
		switch {
		case int(p.seg) == thumb:
			c = thumbC
		case int(p.seg) < lit:
			c = on
		}
		r.blendAt(int(p.x), int(p.y), c, float64(p.cover)/255)
	}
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

// setRooms keeps where the page was drawn, for the touch goroutine: under zmu, as the tiles are.
func (r *paint) setRooms(s roomShown) {
	r.zmu.Lock()
	r.roomsAt = s
	if s.up {
		r.dashTiles, r.dashContent = nil, 0
	}
	r.zmu.Unlock()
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
	rim    bool // turning the dial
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
			f.value = a.Snap(a.Min + frac*(a.Max-a.Min))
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
			a := f.adjust
			f.value = a.Snap(a.Min + frac*(a.Max-a.Min))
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
