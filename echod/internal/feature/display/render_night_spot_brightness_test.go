//go:build spot

package display

import (
	"bytes"
	"image"
	"image/color"
	"testing"
	"time"
)

func countSpotNightColor(img *image.RGBA, b image.Rectangle, want color.RGBA) int {
	b = b.Intersect(img.Bounds())
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.RGBAAt(x, y) == want {
				n++
			}
		}
	}
	return n
}

func hasSpotNightColorNear(img *image.RGBA, b image.Rectangle, want color.RGBA, tol int) bool {
	b = b.Intersect(img.Bounds())
	diff := func(a, c uint8) int {
		if a > c {
			return int(a - c)
		}
		return int(c - a)
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if diff(c.R, want.R) <= tol && diff(c.G, want.G) <= tol && diff(c.B, want.B) <= tol {
				return true
			}
		}
	}
	return false
}

func maxSpotNightRed(img *image.RGBA) uint8 {
	b := img.Bounds()
	var m uint8
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if r := img.RGBAAt(x, y).R; r > m {
				m = r
			}
		}
	}
	return m
}

// Spot night clock rendering: unset brightness (0) is pixel-identical to level 3 across all three
// styles, every style scales its colors (including LED ghosts, Flip cards/hinges/figures, AM/PM,
// the listening mark, and the muted rim) with the level, and level 5 reaches red=255.
func TestSpotNightClockBrightnessRendering(t *testing.T) {
	old24, oldNoAMPM := clock24.Swap(false), noAMPM.Swap(false)
	t.Cleanup(func() {
		clock24.Store(old24)
		noAMPM.Store(oldNoAMPM)
	})

	now := time.Date(2026, 9, 26, 3, 47, 0, 0, time.Local)
	render := func(style string, brightness int, listening, muted bool) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		newRoundRenderer(img).draw(roundScene{
			now:            now,
			phase:          "idle",
			redClock:       true,
			redStyle:       style,
			redBrightness:  brightness,
			addonListening: listening,
			muted:          muted,
		})
		return img
	}

	for _, style := range []string{nightStylePlain, nightStyleLED, nightStyleFlip} {
		unset := render(style, 0, false, false)
		lvl3 := render(style, 3, false, false)
		if !bytes.Equal(unset.Pix, lvl3.Pix) {
			t.Errorf("%q: brightness 0 is not pixel-identical to level 3", style)
		}

		img1 := render(style, 1, false, false)
		img3 := render(style, 3, false, false)
		img5 := render(style, 5, false, false)
		if bytes.Equal(img1.Pix, img3.Pix) || bytes.Equal(img3.Pix, img5.Pix) {
			t.Fatalf("%q: brightness levels 1, 3, and 5 did not produce distinct frames", style)
		}

		for _, tc := range []struct {
			level int
			img   *image.RGBA
		}{
			{1, img1},
			{3, img3},
			{5, img5},
		} {
			ink := nightClockInk(tc.level)
			full := tc.img.Bounds()
			switch style {
			case nightStylePlain:
				if n := countSpotNightColor(tc.img, full, ink.lit); n < 2000 {
					t.Errorf("plain level %d: only %d pixels in %v", tc.level, n, ink.lit)
				}
				if got := maxSpotNightRed(tc.img); got != ink.lit.R {
					t.Errorf("plain level %d: max R = %d, want %d", tc.level, got, ink.lit.R)
				}
			case nightStyleLED:
				if n := countSpotNightColor(tc.img, full, ink.lit); n < 2000 {
					t.Errorf("led level %d: only %d lit pixels in %v", tc.level, n, ink.lit)
				}
				if n := countSpotNightColor(tc.img, full, ink.ghost); n < 500 {
					t.Errorf("led level %d: only %d ghost pixels in %v", tc.level, n, ink.ghost)
				}
				if got := maxSpotNightRed(tc.img); got != ink.lit.R {
					t.Errorf("led level %d: max R = %d, want %d", tc.level, got, ink.lit.R)
				}
			case nightStyleFlip:
				if n := countSpotNightColor(tc.img, full, ink.cardTop); n < 1000 {
					t.Errorf("flip level %d: only %d cardTop pixels in %v", tc.level, n, ink.cardTop)
				}
				if n := countSpotNightColor(tc.img, full, ink.cardLower); n < 1000 {
					t.Errorf("flip level %d: only %d cardLower pixels in %v", tc.level, n, ink.cardLower)
				}
				if n := countSpotNightColor(tc.img, full, ink.hinge); n < 50 {
					t.Errorf("flip level %d: only %d hinge pixels in %v", tc.level, n, ink.hinge)
				}
				if n := countSpotNightColor(tc.img, full, ink.figure); n < 2000 {
					t.Errorf("flip level %d: only %d figure pixels in %v", tc.level, n, ink.figure)
				}
			}
		}
	}

	// The Spot listening mark and muted rim both follow the night clock brightness level.
	markArea := image.Rect(center-20, 18, center+20, 58)
	rimTop := image.Rect(center-30, 0, center+30, 14)
	for _, level := range []int{1, 3, 5} {
		want := nightClockInk(level).lit
		listenImg := render(nightStylePlain, level, true, false)
		if !hasSpotNightColorNear(listenImg, markArea, want, 8) {
			t.Errorf("Spot listening mark at level %d: expected color near %v in %v", level, want, markArea)
		}
		mutedImg := render(nightStyleFlip, level, false, true)
		if !hasSpotNightColorNear(mutedImg, rimTop, want, 8) {
			t.Errorf("Spot muted rim at level %d: expected color near %v in %v", level, want, rimTop)
		}
	}
}
