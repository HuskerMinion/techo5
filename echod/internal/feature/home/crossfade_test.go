package home

import (
	"image"
	"image/color"
	"testing"
)

func fill(c color.RGBA, w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return img
}

func TestTheFadeRunsFromTheOldPhotoToTheNew(t *testing.T) {
	a := fill(color.RGBA{200, 0, 40, 255}, 640, 400)
	b := fill(color.RGBA{0, 220, 40, 255}, 640, 400)
	if got := crossfade(a, b, 0).RGBAAt(320, 200); got != (color.RGBA{200, 0, 40, 255}) {
		t.Errorf("start = %v, want the old photo", got)
	}
	if got := crossfade(a, b, 1).RGBAAt(639, 399); got != (color.RGBA{0, 220, 40, 255}) {
		t.Errorf("end = %v, want the new photo", got)
	}
	mid := crossfade(a, b, 0.5).RGBAAt(0, 0)
	if mid.R < 95 || mid.R > 105 || mid.G < 105 || mid.G > 115 || mid.B != 40 || mid.A != 255 {
		t.Errorf("middle = %v, want half of each", mid)
	}
	// Three frames in a row are three buffers: the one on screen is not drawn over.
	f1, f2, f3 := crossfade(a, b, 0.2), crossfade(a, b, 0.4), crossfade(a, b, 0.6)
	if f1 == f2 || f2 == f3 || f1 == f3 {
		t.Error("a fade frame reused a buffer still in use")
	}
}

func BenchmarkCrossfadeShow8(b *testing.B) {
	x := fill(color.RGBA{200, 0, 40, 255}, 1280, 800)
	y := fill(color.RGBA{0, 220, 40, 255}, 1280, 800)
	for i := 0; i < b.N; i++ {
		crossfade(x, y, float64(i%10)/10)
	}
}
