//go:build spot

package display

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The cached lines and rings put the same bytes on the canvas as working them out and blending each
// pixel, whatever is under them, the first time and every time after.
func TestCoverCacheDrawsWhatTheDirectWayDraws(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	rng := rand.New(rand.NewPCG(1, 2))
	noise := func() *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		for i := range img.Pix {
			img.Pix[i] = uint8(rng.UintN(256))
		}
		return img
	}
	cached := newRoundRenderer(noise())
	direct := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	for round := range 3 {
		copy(cached.dst.Pix, noise().Pix)
		copy(direct.dst.Pix, cached.dst.Pix)
		g := rand.New(rand.NewPCG(3, 4)) // the same shapes each round: the later rounds are cache hits
		for range 40 {
			c := color.RGBA{uint8(g.UintN(256)), uint8(g.UintN(256)), uint8(g.UintN(256)), uint8(128 + g.UintN(128))}
			if g.UintN(3) == 0 {
				c.A = 255
			}
			x0, y0 := g.Float64()*side, g.Float64()*side
			x1, y1 := x0+g.Float64()*200-100, y0+g.Float64()*200-100
			w := 1 + g.Float64()*10
			cached.line(x0, y0, x1, y1, w, c)
			oldLine(direct, x0, y0, x1, y1, w, c)
			r0 := 20 + g.Float64()*200
			r1 := r0 + 1 + g.Float64()*14
			cached.ringAt(center, center, r0, r1, 0, 2*math.Pi, c)
			direct.ringCover(center, center, r0, r1, 0, 2*math.Pi, true, direct.blend3(c))
		}
		if !bytes.Equal(cached.dst.Pix, direct.dst.Pix) {
			t.Fatalf("round %d: the cached lines and rings differ from the direct ones", round)
		}
	}
}

// oldLine is line as it was before its pixels were kept: every pixel of the box, its distance by Hypot.
func oldLine(r *roundRenderer, x0, y0, x1, y1, w float64, c color.RGBA) {
	hw := w / 2
	dx, dy := x1-x0, y1-y0
	l2 := dx*dx + dy*dy
	for y := int(math.Min(y0, y1) - hw - 1); y <= int(math.Max(y0, y1)+hw+1); y++ {
		for x := int(math.Min(x0, x1) - hw - 1); x <= int(math.Max(x0, x1)+hw+1); x++ {
			if !(image.Point{x, y}.In(r.dst.Rect)) {
				continue
			}
			px, py := float64(x)+0.5, float64(y)+0.5
			t := 0.0
			if l2 > 0 {
				t = math.Min(math.Max(((px-x0)*dx+(py-y0)*dy)/l2, 0), 1)
			}
			d := math.Hypot(px-(x0+t*dx), py-(y0+t*dy))
			r.blend(x, y, c, math.Min(hw+0.5-d, 1))
		}
	}
}
