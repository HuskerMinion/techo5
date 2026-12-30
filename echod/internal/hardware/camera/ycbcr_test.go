//go:build !dot && !spot && !panel

package camera

import (
	"math/rand"
	"testing"
)

// YCbCr is Image's picture, converted: each luma sample from its pixel, each chroma sample from the
// four pixels it covers, BT.601 limited range.
func TestYCbCrIsImagesPicture(t *testing.T) {
	raw := make([]byte, sensorH*bytesPerLine)
	rand.New(rand.NewSource(7)).Read(raw)
	img := (&Frame{raw: raw}).Image()
	got := (&Frame{raw: raw}).YCbCr()
	w, h := Width&^1, Height&^1
	if got.Rect.Dx() != w || got.Rect.Dy() != h {
		t.Fatalf("%v", got.Rect)
	}
	px := func(x, y int) (int32, int32, int32) {
		j := img.PixOffset(x, y)
		return int32(img.Pix[j]), int32(img.Pix[j+1]), int32(img.Pix[j+2])
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, b := px(x, y)
			if want := uint8((66*r+129*g+25*b+128)>>8 + 16); got.Y[got.YOffset(x, y)] != want {
				t.Fatalf("Y at %d,%d: %d, want %d", x, y, got.Y[got.YOffset(x, y)], want)
			}
			if x%2 == 0 && y%2 == 0 {
				var rs, gs, bs int32
				for _, d := range [][2]int{{0, 0}, {1, 0}, {0, 1}, {1, 1}} {
					r, g, b := px(x+d[0], y+d[1])
					rs, gs, bs = rs+r, gs+g, bs+b
				}
				c := got.COffset(x, y)
				if cb := uint8((-38*rs-74*gs+112*bs+512)>>10 + 128); got.Cb[c] != cb {
					t.Fatalf("Cb at %d,%d: %d, want %d", x, y, got.Cb[c], cb)
				}
				if cr := uint8((112*rs-94*gs-18*bs+512)>>10 + 128); got.Cr[c] != cr {
					t.Fatalf("Cr at %d,%d: %d, want %d", x, y, got.Cr[c], cr)
				}
			}
		}
	}
}

func BenchmarkYCbCr(b *testing.B) {
	raw := make([]byte, sensorH*bytesPerLine)
	rand.New(rand.NewSource(7)).Read(raw)
	for b.Loop() {
		(&Frame{raw: raw}).YCbCr()
	}
}

func BenchmarkImage(b *testing.B) {
	raw := make([]byte, sensorH*bytesPerLine)
	rand.New(rand.NewSource(7)).Read(raw)
	for b.Loop() {
		(&Frame{raw: raw}).Image()
	}
}
