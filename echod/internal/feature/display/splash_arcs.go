//go:build !dot

package display

import (
	"image"
	"image/color"
	"math"
	"time"
)

const (
	// arcCenter is where the signal radiates from, in the file's own pixels: the middle of the
	// arcs drawn on the mark.
	arcCenterX, arcCenterY = 164, 105

	// The pulse: arcs leave the mark at arcFrom pixels from the center and fade out by arcTo,
	// arcCount of them in flight, one full sweep every arcPeriod.
	arcFrom   = 100.0
	arcTo     = 380.0
	arcCount  = 3
	arcPeriod = 2400 * time.Millisecond
	arcWidth  = 5.0
	// arcSpread is how far above and below the horizontal the arcs reach, in radians.
	arcSpread = 38 * math.Pi / 180
)

var teal = color.RGBA{20, 147, 180, 255}

// splash is the mark, scaled once, and where its arcs are centered on the canvas.
type splash struct {
	img    *image.RGBA
	at     image.Point // top-left on the canvas
	cx, cy float64     // arc center on the canvas
	k      float64     // how much larger than at logoScale the mark is drawn: the arcs grow with it
	ground color.RGBA  // what the mark stands on
}

// arcs draws arcCount rings expanding from the mark to both sides, each fading as it travels.
// Only the band the arcs can reach is scanned, and only pixels near a ring are touched.
func (r *paint) arcs(s *splash, elapsed time.Duration) {
	phase := math.Mod(elapsed.Seconds()/arcPeriod.Seconds(), 1)
	var radii [arcCount]float64
	var fades [arcCount]float64
	for i := range arcCount {
		p := math.Mod(phase+float64(i)/arcCount, 1)
		radii[i] = (arcFrom + p*(arcTo-arcFrom)) * s.k
		fades[i] = (1 - p) * (1 - p) // brighter near the mark, gone at the edge
	}
	to, width := arcTo*s.k, arcWidth*s.k
	x0 := max(int(s.cx-to-width), 0)
	x1 := min(int(s.cx+to+width), r.w-1)
	y0 := max(int(s.cy-to*math.Sin(arcSpread)-width), 0)
	y1 := min(int(s.cy+to*math.Sin(arcSpread)+width), r.h-1)
	pix := r.dst.Pix
	for y := y0; y <= y1; y++ {
		dy := float64(y) - s.cy
		for x := x0; x <= x1; x++ {
			dx := float64(x) - s.cx
			if math.Abs(dy) > math.Abs(dx)*math.Tan(arcSpread) {
				continue // outside the two sideways cones
			}
			d := math.Hypot(dx, dy)
			for i := range arcCount {
				w := math.Abs(d - radii[i])
				if w > width {
					continue
				}
				a := (1 - w/width) * fades[i]
				// soften the cone edges
				edge := 1 - math.Abs(dy)/(math.Abs(dx)*math.Tan(arcSpread)+1e-9)
				a *= math.Min(edge*4, 1)
				o := r.dst.PixOffset(x, y)
				pix[o] = blend(pix[o], teal.R, a)
				pix[o+1] = blend(pix[o+1], teal.G, a)
				pix[o+2] = blend(pix[o+2], teal.B, a)
			}
		}
	}
}

func blend(under, over uint8, a float64) uint8 {
	return uint8(float64(under)*(1-a) + float64(over)*a + 0.5)
}
