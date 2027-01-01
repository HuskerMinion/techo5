//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"testing"
)

// aaRingEveryPixel is aaRing as it was before it walked only the band: every pixel of the square round
// the circle, an angle for each. The test holds the new one to its output, pixel for pixel.
func (r *paint) aaRingEveryPixel(cx, cy, rad, w, a0, a1 float64, c color.RGBA) {
	full := a1-a0 >= 2*math.Pi-1e-9
	for y := int(cy - rad - w - 1); y <= int(cy+rad+w+1); y++ {
		for x := int(cx - rad - w - 1); x <= int(cx+rad+w+1); x++ {
			px, py := float64(x)+0.5-cx, float64(y)+0.5-cy
			if !full {
				a := math.Atan2(py, px)
				for a < a0 {
					a += 2 * math.Pi
				}
				for a > a0+2*math.Pi {
					a -= 2 * math.Pi
				}
				if a > a1 {
					continue
				}
			}
			d := math.Abs(math.Hypot(px, py)-rad) - w/2
			r.blendAt(x, y, c, clamp01(0.5-d))
		}
	}
}

// aaRing draws exactly what it did when it worked out every pixel of the square: full rings and arcs,
// thin and wide, whole and fractional centers, arcs across the axes and the wrap at ±π, rings that
// run off the canvas, and small rings whose hole is narrower than the spans' slack (icons at small
// scales: the sun's disc, the padlock's shackle), where the row's two spans meet.
func TestAaRingSameAsEveryPixel(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1063))
	c := color.RGBA{200, 120, 40, 255}
	cases := []struct{ cx, cy, rad, w, a0, a1 float64 }{
		{240, 240, 228, 3, -math.Pi / 4, math.Pi / 4}, // the settings screen's scroll track
		{240, 240, 206, 32, 0, 2 * math.Pi},           // a critical notification's pulse
		{100.5, 80.25, 11.5, 1.4, -0.75 * math.Pi, -0.25 * math.Pi},
		{50, 50, 3.6, 2, math.Pi, 2 * math.Pi},
		{470, 10, 40, 6, 3, 3 + 1.5*math.Pi},         // off the canvas's corner
		{240, 240, 1, 8, 0.3, 2},                     // wider than its radius: the sector holds the center
		{100.55, 100.52, 2.91, 2.52, 0, 2 * math.Pi}, // a hole narrower than the slack
		{420.55, 374.52, 2.91, 2.52, 4.69, 10.97},
		{33.3, 47.8, 0.05, 0.05, 0, 2 * math.Pi},
		{200, 200.5, 4, 0.6, math.Pi, 2.2 * math.Pi}, // a small padlock shackle
	}
	for range 300 {
		a0, span := rng.Float64()*4*math.Pi-2*math.Pi, rng.Float64()*2.2*math.Pi
		if rng.IntN(2) == 0 {
			span = 2 * math.Pi
		}
		cases = append(cases, struct{ cx, cy, rad, w, a0, a1 float64 }{
			rng.Float64()*400 + 40, rng.Float64()*400 + 40, rng.Float64()*7.95 + 0.05, rng.Float64()*5.95 + 0.05,
			a0, a0 + span,
		})
	}
	for range 300 {
		a0 := rng.Float64()*4*math.Pi - 2*math.Pi
		cases = append(cases, struct{ cx, cy, rad, w, a0, a1 float64 }{
			rng.Float64()*600 - 60, rng.Float64()*600 - 60, rng.Float64()*260 + 0.5, rng.Float64()*30 + 0.2,
			a0, a0 + rng.Float64()*2.2*math.Pi,
		})
	}
	for _, tc := range cases {
		bg := image.NewRGBA(image.Rect(0, 0, 480, 480))
		for i := range bg.Pix {
			bg.Pix[i] = uint8(i * 7)
		}
		want := &paint{dst: image.NewRGBA(bg.Rect), w: 480, h: 480}
		got := &paint{dst: image.NewRGBA(bg.Rect), w: 480, h: 480}
		copy(want.dst.Pix, bg.Pix)
		copy(got.dst.Pix, bg.Pix)
		want.aaRingEveryPixel(tc.cx, tc.cy, tc.rad, tc.w, tc.a0, tc.a1, c)
		got.aaRing(tc.cx, tc.cy, tc.rad, tc.w, tc.a0, tc.a1, c)
		if !bytes.Equal(want.dst.Pix, got.dst.Pix) {
			t.Fatalf("aaRing(%v) differs from every-pixel drawing", tc)
		}
	}
}
