//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"

	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
)

// The night clock: the time alone on black, in one of three looks - the ordinary clock face in dim
// red, an LED clock's seven red segments, or a flip clock's charcoal cards and off-white digits. The
// colors and brightness table are the Spot's too (night_light.go).

// redClockFace is whether the frame is the red night clock (redClockPage): the night's glow with
// nothing over it that has to be seen. Its red is the point, so a skin's filter is off for it
// (unskinned).
func (s scene) redClockFace() bool {
	return s.redClock && s.phase == "idle" && s.call.Phase == phone.Idle && !s.pin.open && !s.setupAsking && !s.showVideoAsk &&
		!s.showWifi && !s.bt.Pairing && !s.showCamera && !s.showAnnouncement && !s.showReminder && !s.showCast &&
		!(s.showDash && s.dashAsked) && (s.portal == nil || s.portal.page == portalNotice)
}

// redClockPage is the night as a clock alone.
func (r *renderer) redClockPage(s scene) {
	ink := nightClockInk(s.redBrightness)
	r.oneTint = true
	defer func() {
		// While an add-on is receiving room audio on the red night clock, draw a small listening
		// mark in the night clock's own dim red so it stays visible without lighting a dark room.
		if s.addonMicShown() {
			r.drawAddonListeningMark(r.w/2, r.s(18), r.s(14), ink.lit)
		}
		r.oneTint = false
	}()
	fillCanvas(r.dst, color.Black)
	if s.ring.any() {
		r.nightRingingPage(s)
		return
	}
	r.ink = ink
	// With Night clock shows Next up and notifications, the clock keeps clear of the foot when there is
	// something along it (render_night_info.go); with nothing, or the setting off, it is as it was.
	area := r.dst.Rect
	if reserve := r.nightInfoReserve(s); reserve > 0 {
		area.Max.Y -= reserve
	}
	// With Night clock shows the next alarm, its line takes a band under the time and above that foot
	// (night_alarm.go), and the clock keeps clear of it the same way.
	var alarmBand image.Rectangle
	alarmLine := nightAlarmLine(s)
	if alarmLine != "" {
		alarmBand = image.Rect(0, area.Max.Y-r.nightAlarmBand(), r.w, area.Max.Y)
		area.Max.Y = alarmBand.Min.Y
	}
	shrunk := area != r.dst.Rect
	// The night clock wanders a few pixels as the day clocks do (clock_drift.go), against the panel
	// keeping a shadow of digits that would otherwise stand in one place all night (#1065).
	drift := r.clockDrift(s.now)
	switch s.redStyle {
	case nightStyleLED:
		box := r.dst.Rect
		if shrunk {
			box = nightInfoBox(area, r.w, min(r.h*52/100, area.Dy()*92/100))
		}
		r.ledClock(s.now, box.Add(drift), r.ampm)
	case nightStyleFlip:
		box := r.dst.Rect
		if shrunk {
			box = nightInfoBox(area, r.w, min(r.h*90/100, area.Dy()*95/100))
		}
		r.flipClock(s.now, box.Add(drift))
	default:
		r.plainRedClock(s.now, (area.Min.Y+area.Max.Y)/2, drift)
	}
	r.nightAlarmOver(s, alarmLine, alarmBand)
	r.nightInfoOver(s)
	r.addonCard(s)
}

// nightRingingPage is an alarm or a timer ringing over the night clock (#646): the ringing page, with
// its Stop and Snooze buttons where the day's are, so a tap does there what it does by day. It is
// drawn on black and then taken to the night red's tone, so nothing on it is brighter than the night
// clock was and the room stays dark.
func (r *renderer) nightRingingPage(s scene) {
	r.ringingPage(s)
	nightToneOnto(r.dst, r.dst, r.dst.Rect)
}

// plainRedClock is the time in dim red, centered top to bottom on cy, moved by drift.
func (r *renderer) plainRedClock(now time.Time, cy int, drift image.Point) {
	hour, ampm := clockHM(now), clockSuffix(now)
	hw, aw := r.width(r.clock, hour), r.width(r.ampm, ampm)
	gap := r.s(18)
	if ampm == "" {
		gap = 0
	}
	x := (r.w-hw-gap-aw)/2 + drift.X
	base := cy + r.digitHeight()/2 + drift.Y // the digits centered top to bottom
	r.text(r.clock, hour, x, base, r.ink.lit)
	r.text(r.ampm, ampm, x+hw+gap, base, r.ink.lit)
}

// clockDigits is the time as four digit places, hours then minutes; a 12-hour clock leaves the first
// place empty (-1) before ten, as an LED or a flip clock does.
func clockDigits(now time.Time) [4]int {
	hm := strings.SplitN(clockHM(now), ":", 2)
	h := hm[0]
	if len(h) == 1 {
		h = " " + h
	}
	d := [4]int{-1, int(h[1] - '0'), int(hm[1][0] - '0'), int(hm[1][1] - '0')}
	if h[0] != ' ' {
		d[0] = int(h[0] - '0')
	}
	return d
}

// segments are the seven segments each digit lights: a top, b top right, c bottom right, d bottom,
// e bottom left, f top left, g middle.
var segments = [10]string{"abcdef", "bc", "abdeg", "abcdg", "bcfg", "acdfg", "acdefg", "abc", "abcdefg", "abcdfg"}

// ledClock draws the time as seven-segment digits in box, the unlit segments faintly behind, with the
// AM/PM in ampmFace; it returns where the digits went.
func (r *renderer) ledClock(now time.Time, box image.Rectangle, ampmFace font.Face) image.Rectangle {
	ampm := clockSuffix(now)
	h := box.Dy() * 52 / 100
	if box.Size() != r.dst.Rect.Size() { // the night clock's box is the screen, moved only by its drift (#1065)
		h = box.Dy() // a day style's box is the digits' own height
	}
	w := h * 54 / 100
	t := h * 12 / 100
	space := w * 30 / 100 // between digits
	colon := t * 3        // the colon's width
	aw := 0
	if ampm != "" {
		aw = r.width(ampmFace, ampm) + space
	}
	total := 4*w + 3*space + colon + aw
	if limit := box.Dx() * 90 / 100; total > limit {
		// A narrower screen: everything shrinks together.
		scale := float64(limit-aw) / float64(total-aw)
		h, w, t = int(float64(h)*scale), int(float64(w)*scale), int(float64(t)*scale)
		space, colon = int(float64(space)*scale), t*3
		total = 4*w + 3*space + colon + aw
	}
	x := box.Min.X + (box.Dx()-total)/2
	top := box.Min.Y + (box.Dy()-h)/2
	left := x
	for i, dg := range clockDigits(now) {
		r.segmentDigit(x, top, w, h, t, dg)
		x += w + space
		if i == 1 {
			// The colon between hours and minutes.
			cx := x - space + (colon+space)/2 - t/2
			r.fillRect(image.Rect(cx, top+h*30/100, cx+t, top+h*30/100+t), r.ink.lit)
			r.fillRect(image.Rect(cx, top+h*62/100, cx+t, top+h*62/100+t), r.ink.lit)
			x += colon
		}
	}
	if ampm != "" {
		r.text(ampmFace, ampm, x, top+h, r.ink.lit)
	}
	return image.Rect(left, top, x, top+h)
}

// segmentDigit draws one digit's seven segments at (x, top), w by h, each t thick: those the digit
// lights in red, the others as ghosts. A digit of -1 is all ghosts.
func (r *renderer) segmentDigit(x, top, w, h, t, digit int) {
	lit := ""
	if digit >= 0 && digit <= 9 {
		lit = segments[digit]
	}
	// Each segment runs between the corner points where the segments' centerlines cross, stopping short
	// of them by g, so a clear gap stands at every corner, as on an old LED clock.
	g := max(t*3/10, 2)
	mid := top + h/2
	left, right := x+t/2, x+w-t/2
	upper, lower := top+t/2, top+h-t/2
	type seg struct {
		name           byte
		x0, y0, x1, y1 int // the segment's centerline
	}
	for _, s := range []seg{
		{'a', left + g, upper, right - g, upper},
		{'d', left + g, lower, right - g, lower},
		{'g', left + g, mid, right - g, mid},
		{'f', left, upper + g, left, mid - g},
		{'b', right, upper + g, right, mid - g},
		{'e', left, mid + g, left, lower - g},
		{'c', right, mid + g, right, lower - g},
	} {
		c := r.ink.ghost
		if strings.IndexByte(lit, s.name) >= 0 {
			c = r.ink.lit
		}
		r.hexSegment(s.x0, s.y0, s.x1, s.y1, t, c)
	}
}

// hexSegment fills a segment with pointed ends along a horizontal or vertical centerline.
func (r *renderer) hexSegment(x0, y0, x1, y1, t int, c color.Color) {
	k := t / 2
	var box image.Rectangle
	if y0 == y1 {
		box = image.Rect(x0, y0-k, x1, y0+k)
	} else {
		box = image.Rect(x0-k, y0, x0+k, y1)
	}
	r.fillShape(box, c, func(z *vector.Rasterizer, w, h float32) {
		if y0 == y1 { // horizontal: pointed at the left and right ends
			z.MoveTo(0, h/2)
			z.LineTo(h/2, 0)
			z.LineTo(w-h/2, 0)
			z.LineTo(w, h/2)
			z.LineTo(w-h/2, h)
			z.LineTo(h/2, h)
		} else { // vertical: pointed at the top and bottom
			z.MoveTo(w/2, 0)
			z.LineTo(w, w/2)
			z.LineTo(w, h-w/2)
			z.LineTo(w/2, h)
			z.LineTo(0, h-w/2)
			z.LineTo(0, w/2)
		}
	})
}

// flipClock draws the time as a flip clock does, across box: a card for each digit, the
// hours and the minutes apart, and on a 12-hour clock a smaller card for AM or PM at the end. A 12-hour
// clock leaves the first card blank before ten. A card whose figure has just changed flips to it: the
// old top leaf folds down over the split, and its back comes down with the new figure's lower half.
func (r *renderer) flipClock(now time.Time, box image.Rectangle) {
	digits := clockDigits(now)
	ampm := clockSuffix(now)
	var texts [5]string
	for i, dg := range digits {
		if dg >= 0 {
			texts[i] = string(rune('0' + dg))
		}
	}
	texts[4] = ampm
	r.flip.update(texts, now)

	gap, apart := r.s(14), r.s(44) // between the cards of a pair, and between the pairs
	avail := box.Dx() * 94 / 100
	// Card widths: four digits, and on a 12-hour clock the smaller, skinnier AM/PM card.
	units, gaps := 4.0, 2*gap+apart
	if ampm != "" {
		units, gaps = 4.62, 2*gap+2*apart
	}
	w := int(float64(avail-gaps) / units)
	// As tall as the screen allows, up to about twice as tall as wide: taller than that, the figures
	// stop looking like a flip clock's and start looking stretched.
	h := min(w*21/10, box.Dy()*90/100)
	if box.Size() != r.dst.Rect.Size() { // the night clock's box is the screen, moved only by its drift (#1065)
		h = min(w*21/10, box.Dy()) // a day style's box is the cards' own height
	}
	x := box.Min.X + (box.Dx()-(int(units*float64(w))+gaps))/2
	top := box.Min.Y + (box.Dy()-h)/2
	for i := range digits {
		r.flipCard(image.Rect(x, top, x+w, top+h), i, 12, now)
		x += w
		switch i {
		case 1:
			// The colon between the hours and the minutes: two dots in the gap, in the figures' ink,
			// at a third and two thirds of the cards' height.
			d := max(apart*42/100, 4)
			cx := x + apart/2
			for _, at := range []int{top + h*36/100, top + h*64/100} {
				r.roundRect(image.Rect(cx-d/2, at-d/2, cx-d/2+d, at-d/2+d), d/3, r.ink.figure)
			}
			x += apart
		case 0, 2:
			x += gap
		}
	}
	if ampm != "" {
		// Smaller: three fifths the width of a digit card and a little over half its height, on the
		// same split line.
		aw, ah := w*62/100, h*56/100
		at := top + (h-ah)/2
		x += apart
		r.flipCard(image.Rect(x, at, x+aw, at+ah), 4, 30, now) // the letters shorter, so not pinched
	}
}

// flipFor is how long a card takes to flip.
const flipFor = 560 * time.Millisecond

// flipState is what each of the five cards shows, and the flip under way on those that just changed.
type flipState struct {
	shown, from [5]string
	at          time.Time // when the cards last changed
	drawn       time.Time // when the flip clock was last drawn
}

// update takes the cards' new texts. A card that changed flips from what it showed, unless the flip
// clock has not been on the screen a moment ago: coming back to it, the cards are simply as they are.
func (f *flipState) update(texts [5]string, now time.Time) {
	fresh := f.drawn.IsZero() || now.Sub(f.drawn) > 3*time.Second
	f.drawn = now
	if texts == f.shown {
		return
	}
	if fresh {
		f.shown, f.from, f.at = texts, texts, time.Time{}
		return
	}
	f.from, f.shown, f.at = f.shown, texts, now
}

// busy is whether a card is flipping, and the clock wants frames quickly.
func (f *flipState) busy(now time.Time) bool {
	return !f.at.IsZero() && now.Sub(f.at) < flipFor && now.Sub(f.drawn) < time.Second
}

// flipBusy is whether the flip clock is in the middle of a flip.
func (r *renderer) flipBusy(now time.Time) bool { return r.flip.busy(now) }

// flipCard draws card i: settled, or part way through its flip.
func (r *renderer) flipCard(card image.Rectangle, i, inset int, now time.Time) {
	shown, from := r.flip.shown[i], r.flip.from[i]
	p := 1.0
	if !r.flip.at.IsZero() {
		p = min(float64(now.Sub(r.flip.at))/float64(flipFor), 1)
	}
	if from == shown || p >= 1 {
		face := r.flipFaceKept(card, shown, inset)
		draw.Draw(r.dst, card, face, face.Rect.Min, draw.Over)
	} else {
		r.flipTurning(card, from, shown, inset, p)
	}
	hinges := r.flipKept(card, "\x00hinges", 0, func(card image.Rectangle) {
		mid := card.Min.Y + card.Dy()/2
		r.fillRect(image.Rect(card.Min.X, mid-r.s(2), card.Max.X, mid+r.s(2)), r.ink.split)
		hw, hh := r.s(6), card.Dy()/9
		r.roundRect(image.Rect(card.Min.X-hw, mid-hh/2, card.Min.X+r.s(2), mid+hh/2), r.s(3), r.ink.hinge)
		r.roundRect(image.Rect(card.Max.X-r.s(2), mid-hh/2, card.Max.X+hw, mid+hh/2), r.s(3), r.ink.hinge)
	})
	hw := r.s(6)
	draw.Draw(r.dst, card.Inset(-hw), hinges, hinges.Rect.Min, draw.Over)
}

// flipKey is one picture of a flip clock's kept between frames (flipKept): a card's face with its text,
// or the split and hinges over it, at its size, in the ink and the clock face's figures it was drawn in.
type flipKey struct {
	text     string
	w, h     int
	inset    int
	ink      clockInk
	face     font.Face
	hingeOut int
}

// flipKeepMost is how many kept pictures the flip clock holds: every figure, a blank, AM and PM and the
// hinges, at two card sizes. Past it, they are all drawn afresh as they are next needed.
const flipKeepMost = 32

// flipKept is paint's picture of a card the size of card, drawn once on a clear ground and kept: a
// minute's cards stand still, and a flip draws the same two faces thirty times a second, so the
// figures are rasterized and stretched, and the rounded leaves filled, only when a card shows
// something new, not on every frame. The picture is a little wider than card, by the hinges, and is
// placed with its middle on the card's (draw it at card.Inset(-hinge width)).
func (r *renderer) flipKept(card image.Rectangle, text string, inset int, paint func(card image.Rectangle)) *image.RGBA {
	out := r.s(6)
	k := flipKey{text, card.Dx(), card.Dy(), inset, r.ink, r.clock, out}
	if img, ok := r.flipPics[k]; ok {
		return img
	}
	if r.flipPics == nil || len(r.flipPics) >= flipKeepMost {
		r.flipPics = map[flipKey]*image.RGBA{}
	}
	at := image.Rect(out, 0, out+card.Dx(), card.Dy())
	img := image.NewRGBA(at.Inset(-out))
	screen := r.dst
	r.dst = img
	paint(at)
	r.dst = screen
	r.flipPics[k] = img
	return img
}

// flipFaceKept is card's face showing text, kept (flipKept), exactly as wide as the card.
func (r *renderer) flipFaceKept(card image.Rectangle, text string, inset int) *image.RGBA {
	img := r.flipKept(card, text, inset, func(card image.Rectangle) { r.flipFace(card, text, inset) })
	return img.SubImage(img.Rect.Inset(r.s(6))).(*image.RGBA)
}

// flipFace draws a card's two leaves and text on them, set in from the top and bottom by inset percent
// of its height. Empty text is a blank card.
func (r *renderer) flipFace(card image.Rectangle, text string, inset int) {
	mid := card.Min.Y + card.Dy()/2
	k := card.Dx() / 9
	// The lower leaf, then the upper over it; each is rounded all round, which leaves the small
	// notches at the split that a real card has.
	r.roundRect(card, k, r.ink.cardLower)
	r.roundRect(image.Rect(card.Min.X, card.Min.Y, card.Max.X, mid), k, r.ink.cardTop)
	if text != "" {
		in := card.Dy() * inset / 100
		r.flipDigits(text, image.Rect(card.Min.X, card.Min.Y+in, card.Max.X, card.Max.Y-in))
	}
}

// flipTurning draws a card p of the way through flipping from one text to the next. Behind the moving
// leaf, the new text's top is already there above the split and the old text's bottom still below it.
// In the first half the old top leaf folds down toward the split, darkening as it turns away; in the
// second its back, which carries the new text's lower half, comes down over the old bottom.
func (r *renderer) flipTurning(card image.Rectangle, from, to string, inset int, p float64) {
	// The two faces are kept (flipKept), on a clear ground, so what is behind the card shows at their
	// corners as it does on a card standing still. In them a card's top half is from 0 to half its
	// height, wherever the card is on the screen.
	old, next := r.flipFaceKept(card, from, inset), r.flipFaceKept(card, to, inset)
	half := card.Dy() / 2
	mid := card.Min.Y + half
	upper := image.Rect(card.Min.X, card.Min.Y, card.Max.X, mid)
	lower := image.Rect(card.Min.X, mid, card.Max.X, card.Max.Y)
	top := image.Rect(old.Rect.Min.X, 0, old.Rect.Max.X, half)
	bottom := image.Rect(old.Rect.Min.X, half, old.Rect.Max.X, card.Dy())
	draw.Draw(r.dst, upper, next, top.Min, draw.Over)
	draw.Draw(r.dst, lower, old, bottom.Min, draw.Over)
	// The moving leaf is squeezed with the approximate scaler: it is in motion and shaded, and the
	// exact one takes a buffer the size of the leaf on every frame.
	if p < 0.5 {
		fold := math.Cos(p * math.Pi) // 1 standing up, 0 edge on
		leaf := image.Rect(upper.Min.X, mid-int(fold*float64(upper.Dy())), upper.Max.X, mid)
		if !leaf.Empty() {
			xdraw.ApproxBiLinear.Scale(r.dst, leaf, old, top, xdraw.Over, nil)
			r.shade(leaf, 1-fold)
		}
		return
	}
	fold := -math.Cos(p * math.Pi) // 0 edge on, 1 lying flat on the lower leaf
	leaf := image.Rect(lower.Min.X, mid, lower.Max.X, mid+int(fold*float64(lower.Dy())))
	if !leaf.Empty() {
		xdraw.ApproxBiLinear.Scale(r.dst, leaf, next, bottom, xdraw.Over, nil)
		r.shade(leaf, 1-fold)
	}
}

// shade darkens b by a fraction up to three quarters: a leaf turned away from the light.
func (r *renderer) shade(b image.Rectangle, by float64) {
	a := uint8(math.Round(min(max(by, 0), 1) * 190))
	washOver(r.dst, b, color.RGBA{0, 0, 0, a})
}

// flipDigits draws s in box the way flip-clock figures look: each character in its own equal share of
// the box, the clock face's bold figures stretched tall and narrow to fill the box's height. Zero is
// the face's round capital O, stretched to the oval a flip clock has, since the face's own zero
// carries a slash.
func (r *renderer) flipDigits(s string, box image.Rectangle) {
	n := len(s)
	slot := box.Dx() * 84 / 100 / n
	x := box.Min.X + (box.Dx()-slot*n)/2
	for _, c := range s {
		if c == '0' {
			c = 'O'
		}
		r.flipGlyph(c, image.Rect(x, box.Min.Y, x+slot, box.Max.Y))
		x += slot
	}
}

// flipGlyph draws one figure stretched into box, centered across it.
func (r *renderer) flipGlyph(c rune, box image.Rectangle) {
	b, _ := font.BoundString(r.clock, string(c))
	gw, gh := (b.Max.X - b.Min.X).Ceil(), (b.Max.Y - b.Min.Y).Ceil()
	if gw <= 0 || gh <= 0 {
		return
	}
	glyph := image.NewRGBA(image.Rect(0, 0, gw, gh))
	(&font.Drawer{Dst: glyph, Src: image.NewUniform(r.ink.figure), Face: r.clock,
		Dot: fixed.Point26_6{X: -b.Min.X, Y: -b.Min.Y}}).DrawString(string(c))
	h := box.Dy()
	w := min(gw*h/gh*72/100, box.Dx()*92/100) // tall and narrow, as a flip clock's figures are
	if c == '1' {
		w = min(w, box.Dx()*50/100) // a one keeps its own slimness
	}
	x := box.Min.X + (box.Dx()-w)/2
	xdraw.BiLinear.Scale(r.dst, image.Rect(x, box.Min.Y, x+w, box.Max.Y), glyph, glyph.Bounds(), xdraw.Over, nil)
}

// digitHeight is how tall the clock face's digits stand above the baseline.
func (r *renderer) digitHeight() int {
	if b, _, ok := r.clock.GlyphBounds('8'); ok {
		return (-b.Min.Y).Ceil()
	}
	return r.clock.Metrics().Ascent.Ceil() * 7 / 10
}

func (r *renderer) fillRect(b image.Rectangle, c color.Color) {
	if r.over.record {
		return // readable.go's first pass only notes where the words go; nothing reads its canvas
	}
	washOver(r.dst, b, c)
}

// roundRect fills b with its corners rounded to radius k. Only the bands of k rows at the top and the
// foot, where the corners curve, go through the rasterizer; the rows between are washed (washOver). The
// rasterizer's Over at full cover is the same arithmetic as the wash's table, so those rows come out the
// same, at a fraction of the cost: a see-through panel over most of a 1920x1080 screen, rasterized
// whole every second, was over 40% of a Skylight's daemon on the Weather clock style.
func (r *renderer) roundRect(b image.Rectangle, k int, c color.Color) {
	if r.over.record {
		return // as fillRect
	}
	if k > 0 && 2*k < b.Dy() && 2*k <= b.Dx() {
		q := float32(k)
		top := image.Rect(b.Min.X, b.Min.Y, b.Max.X, b.Min.Y+k)
		r.fillShape(top, c, func(z *vector.Rasterizer, w, h float32) {
			z.MoveTo(0, q)
			z.QuadTo(0, 0, q, 0)
			z.LineTo(w-q, 0)
			z.QuadTo(w, 0, w, q)
		})
		washOver(r.dst, image.Rect(b.Min.X, b.Min.Y+k, b.Max.X, b.Max.Y-k), c)
		foot := image.Rect(b.Min.X, b.Max.Y-k, b.Max.X, b.Max.Y)
		r.fillShape(foot, c, func(z *vector.Rasterizer, w, h float32) {
			z.MoveTo(0, 0)
			z.LineTo(w, 0)
			z.QuadTo(w, q, w-q, q)
			z.LineTo(q, q)
			z.QuadTo(0, q, 0, 0)
		})
		return
	}
	r.fillShape(b, c, func(z *vector.Rasterizer, w, h float32) {
		q := float32(k)
		z.MoveTo(q, 0)
		z.LineTo(w-q, 0)
		z.QuadTo(w, 0, w, q)
		z.LineTo(w, h-q)
		z.QuadTo(w, h, w-q, h)
		z.LineTo(q, h)
		z.QuadTo(0, h, 0, h-q)
		z.LineTo(0, q)
		z.QuadTo(0, 0, q, 0)
	})
}

// fillShape fills the path drawn by path, in coordinates within box (w by h), in c, antialiased. The
// rasterizer is only as big as the box.
func (r *renderer) fillShape(box image.Rectangle, c color.Color, path func(z *vector.Rasterizer, w, h float32)) {
	if box.Empty() || r.over.record {
		return
	}
	z := vector.NewRasterizer(box.Dx(), box.Dy())
	path(z, float32(box.Dx()), float32(box.Dy()))
	z.ClosePath()
	if box.In(r.dst.Bounds()) {
		z.Draw(r.dst, box, image.NewUniform(c), image.Point{})
		return
	}
	// Partly off the canvas: the rasterizer writes where it is told, past the canvas's edge, so the
	// shape goes through a mask and only its part on the canvas is laid down. Large words pushed a
	// month's "+2 more" under the panel's foot, and this panicked.
	mask := image.NewAlpha(image.Rect(0, 0, box.Dx(), box.Dy()))
	z.Draw(mask, mask.Bounds(), image.Opaque, image.Point{})
	on := box.Intersect(r.dst.Bounds())
	draw.DrawMask(r.dst, on, image.NewUniform(c), image.Point{}, mask, on.Min.Sub(box.Min), draw.Over)
}
