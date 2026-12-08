//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"math/rand"
	"testing"
)

// roundStrokeFull is roundStrokeF as it was, every pixel of the box worked out.
func (r *paint) roundStrokeFull(x0, y0, x1, y1, rad, w float64, c color.RGBA) {
	for y := int(y0) - 1; y <= int(y1)+1; y++ {
		for x := int(x0) - 1; x <= int(x1)+1; x++ {
			d := rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
			r.blendAt(x, y, c, clamp01(0.5-(math.Abs(d+w/2)-w/2)))
		}
	}
}

// An outline drawn skipping each row's deep middle is the very outline drawing every pixel gives, for
// rectangles of every shape, corner and stroke, whole or fractional, on the screen and off its edges.
func TestAnOutlineSkippingItsMiddleIsTheSame(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 4000; i++ {
		x0 := float64(rng.Intn(200)-40) + []float64{0, 0.25, 0.5}[rng.Intn(3)]
		y0 := float64(rng.Intn(140)-30) + []float64{0, 0.5}[rng.Intn(2)]
		x1 := x0 + float64(rng.Intn(180)+1) + []float64{0, 0.75}[rng.Intn(2)]
		y1 := y0 + float64(rng.Intn(120)+1)
		rad := []float64{0, 1, 3.5, 8, 18, 40, 200}[rng.Intn(7)]
		w := []float64{0.5, 1, 1.5, 2, 3, 6, 25}[rng.Intn(7)]
		c := color.RGBA{uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256)), 255}
		base := image.NewRGBA(image.Rect(0, 0, 160, 110))
		rng.Read(base.Pix)
		a := &paint{dst: image.NewRGBA(base.Rect)}
		b := &paint{dst: image.NewRGBA(base.Rect)}
		copy(a.dst.Pix, base.Pix)
		copy(b.dst.Pix, base.Pix)
		a.roundStrokeF(x0, y0, x1, y1, rad, w, c)
		b.roundStrokeFull(x0, y0, x1, y1, rad, w, c)
		if !bytes.Equal(a.dst.Pix, b.dst.Pix) {
			t.Fatalf("%v,%v-%v,%v rad %v w %v: the outline differs", x0, y0, x1, y1, rad, w)
		}
	}
}

func BenchmarkRoundStroke(b *testing.B) {
	p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 960, 480))}
	for _, full := range []bool{true, false} {
		name := "skipping"
		if full {
			name = "every pixel"
		}
		b.Run(name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if full {
					p.roundStrokeFull(20, 20, 600, 440, 18, 1.5, color.RGBA{1, 2, 3, 255})
				} else {
					p.roundStrokeF(20, 20, 600, 440, 18, 1.5, color.RGBA{1, 2, 3, 255})
				}
			}
		})
	}
}
