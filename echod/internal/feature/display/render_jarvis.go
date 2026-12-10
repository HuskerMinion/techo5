//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
)

// jarvisTurn draws the whole turn page in the Jarvis style (turn_jarvis.go): the ring alone in the
// middle of the page, with no words, as an add-on's look that asks for none is drawn (packTurn2). A
// request that failed still says why, in one line under the ring, as every turn screen does
// (turn_failed.go).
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
