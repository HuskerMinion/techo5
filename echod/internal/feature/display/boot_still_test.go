//go:build !dot && !panel

package display

import (
	"image"
	"testing"
)

// The still picture fills the screen, opaque, with the mark in the middle.
func TestTheBootStillShowsTheMark(t *testing.T) {
	for _, size := range []image.Point{{X: 480, Y: 480}, {X: 960, Y: 480}, {X: 1280, Y: 800}} {
		img := image.NewRGBA(image.Rectangle{Max: size})
		BootStill(img)
		corner := img.RGBAAt(0, 0)
		marked := 0
		for y := range size.Y {
			for x := range size.X {
				c := img.RGBAAt(x, y)
				if c.A != 0xff {
					t.Fatalf("%v: pixel %d,%d has alpha %d", size, x, y, c.A)
				}
				if c != corner && image.Pt(x, y).In(image.Rect(size.X/4, size.Y/4, size.X*3/4, size.Y*3/4)) {
					marked++
				}
			}
		}
		if marked < 1000 {
			t.Errorf("%v: only %d pixels in the middle differ from the corner", size, marked)
		}
	}
}
