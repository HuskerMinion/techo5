//go:build !dot

package display

import (
	"image"
	"math"
)

// turnShade darkens a soft oval patch filling patch, darkest (by most, 0 to 1) in the middle, fading
// to nothing at its edge; as dark as the middle out to flat (0 to 1, of the square of the way out).
// Worked out a row at a time from where the oval begins and ends on it, so only its pixels are
// touched. The pixels in except (the card) are left as they are, the shade fading out softly toward it.
func turnShade(dst *image.RGBA, patch image.Rectangle, most, flat float64, except image.Rectangle) {
	if most <= 0 {
		return
	}
	// How much of each pixel is kept, of 256, by how far in it is (the square of it, in 256 steps).
	var keep [257]uint32
	for i := range keep {
		f := clamp01((1 - float64(i)/256) / (1 - flat))
		keep[i] = uint32(256 * (1 - most*f*f*(3-2*f))) // eased, so the patch has no edge to see
	}
	// The shade fades out over feather pixels toward the card, eased.
	feather := max(1, dst.Rect.Dx()/48)
	soft := make([]uint32, feather+1)
	for i := range soft {
		t := float64(i) / float64(feather)
		soft[i] = uint32(256 * t * t * (3 - 2*t))
	}
	cx, cy := float64(patch.Min.X+patch.Max.X)/2, float64(patch.Min.Y+patch.Max.Y)/2
	rx, ry := float64(patch.Dx())/2, float64(patch.Dy())/2
	area := patch.Intersect(dst.Rect)
	for y := area.Min.Y; y < area.Max.Y; y++ {
		dy := (float64(y) + 0.5 - cy) / ry
		if dy*dy >= 1 {
			continue
		}
		half := rx * math.Sqrt(1-dy*dy)
		x0, x1 := max(area.Min.X, int(cx-half)), min(area.Max.X, int(cx+half)+1)
		// How far the row is above or below the card, for the shade to fade out softly as it nears it.
		ey := max(except.Min.Y-y, y-except.Max.Y+1, 0)
		row := dst.Pix[y*dst.Stride:]
		for x := x0; x < x1; x++ {
			dx := (float64(x) + 0.5 - cx) / rx
			d := dx*dx + dy*dy // 0 in the middle, 1 at the edge
			if d >= 1 {
				continue
			}
			kp := keep[int(d*256)]
			if !except.Empty() {
				if ex := max(except.Min.X-x, x-except.Max.X+1, 0); ex < feather && ey < feather {
					// Near the card or on it: kept more, all of it on the card, so its words stay as
					// bright as Rainbow draws them and the shade has no edge round it.
					n := min(feather, int(math.Sqrt(float64(ex*ex+ey*ey))))
					kp = 256 - (256-kp)*soft[n]>>8
				}
			}
			p := row[x*4 : x*4+3 : x*4+3]
			p[0] = uint8(uint32(p[0]) * kp >> 8)
			p[1] = uint8(uint32(p[1]) * kp >> 8)
			p[2] = uint8(uint32(p[2]) * kp >> 8)
		}
	}
}
