//go:build !dot

package display

import (
	"image"
	"math"
	"sync"
)

// The soft shade behind pictures laid over a page (render_pack_over.go): an oval, darkest in its
// middle and gone before its edge. Its shape is the same in every frame of a turn, so it is worked
// out once for a size and kept (shadeMaskFor); a frame only multiplies the page's pixels by it.

// shadeMask is the shade's shape for a patch w by h: for each pixel how much of the full shade falls
// on it, 0 (none: outside the oval) to 255 (the middle), a row after a row.
type shadeMask struct {
	w, h int
	flat float64
	pix  []uint8
	span [][2]int32 // each row's first shaded pixel and the one after its last
}

// maxShadeMasks is how many shapes are kept: a look has one size on a screen, and a second while the
// screen turns or a preview draws another.
const maxShadeMasks = 4

var shadeMasks struct {
	mu   sync.Mutex
	list []*shadeMask // the newest last
}

// shadeMaskFor is the shade's shape for a patch w by h, as dark as the middle out to flat (0 to 1, of
// the square of the way out) and eased from there to nothing at the oval's edge, so the patch has no
// edge to see. Worked out the first time a size is asked for.
func shadeMaskFor(w, h int, flat float64) *shadeMask {
	shadeMasks.mu.Lock()
	defer shadeMasks.mu.Unlock()
	for _, m := range shadeMasks.list {
		if m.w == w && m.h == h && m.flat == flat {
			return m
		}
	}
	m := &shadeMask{w: w, h: h, flat: flat, pix: make([]uint8, w*h), span: make([][2]int32, h)}
	// The shade by how far out a pixel is (the square of it, in 256 steps).
	var by [257]uint8
	for i := range by {
		f := clamp01((1 - float64(i)/256) / (1 - flat))
		by[i] = uint8(255*f*f*(3-2*f) + 0.5)
	}
	rx, ry := float64(w)/2, float64(h)/2
	for y := range h {
		dy := (float64(y) + 0.5 - ry) / ry
		row := m.pix[y*w : (y+1)*w]
		for x := range w {
			dx := (float64(x) + 0.5 - rx) / rx
			if d := dx*dx + dy*dy; d < 1 {
				row[x] = by[int(d*256)]
			}
			if row[x] != 0 {
				if m.span[y][1] == 0 {
					m.span[y][0] = int32(x)
				}
				m.span[y][1] = int32(x + 1)
			}
		}
	}
	if len(shadeMasks.list) >= maxShadeMasks {
		shadeMasks.list = shadeMasks.list[1:]
	}
	shadeMasks.list = append(shadeMasks.list, m)
	return m
}

// turnShade darkens a soft oval patch filling patch, darkest (by most, 0 to 1) in the middle, fading
// to nothing at its edge; as dark as the middle out to flat (shadeMaskFor). The pixels in except
// (Rainbow's card) are left as they are, the shade fading out softly toward it. The oval's shape comes
// from the mask kept for its size: a frame does no more than a multiplication a pixel.
func turnShade(dst *image.RGBA, patch image.Rectangle, most, flat float64, except image.Rectangle) {
	if most <= 0 || patch.Empty() {
		return
	}
	area := patch.Intersect(dst.Rect)
	if area.Empty() {
		return
	}
	m := shadeMaskFor(patch.Dx(), patch.Dy(), flat)
	// How much of a pixel is kept, of 256, by the mask's value on it: worked out for this frame's
	// darkness once, not for each pixel.
	var keep [256]uint32
	full := min(most, 1) * 256
	for i := range keep {
		keep[i] = 256 - uint32(full*float64(i)/255+0.5)
	}
	// The shade fades out over feather pixels toward the card, eased.
	feather := max(1, dst.Rect.Dx()/48)
	var soft []uint32
	near := image.Rectangle{}
	if !except.Empty() {
		soft = make([]uint32, feather+1)
		for i := range soft {
			t := float64(i) / float64(feather)
			soft[i] = uint32(256 * t * t * (3 - 2*t))
		}
		near = except.Inset(-feather) // only here is a pixel near the card or on it
	}
	for y := area.Min.Y; y < area.Max.Y; y++ {
		my := y - patch.Min.Y
		x0, x1 := max(area.Min.X, patch.Min.X+int(m.span[my][0])), min(area.Max.X, patch.Min.X+int(m.span[my][1]))
		if x0 >= x1 {
			continue
		}
		mask := m.pix[my*m.w+x0-patch.Min.X : my*m.w+x1-patch.Min.X]
		row := dst.Pix[(y-dst.Rect.Min.Y)*dst.Stride+(x0-dst.Rect.Min.X)*4:]
		if y < near.Min.Y || y >= near.Max.Y || x1 <= near.Min.X || x0 >= near.Max.X {
			// The row is clear of the card: the mask alone.
			for i, s := range mask {
				k := keep[s]
				p := row[i*4 : i*4+3 : i*4+3]
				p[0] = uint8(uint32(p[0]) * k >> 8)
				p[1] = uint8(uint32(p[1]) * k >> 8)
				p[2] = uint8(uint32(p[2]) * k >> 8)
			}
			continue
		}
		// How far the row is above or below the card.
		ey := max(except.Min.Y-y, y-except.Max.Y+1, 0)
		for i, s := range mask {
			x := x0 + i
			k := keep[s]
			if x >= near.Min.X && x < near.Max.X {
				// Near the card or on it: shaded less, not at all on the card, so its words stay as
				// bright as Rainbow draws them and the shade has no edge round it.
				if ex := max(except.Min.X-x, x-except.Max.X+1, 0); ex < feather && ey < feather {
					n := min(feather, int(math.Sqrt(float64(ex*ex+ey*ey))))
					k = 256 - (256-k)*soft[n]>>8
				}
			}
			p := row[i*4 : i*4+3 : i*4+3]
			p[0] = uint8(uint32(p[0]) * k >> 8)
			p[1] = uint8(uint32(p[1]) * k >> 8)
			p[2] = uint8(uint32(p[2]) * k >> 8)
		}
	}
}
