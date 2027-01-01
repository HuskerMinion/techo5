//go:build spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/mdi"
	"golang.org/x/image/font"
)

// The rooms page as it is drawn (drawn_rooms.go has its state and its touches): on the Spot only, whose
// round screen is the one that shows it.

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

	// The pill: the device's menu, unless it is turned off (#1286), or the list closed.
	list := rv.list && len(v.Rooms) > 1
	if list || dashboard.RoomsMenu() {
		pill := image.Rect(cx-px(52), at(0, 440).Y, cx+px(52), at(0, 472).Y)
		r.roundFill(pill, float64(pill.Dy())/2, pal.sub, pal.sub)
		icon := "chevron-up"
		if list {
			icon = "close"
		}
		r.roomIcon(icon, image.Pt(pill.Min.X+pill.Dx()/2, pill.Min.Y+pill.Dy()/2), px(24), pal.bg)
		shown.zones = append(shown.zones, roomZone{part: roomPill, r: pill.Inset(-px(8))})
	}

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

// setRooms keeps where the page was drawn, for the touch goroutine: under zmu, as the tiles are.
func (r *paint) setRooms(s roomShown) {
	r.zmu.Lock()
	r.roomsAt = s
	if s.up {
		r.dashTiles, r.dashContent = nil, 0
	}
	r.zmu.Unlock()
}
