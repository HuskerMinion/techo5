//go:build !dot && !spot && !panel

package display

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// The Shows keep the mark their bootloaders paint, pixel for pixel in the middle of the panel; a board in
// proportion scales the large one with its panel.
func TestSplashSize(t *testing.T) {
	defer func(f func() bool) { splashInProportion = f }(splashInProportion)
	splashInProportion = func() bool { return false }
	if splashSmall() {
		start, err := png.Decode(bytes.NewReader(startPNG))
		if err != nil {
			t.Fatal(err)
		}
		dst := image.NewRGBA(image.Rect(0, 0, 960, 480))
		BootStill(dst)
		size := start.Bounds().Size()
		at := image.Pt((960-size.X)/2, (480-size.Y)/2)
		for y := range 480 {
			for x := range 960 {
				want := color.RGBA{A: 255}
				if p := image.Pt(x, y).Sub(at); p.In(image.Rectangle{Max: size}) {
					want = color.RGBAModel.Convert(start.At(p.X, p.Y)).(color.RGBA)
				}
				if got := dst.RGBAAt(x, y); got != want {
					t.Fatalf("pixel %d,%d is %v, want %v", x, y, got, want)
				}
			}
		}
	}
	splashInProportion = func() bool { return true }
	if got := splashScale(2 * drawnFor); got != 2*logoScale {
		t.Errorf("a mark in proportion at %v, want %v", got, 2*logoScale)
	}
}
