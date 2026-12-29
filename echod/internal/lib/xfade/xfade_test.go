package xfade

import (
	"image"
	"math/rand/v2"
	"testing"
)

func noise(b image.Rectangle, seed uint64) *image.RGBA {
	img, r := image.NewRGBA(b), rand.New(rand.NewPCG(seed, 1))
	for i := range img.Pix {
		img.Pix[i] = byte(r.UintN(256))
	}
	return img
}

func TestWeightRunsFromNoneToAll(t *testing.T) {
	for at, want := range map[float64]uint32{-1: 0, 0: 0, 0.5: 128, 1: 256, 3: 256} {
		if got := Weight(at); got != want {
			t.Errorf("at %v: %d, want %d", at, got, want)
		}
	}
	for i, last := 0, uint32(0); i <= 100; i++ {
		w := Weight(float64(i) / 100)
		if w < last {
			t.Errorf("goes back at %d%%", i)
		}
		last = w
	}
}

// Draw blends where the pictures are on dst and nowhere else, hanging off its edges or not, small enough
// for one core or not, and pictures cut from larger ones included.
func TestDrawBlendsInPlace(t *testing.T) {
	for _, size := range []image.Point{{40, 30}, {300, 200}} {
		a := noise(image.Rect(0, 0, 400, 300), 1).SubImage(image.Rect(7, 9, 7+size.X, 9+size.Y)).(*image.RGBA)
		b := noise(image.Rectangle{Max: size}, 2)
		for _, at := range []image.Point{{10, 10}, {-20, -5}, {250, 180}, {900, 900}} {
			dst := noise(image.Rect(0, 0, 320, 240), 3)
			was := noise(dst.Rect, 3)
			for _, w := range []uint32{0, 77, 256} {
				Draw(dst, at, a, b, w)
				for y := range 240 {
					for x := range 320 {
						p := image.Pt(x, y).Sub(at)
						for c := range 4 {
							want := was.Pix[was.PixOffset(x, y)+c]
							if p.In(b.Rect) {
								want = byte((uint32(a.Pix[a.PixOffset(7+p.X, 9+p.Y)+c])*(256-w) + uint32(b.Pix[b.PixOffset(p.X, p.Y)+c])*w) >> 8)
							}
							if got := dst.Pix[dst.PixOffset(x, y)+c]; got != want {
								t.Fatalf("%v at %v, weight %d: %d,%d is %d, want %d", size, at, w, x, y, got, want)
							}
						}
					}
				}
			}
		}
	}
}
