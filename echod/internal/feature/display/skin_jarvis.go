//go:build !dot && !spot

package display

import (
	"image"
	"math"
	"time"
)

// The Jarvis skin's backdrop behind the home clock: a heads-up display's faint grid, brackets in the
// corners, and the Jarvis turn screen's ring (turn_jarvis.go) at rest behind a clock in the middle, so
// a voice turn rises out of the clock's own look. Beside a dial or a list the ring would sit under the
// words, so there it is small, at the top right where the HAL 9000 skin keeps its eye.
//
// As the other backdrops, it changes at most once a minute and has no frames of its own: its segments
// stand a little further around each minute, and the faint sweep with them, so the ring turns as the
// clock does, with nothing drawn in between.

// jarvisBackdropGain is how strong the ring is behind the clock: dim enough that the time over it
// keeps its contrast.
const jarvisBackdropGain = 0.25

// jarvisBackdrop draws the skin's backdrop for the home clock in s.
func (r *renderer) jarvisBackdrop(s scene) {
	if s.slideshow != nil {
		return
	}
	cx, cy, R, gain := 0, 0, 0.0, jarvisBackdropGain
	switch s.style.style() {
	case styleClassic, styleBig, styleFlip, styleLED, styleGlow, styleNixie, styleStack:
		cx, cy, R = r.w/2, r.h/2, float64(r.h)*0.36
	default:
		if b := r.jarvisCornerAt(s); !b.Empty() {
			cx, cy = (b.Min.X+b.Max.X)/2, (b.Min.Y+b.Max.Y)/2
			R, gain = float64(b.Dx())/2/jarvisReach, 0.8
		}
	}
	r.jarvisGrid(cx, cy, int(R*jarvisReach))
	if R > 0 {
		jarvisAtRest(r, s.now, cx, cy, R, gain)
	}
}

// jarvisAtRest draws the ring at rest around cx, cy at scale R, turned to where the minute of now puts
// it.
func jarvisAtRest(r *renderer, now time.Time, cx, cy int, R, gain float64) {
	R = math.Round(max(R, 8))
	m := float64(now.Unix() / 60)
	line, hot, glows, _ := jarvisColors(false, 0, walnut) // walnut: the ground in force (theme.go)
	j := jarvisRing{
		px: 1 / R, rotO: frac(m * 0.0137), rotI: frac(0.37 - m*0.0219), sweepAt: frac(m * 0.0617), sweep: 0.35,
		bright: 0.6, scale: true,
	}
	j.prepare()
	j.paint(r.dst, jarvisGridFor(int(R)), cx, cy, line, hot, glows, gain)
}

// jarvisCornerAt is where the small ring goes beside a clock that is not in the middle: the HAL 9000
// skin's eye's place (halEyeAt), with the same exceptions.
func (r *renderer) jarvisCornerAt(s scene) image.Rectangle {
	if len(s.alerts.Here) > 0 || s.style.style() == styleOverlap {
		return image.Rectangle{}
	}
	d, right := 2*r.s(44), r.w-r.margin
	return image.Rect(right-d, r.s(20), right, r.s(20)+d)
}

// jarvisGrid is the display's faint grid over the screen, a little brighter where its lines cross,
// stopping short of the ring reach pixels around cx, cy (none for a reach of 0), and a bracket in each
// corner.
func (r *renderer) jarvisGrid(cx, cy, reach int) {
	line := jarvisCyan
	step := r.s(64)
	off := func(x, y int) bool {
		dx, dy := x-cx, y-cy
		return reach == 0 || dx*dx+dy*dy > reach*reach
	}
	for x := step / 2; x < r.w; x += step {
		for y := 0; y < r.h; y++ {
			if off(x, y) {
				r.blendAt(x, y, line, 0.045)
			}
		}
	}
	for y := step / 2; y < r.h; y += step {
		for x := 0; x < r.w; x++ {
			if off(x, y) {
				r.blendAt(x, y, line, 0.045)
			}
		}
	}
	for x := step / 2; x < r.w; x += step {
		for y := step / 2; y < r.h; y += step {
			for d := -2; d <= 2; d++ {
				if d != 0 && off(x+d, y) && off(x, y+d) {
					r.blendAt(x+d, y, line, 0.1)
					r.blendAt(x, y+d, line, 0.1)
				}
			}
		}
	}
	in, n, w := r.s(10), r.s(26), max(1, r.s(2))
	for _, c := range [][2]int{{in, in}, {r.w - in - 1, in}, {in, r.h - in - 1}, {r.w - in - 1, r.h - in - 1}} {
		dx, dy := 1, 1
		if c[0] > r.w/2 {
			dx = -1
		}
		if c[1] > r.h/2 {
			dy = -1
		}
		for i := range n {
			for t := range w {
				r.blendAt(c[0]+dx*i, c[1]+dy*t, line, 0.6)
				r.blendAt(c[0]+dx*t, c[1]+dy*i, line, 0.6)
			}
		}
	}
}
