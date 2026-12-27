//go:build !dot && !spot && !panel

package display

import (
	"image"
	"image/draw"
)

// BootStill draws the splash's mark on dst with no arcs: what the screen shows from early in a start
// until the daemon's own splash takes over (`techo5 tools boot-splash`, boot.sh). The first frame of the
// splash has the mark in the same place, so nothing jumps.
func BootStill(dst *image.RGBA) {
	fillCanvas(dst, navy)
	if s := newSplash(dst.Rect.Dx(), dst.Rect.Dy()); s != nil {
		draw.Draw(dst, s.img.Bounds().Add(s.at), s.img, image.Point{}, draw.Over)
	}
}
