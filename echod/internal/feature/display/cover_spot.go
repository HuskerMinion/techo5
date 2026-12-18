//go:build spot

package display

import (
	"image"
	"image/color"
	"slices"
)

// coverKey is one line or full ring: its geometry, on a canvas of one size and row length (the offsets
// kept are into that canvas's bytes).
type coverKey struct {
	kind   byte
	a      [5]float64
	rect   image.Rectangle
	stride int
}

// coverPix is one pixel of a shape: where it is in the canvas's bytes and how much of it the shape covers.
type coverPix struct {
	off   int
	cover float64
}

// coverCache keeps the pixels and coverage of the lines and full rings the Spot draws, so a frame that
// draws the same ones again (a clock face over a moving sky is drawn eight times a second, its ticks,
// hands and rim the same for most of them) blends them without working the geometry out again
// (Hypot, Atan2 and Min/Max for every pixel). What goes on the canvas is the same, pixel for pixel:
// blend is called with the same coverage, in the same order. Cleared when it holds more than
// coverKept pixels; the second hand and the minute hand make a new entry each second.
type coverCache struct {
	m     map[coverKey][]coverPix
	pixes int
}

const coverKept = 1 << 18

// apply blends the shape in c onto r's canvas, working its pixels out with work the first time.
func (cc *coverCache) apply(r *roundRenderer, k coverKey, c color.RGBA, work func(put func(x, y int, cover float64))) {
	dst := r.dst
	k.rect, k.stride = dst.Rect, dst.Stride
	pix, ok := cc.m[k]
	if !ok {
		pix = make([]coverPix, 0, 256)
		work(func(x, y int, cover float64) {
			if cover > 0 {
				pix = append(pix, coverPix{dst.PixOffset(x, y), cover})
			}
		})
		// Kept at its length, not the 256 it was started with, and an empty shape still counts one, so
		// the map cannot grow past coverKept entries.
		pix = slices.Clip(pix)
		n := max(len(pix), 1)
		if cc.m == nil || cc.pixes+n > coverKept {
			cc.m, cc.pixes = map[coverKey][]coverPix{}, 0
		}
		cc.m[k] = pix
		cc.pixes += n
	}
	cr, cg, cb, ca := float64(c.R), float64(c.G), float64(c.B), float64(c.A)
	buf := dst.Pix
	for _, e := range pix {
		a := e.cover * ca / 255
		p := buf[e.off : e.off+4 : e.off+4]
		if a >= 1 {
			// Covered whole by an opaque color: the blend below is c itself. Most of a ring is.
			p[0], p[1], p[2], p[3] = c.R, c.G, c.B, 255
			continue
		}
		p[0] = uint8(float64(p[0])*(1-a) + cr*a)
		p[1] = uint8(float64(p[1])*(1-a) + cg*a)
		p[2] = uint8(float64(p[2])*(1-a) + cb*a)
		p[3] = 255
	}
}
