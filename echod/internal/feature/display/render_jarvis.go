//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"math"
)

// jarvisTurn draws the whole turn page in the Jarvis style (turn_jarvis.go): the ring in the middle of
// the page under a heads-up display's header that says what it is doing, with no words of the turn's,
// as an add-on's look that asks for none is drawn (packTurn2). A request that failed still says why, in
// one line under the ring, as every turn screen does (turn_failed.go).
func (r *renderer) jarvisTurn(s scene) {
	ground := turnGround(s)
	fillCanvas(r.dst, ground)
	top, bottom := r.s(headerH)+r.s(8), r.h-r.s(14)
	line := failedLine(s.failed)
	if line != "" {
		bottom -= r.s(72)
	}
	// The ring's scale is a share of the screen's height (jarvisBandOf of the band), so it is the same
	// size whether or not a line goes under it.
	high := min(r.h*jarvisTurnPct/100, bottom-top)
	// In the middle of the screen, unless a line has to go under it.
	mid := r.h / 2
	if line != "" {
		mid = (top + bottom) / 2
	}
	band := image.Rect(r.s(40), mid-high/2, r.w-r.s(40), mid-high/2+high)
	drawJarvis(r.dst, band, s.eq, s.failed != "", s.now, ground)
	r.jarvisBar(s, ground)
	if line == "" {
		return
	}
	// In the accent by day, as the reason's line is under the other pictures (eqWords); the night's own
	// red at night.
	c := amber
	if s.eq.night {
		c = color.RGBA{255, 90, 70, 255}
	}
	r.text(r.body, line, (r.w-r.width(r.body, line))/2, r.h-r.s(14)-r.s(24), c)
}

// jarvisTurnPct is the band the ring is drawn in, as a share of the screen's height: the ring itself
// reaches jarvisBandOf times jarvisReach of it either side of the middle.
const jarvisTurnPct = 58

// jarvisBar is the page's header during a turn, as a heads-up display has one: the name small on the
// left and what the ring is doing on the right (jarvisWord), in spaced capitals, over a thin rule with
// brackets at its ends, a mark every so often, and a brighter stretch under each. A lamp before the word
// blinks while it listens and is steady after.
func (r *renderer) jarvisBar(s scene, ground color.RGBA) {
	name, word, rule, glows := jarvisInks(s.eq.night, ground)
	face, sp := jarvisFace(r.s(17)), r.s(3)
	x0, x1 := r.margin, r.w-r.margin
	base, y := r.s(27), r.s(38)
	pad := r.s(12)
	r.textSpaced(face, jarvisName, x0+pad, base, name, sp)
	nameW := r.widthSpaced(face, jarvisName, sp)
	said := jarvisWord(s.eq.phase, s.failed != "", s.now)
	wordW := r.widthSpaced(face, said, sp)
	r.textSpaced(face, said, x1-pad-wordW, base, word, sp)
	// The lamp: a small square before the word.
	lamp := 1.0
	if s.eq.phase == "listening" {
		lamp = 0.55 + 0.45*math.Sin(float64(s.now.UnixMilli())/160)
	}
	sq := max(r.s(6), 3)
	lx, ly := x1-pad-wordW-r.s(10)-sq, base-r.s(6)-sq/2 // beside the capitals' middle
	for yy := ly; yy < ly+sq; yy++ {
		for xx := lx; xx < lx+sq; xx++ {
			jarvisPutLine(r.dst, xx, yy, lamp, word, glows)
		}
	}
	// The rule, its brackets and marks, brighter under the name and the word.
	quiet, bright := 0.3, 0.75
	if !glows {
		quiet, bright = 0.35, 0.8
	}
	for x := x0; x <= x1; x++ {
		a := quiet
		if (x >= x0 && x <= x0+nameW+2*pad) || (x >= x1-wordW-2*pad-r.s(16)-sq && x <= x1) {
			a = bright
		}
		jarvisPutLine(r.dst, x, y, a, rule, glows)
	}
	end := r.s(10)
	for _, x := range []int{x0, x1} {
		for yy := y - end; yy < y; yy++ {
			jarvisPutLine(r.dst, x, yy, bright, rule, glows)
		}
	}
	step, mark := max(r.s(24), 6), max(r.s(4), 2)
	for x := x0 + nameW + 2*pad + step; x < x1-wordW-2*pad-r.s(16)-sq-step/2; x += step {
		for yy := y + 1; yy <= y+mark; yy++ {
			jarvisPutLine(r.dst, x, yy, quiet, rule, glows)
		}
	}
}
