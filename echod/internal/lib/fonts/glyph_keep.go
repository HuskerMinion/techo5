package fonts

import (
	"image"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// A glyph's mask depends on the face, the character and where the dot falls within its pixel, not on
// which pixel: opentype's Glyph floors the glyph's box at the dot and rasterizes at the dot's fraction,
// so the same character at a dot whole pixels away is the same mask, moved. A page draws the same few
// dozen characters every frame, and making each again was a tenth of a frame on a Show 5 1st gen
// (/run/techo5/profile, the drawer scrolling over the weather clock); Glyph keeps them by that key and
// moves them to the dot. glyphKeepMost bounds how many a Stack keeps; past it they all go.
const glyphKeepMost = 2048

// glyphKey's face is a map key, so a face must be comparable: every one a Stack or watched is made of
// is a pointer (*opentype.Face) or a struct of one.
type glyphKey struct {
	face   font.Face
	r      rune
	fx, fy fixed.Int26_6 // the dot within its pixel
}

type glyphKept struct {
	dr      image.Rectangle // at a dot of whole pixels 0, 0 plus the fraction
	mask    *image.Alpha
	advance fixed.Int26_6
	ok      bool
}

// glyphKeep is the glyphs a face drew lately. Its methods are for one caller at a time: a Stack's
// under its lock, a watched face's under its own (glyphLocked).
type glyphKeep struct {
	m     map[glyphKey]*glyphKept
	bytes int // the kept masks' pixels
}

// glyphKeepBytes bounds the kept masks' pixels for a face, as glyphKeepMost does their number: a
// large clock's glyphs are tens of KB each.
const glyphKeepBytes = 4 << 20

// drop lets every kept glyph go.
func (g *glyphKeep) drop() { g.m, g.bytes = nil, 0 }

// glyph is f's Glyph for r at dot, from what is kept when f drew r at a dot with the same fraction
// before, the kept mask moved to dot.
func (g *glyphKeep) glyph(f font.Face, dot fixed.Point26_6, r rune) (dr image.Rectangle, mask image.Image, maskp image.Point,
	advance fixed.Int26_6, ok bool) {
	whole := image.Pt(dot.X.Floor(), dot.Y.Floor())
	key := glyphKey{face: f, r: r, fx: dot.X - fixed.Int26_6(whole.X<<6), fy: dot.Y - fixed.Int26_6(whole.Y<<6)}
	if k := g.m[key]; k != nil {
		dr, advance, ok = k.dr.Add(whole), k.advance, k.ok
		if k.mask != nil {
			mask = k.mask
		}
		return
	}
	dr, mask, maskp, advance, ok = f.Glyph(dot, r)
	if k := g.keep(key, whole, dr, mask, maskp, advance, ok); k != nil && k.mask != nil {
		mask, maskp = k.mask, image.Point{}
	}
	return
}

// keep keeps what f's Glyph gave for key at a dot whole pixels from its fraction: a copy of its mask,
// as the face's own changes with its next glyph. A mask of another kind than *image.Alpha is not kept.
func (g *glyphKeep) keep(key glyphKey, whole image.Point, dr image.Rectangle, mask image.Image, maskp image.Point,
	advance fixed.Int26_6, ok bool) *glyphKept {
	// The mask is kept whether or not the face has the character: one it lacks (ok false) still comes
	// with its .notdef box to draw, and the callers draw whatever dr says, ok or not. Kept without its
	// mask, that box came back as a block filled solid.
	k := &glyphKept{dr: dr.Sub(whole), advance: advance, ok: ok}
	if !dr.Empty() {
		a, isAlpha := mask.(*image.Alpha)
		if !isAlpha {
			return nil
		}
		m := image.NewAlpha(image.Rect(0, 0, dr.Dx(), dr.Dy()))
		for y := 0; y < dr.Dy(); y++ {
			i := a.PixOffset(maskp.X, maskp.Y+y)
			copy(m.Pix[y*m.Stride:y*m.Stride+dr.Dx()], a.Pix[i:i+dr.Dx()])
		}
		k.mask = m
	} else if mask != nil {
		k.mask = image.NewAlpha(image.Rectangle{})
	}
	size := 0
	if k.mask != nil {
		size = len(k.mask.Pix)
	}
	if g.m == nil || len(g.m) >= glyphKeepMost || g.bytes+size > glyphKeepBytes {
		g.m, g.bytes = map[glyphKey]*glyphKept{}, 0
	}
	g.m[key] = k
	g.bytes += size
	return k
}

// glyphLocked is a glyphKeep with a lock of its own, for a face that has none (watched).
type glyphLocked struct {
	mu sync.Mutex
	glyphKeep
}

func (g *glyphLocked) glyph(f font.Face, dot fixed.Point26_6, r rune) (image.Rectangle, image.Image, image.Point, fixed.Int26_6, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.glyphKeep.glyph(f, dot, r)
}
