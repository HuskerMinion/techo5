//go:build !dot

package display

import (
	"image"
	"testing"
)

func whiteImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	return img
}

// The shade is darkest in the middle of its patch, gone at its edge and outside it, leaves the card
// as it is, and never touches alpha.
func TestTurnShade(t *testing.T) {
	img := whiteImage(400, 300)
	patch := image.Rect(100, 50, 300, 250)
	card := image.Rect(0, 140, 150, 160)
	turnShade(img, patch, 1, 0.4, card)
	if c := img.RGBAAt(200, 100); c.R != 0 || c.A != 255 {
		t.Errorf("the middle of a full shade is %v", c)
	}
	if c := img.RGBAAt(102, 52); c.R != 255 {
		t.Errorf("the patch's corner, outside the oval, is shaded: %v", c)
	}
	if c := img.RGBAAt(50, 100); c.R != 255 {
		t.Errorf("a pixel outside the patch is shaded: %v", c)
	}
	if c := img.RGBAAt(140, 150); c.R != 255 {
		t.Errorf("the card is shaded: %v", c)
	}
	half := whiteImage(400, 300)
	turnShade(half, patch, 0.5, 0.4, image.Rectangle{})
	if c := half.RGBAAt(200, 150); c.R < 120 || c.R > 135 {
		t.Errorf("the middle of a half shade is %v", c)
	}
	// A patch partly off the screen is shaded where it is on it.
	off := whiteImage(400, 300)
	turnShade(off, image.Rect(300, 200, 500, 400), 1, 0.4, image.Rectangle{})
	if c := off.RGBAAt(399, 299); c.R != 0 {
		t.Errorf("the middle of a patch at the corner is %v", c)
	}
	turnShade(off, image.Rect(500, 400, 600, 500), 1, 0.4, image.Rectangle{}) // wholly off: nothing
}

// The shade's shape is worked out once for a size and kept: frames after the first make nothing.
func TestTurnShadeMaskIsKept(t *testing.T) {
	a := shadeMaskFor(240, 240, 0.4)
	if b := shadeMaskFor(240, 240, 0.4); a != b {
		t.Error("the same size's shape was worked out again")
	}
	if b := shadeMaskFor(240, 200, 0.4); a == b {
		t.Error("another size has the same shape")
	}
	for i := range 2 * maxShadeMasks {
		shadeMaskFor(100+i, 100, 0.4)
	}
	shadeMasks.mu.Lock()
	n := len(shadeMasks.list)
	shadeMasks.mu.Unlock()
	if n > maxShadeMasks {
		t.Errorf("%d shapes are kept, more than %d", n, maxShadeMasks)
	}
	img := whiteImage(1280, 800)
	patch := image.Rect(700, 150, 1200, 650)
	turnShade(img, patch, 0.6, 0.4, image.Rectangle{})
	if got := testing.AllocsPerRun(20, func() { turnShade(img, patch, 0.6, 0.4, image.Rectangle{}) }); got != 0 {
		t.Errorf("a frame's shade makes %v allocations once its shape is kept", got)
	}
}

// BenchmarkTurnShade is one frame's shade behind a look on a Show 8, its shape already kept.
func BenchmarkTurnShade(b *testing.B) {
	img := whiteImage(1280, 800)
	patch := image.Rect(700, 150, 1200, 650)
	turnShade(img, patch, 0.6, 0.4, image.Rectangle{})
	b.ResetTimer()
	for range b.N {
		turnShade(img, patch, 0.6, 0.4, image.Rectangle{})
	}
}
