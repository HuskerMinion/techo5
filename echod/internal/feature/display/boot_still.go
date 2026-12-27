//go:build !dot && !spot && !panel

package display

import (
	"image"
	"image/draw"
	"time"
)

// BootStill draws the splash's mark on dst with no arcs: what the screen shows from early in a start
// until the daemon's own splash takes over (`techo5 tools boot-splash`, boot.sh). The first frame of the
// splash has the mark in the same place, so nothing jumps.
func BootStill(dst *image.RGBA) {
	fillCanvas(dst, navy)
	if s := newSplash(dst.Rect.Dx(), dst.Rect.Dy()); s != nil {
		fillCanvas(dst, s.ground)
		draw.Draw(dst, s.img.Bounds().Add(s.at), s.img, image.Point{}, draw.Over)
	}
}

// loadingMoves is whether loadingFrame has anything new to show from one frame to the next.
const loadingMoves = true

// loadingFrame draws what the screen shows while an add-on starts up: the splash's mark and its arcs.
func loadingFrame(dst *image.RGBA) func(elapsed time.Duration) {
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	s := newSplash(w, h)
	if s == nil {
		return func(time.Duration) { fillCanvas(dst, navy) }
	}
	r := &renderer{dst: dst, w: w, h: h}
	return func(elapsed time.Duration) {
		fillCanvas(dst, s.ground)
		r.arcs(s, elapsed)
		draw.Draw(dst, s.img.Bounds().Add(s.at), s.img, image.Point{}, draw.Over)
	}
}
