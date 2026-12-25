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

// roundShadowInFull is roundShadowIn as it was, rrDist worked out at every pixel.
func (r *paint) roundShadowInFull(b image.Rectangle, rad, blur float64, dy int, alpha float64, clip image.Rectangle, mask func(x, y int) float64) {
	x0, y0, x1, y1 := rectF(b.Add(image.Pt(0, dy)))
	pad := int(blur) + 1
	black := color.RGBA{0, 0, 0, 255}
	covered := b.Inset(int(rad) + 2)
	area := image.Rect(b.Min.X-pad, b.Min.Y+dy-pad, b.Max.X+pad, b.Max.Y+dy+pad).Intersect(clip)
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			if y >= covered.Min.Y && y < covered.Max.Y && x == covered.Min.X {
				x = covered.Max.X
			}
			d := rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
			f := 1 - clamp01((d+blur*0.3)/(blur*1.3))
			a := alpha * f * f
			if mask != nil {
				a *= mask(x, y)
			}
			r.blendAt(x, y, black, a)
		}
	}
}

// A shadow worked out once along each row's straight stretch is the very shadow working out every
// pixel gives: pills, cards, tiny and huge corners, clipped and masked, on the screen and off it.
func TestAShadowAlongItsStraightStretchIsTheSame(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	for i := 0; i < 6000; i++ {
		b := image.Rect(rng.Intn(220)-40, rng.Intn(140)-30, 0, 0)
		b.Max = b.Min.Add(image.Pt(rng.Intn(200)+1, rng.Intn(110)+1))
		rad := []float64{0, 2, 6.5, 12, 23, float64(min(b.Dx(), b.Dy())) / 2, 80}[rng.Intn(7)]
		blur := []float64{2, 6, 8, 22, 26}[rng.Intn(5)]
		dy := rng.Intn(10)
		alpha := rng.Float64()
		clip := image.Rect(0, 0, 160, 110)
		if rng.Intn(3) == 0 {
			clip = b.Inset(-rng.Intn(6))
		}
		var mask func(x, y int) float64
		if rng.Intn(2) == 0 {
			mask = func(x, y int) float64 { return float64((x*7+y*3)%11) / 10 }
		}
		base := image.NewRGBA(image.Rect(0, 0, 160, 110))
		rng.Read(base.Pix)
		a := &paint{dst: image.NewRGBA(base.Rect)}
		c := &paint{dst: image.NewRGBA(base.Rect)}
		copy(a.dst.Pix, base.Pix)
		copy(c.dst.Pix, base.Pix)
		if rng.Intn(2) == 0 {
			// The same shape's shadow cast somewhere else first: this one is laid on from what that
			// worked out (shadowMaskFor).
			o := &paint{dst: image.NewRGBA(base.Rect)}
			o.roundShadowIn(b.Add(image.Pt(rng.Intn(60)-30, rng.Intn(60)-30)), rad, blur, dy, alpha, o.dst.Rect, nil)
		}
		a.roundShadowIn(b, rad, blur, dy, alpha, clip, mask)
		c.roundShadowInFull(b, rad, blur, dy, alpha, clip, mask)
		if !bytes.Equal(a.dst.Pix, c.dst.Pix) {
			t.Fatalf("%v rad %v blur %v dy %d: the shadow differs", b, rad, blur, dy)
		}
	}
}

func BenchmarkRoundShadow(b *testing.B) {
	p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 960, 480))}
	pill := image.Rect(500, 200, 640, 246)
	b.Run("every pixel", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			p.roundShadowInFull(pill, 23, 8, 3, 0.4, p.dst.Rect, nil)
		}
	})
	b.Run("straight stretch", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			p.roundShadowIn(pill, 23, 8, 3, 0.4, p.dst.Rect, nil)
		}
	})
}

// roundHighlightFull is roundHighlight as it was, rrDist worked out at every pixel.
func (r *paint) roundHighlightFull(b image.Rectangle, rad float64) {
	x0, y0, x1, y1 := rectF(b)
	hl := color.RGBA{255, 255, 255, 255}
	for y := b.Min.Y; y < b.Min.Y+int(rad)+2 && y < b.Max.Y; y++ {
		fall := 1 - clamp01((float64(y)-y0)/(rad+2))
		for x := b.Min.X; x < b.Max.X; x++ {
			d := rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
			edge := clamp01(0.5 - (math.Abs(d+0.6) - 0.6))
			r.blendAt(x, y, hl, edge*fall*0.22)
		}
	}
}

// A highlight that passes over the unlit straight stretch of its rows is the very highlight working
// out every pixel gives.
func TestAHighlightPassingItsStraightStretchIsTheSame(t *testing.T) {
	rng := rand.New(rand.NewSource(12))
	for i := 0; i < 4000; i++ {
		b := image.Rect(rng.Intn(220)-40, rng.Intn(140)-30, 0, 0)
		b.Max = b.Min.Add(image.Pt(rng.Intn(200)+1, rng.Intn(110)+1))
		rad := []float64{0, 2, 6.5, 12, 19, 23, float64(min(b.Dx(), b.Dy())) / 2, 80}[rng.Intn(8)]
		base := image.NewRGBA(image.Rect(0, 0, 160, 110))
		rng.Read(base.Pix)
		a := &paint{dst: image.NewRGBA(base.Rect)}
		c := &paint{dst: image.NewRGBA(base.Rect)}
		copy(a.dst.Pix, base.Pix)
		copy(c.dst.Pix, base.Pix)
		a.roundHighlight(b, rad)
		c.roundHighlightFull(b, rad)
		if !bytes.Equal(a.dst.Pix, c.dst.Pix) {
			t.Fatalf("%v rad %v: the highlight differs", b, rad)
		}
	}
}
