//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/color"
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// A skin pack's card (shadow, fill, texture, outline: cardTwo) is worked out a pixel at a time, and a
// page of them was most of a frame: on a Show 5 1st gen a drawn dashboard of a few tiles and a forecast
// took a whole core while a finger slid a tile's level, and the level lagged behind it. Measured with
// /run/techo5/profile, 61% of the cards' time was the shadow, 19% the texture and 17% the outline.
//
// The same card over the same pixels comes out the same, so each card is kept: the pixels it may
// touch (its patch) as they were before it was drawn, and as they were after. A card asked for again at
// the same place, of the same size, colors and skin, over the very same pixels, is the kept pixels
// copied back, byte for byte what drawing it would give. Anything else draws it as before and keeps the
// new one. Nothing is a guess: the pixels under it are compared whole, not by a hash.
//
// Not kept: a card over the frost (it reads the blur of the whole backdrop, not its patch), one with a
// glow (its light reaches past the patch), and one whose patch is larger than cardKeepMost.

// cardKeepBudget is the most the kept cards hold, before and after together, for one renderer: a Show
// 5 dashboard's cards are a few MB. Past it, the cards used longest ago are let go first.
const cardKeepBudget = 12 << 20

// cardKeepMost is the largest patch kept, in bytes: a card larger than a quarter of a Show 8's screen
// is drawn each time.
const cardKeepMost = 1280 * 800

type cardKey struct {
	patch, b    image.Rectangle
	rad, sk     float64
	px          int
	top, bottom color.RGBA
	rules       color.RGBA
	pack        *skinpack.Pack
	dark        bool
	backdrop    bool
}

type cardKept struct {
	before, after []byte
	used          uint64 // when it was last drawn, in cards drawn
}

type cardKeep struct {
	cards map[cardKey]*cardKept
	bytes int
	ticks uint64 // cards drawn, kept or not: the clock used goes by
	hits  uint64 // cards copied back rather than drawn
	off   bool   // drawn each time (the tests that check the kept cards against fresh ones)
}

// cardPatch is every pixel drawing p's card in b may touch, and no more: a patch that reached into the
// card above would take in what is drawn there (a tile's level, its words), and a slide there would
// leave the card below it never the same twice. The shadow, four steps out from the card dropped by
// its offset (cardTwoDraw); the fill, a pixel out either side (roundFill); the outline, a pixel out
// above and to the left and two below and to the right (roundStrokeF).
func (r *paint) cardPatch(b image.Rectangle, p *skinpack.Pack) image.Rectangle {
	patch := image.Rect(b.Min.X-1, b.Min.Y-1, b.Max.X+2, b.Max.Y+2)
	if p.Card.Shadow > 0 {
		grow := 4 * r.s(2)
		drop := b.Add(image.Pt(0, r.s(3)))
		patch = patch.Union(drop.Inset(-grow))
	}
	return patch.Intersect(r.dst.Rect)
}

// cardKeptDraw draws the card cardTwo draws from what is kept, or draws it and keeps it. It reports
// false for a card it does not keep, which cardTwo then draws itself.
func (r *paint) cardKeptDraw(b image.Rectangle, rad float64, top, bottom color.RGBA, p *skinpack.Pack) bool {
	if r.kept.off || r.frostPix != nil || (r.onBackdrop && p.Card.Glow > 0) {
		return false
	}
	patch := r.cardPatch(b, p)
	if patch.Empty() || patch.Dx()*patch.Dy()*4 > cardKeepMost {
		return false
	}
	key := cardKey{patch: patch, b: b, rad: rad, sk: r.sk(), px: r.s(100), top: top, bottom: bottom, rules: ember,
		pack: p, dark: dark(), backdrop: r.onBackdrop}
	r.kept.ticks++
	if k := r.kept.cards[key]; k != nil && patchIs(r.dst, patch, k.before) {
		patchPut(r.dst, patch, k.after)
		k.used = r.kept.ticks
		r.kept.hits++
		return true
	}
	before := patchGet(r.dst, patch)
	work := &image.RGBA{Pix: append([]byte(nil), before...), Stride: 4 * patch.Dx(), Rect: patch}
	dst := r.dst
	r.dst = work
	r.cardTwoDraw(b, rad, top, bottom, p)
	r.dst = dst
	patchPut(r.dst, patch, work.Pix)
	r.keepCard(key, &cardKept{before: before, after: work.Pix, used: r.kept.ticks})
	return true
}

// keepCard keeps k, first letting go of the cards used longest ago while the budget would be spent.
func (r *paint) keepCard(key cardKey, k *cardKept) {
	if r.kept.cards == nil {
		r.kept.cards = map[cardKey]*cardKept{}
	}
	if old := r.kept.cards[key]; old != nil {
		r.kept.bytes -= len(old.before) + len(old.after)
		delete(r.kept.cards, key)
	}
	size := len(k.before) + len(k.after)
	if size > cardKeepBudget {
		return
	}
	for r.kept.bytes+size > cardKeepBudget {
		var oldest cardKey
		var at uint64 = math.MaxUint64
		for kk, v := range r.kept.cards {
			if v.used < at {
				oldest, at = kk, v.used
			}
		}
		v := r.kept.cards[oldest]
		r.kept.bytes -= len(v.before) + len(v.after)
		delete(r.kept.cards, oldest)
	}
	r.kept.cards[key] = k
	r.kept.bytes += size
}

// patchGet copies the pixels of patch, inside dst, row after row.
func patchGet(dst *image.RGBA, patch image.Rectangle) []byte {
	w := 4 * patch.Dx()
	out := make([]byte, 0, w*patch.Dy())
	for y := patch.Min.Y; y < patch.Max.Y; y++ {
		i := dst.PixOffset(patch.Min.X, y)
		out = append(out, dst.Pix[i:i+w]...)
	}
	return out
}

// patchIs reports whether the pixels of patch in dst are px.
func patchIs(dst *image.RGBA, patch image.Rectangle, px []byte) bool {
	w := 4 * patch.Dx()
	if len(px) != w*patch.Dy() {
		return false
	}
	for y := patch.Min.Y; y < patch.Max.Y; y++ {
		i := dst.PixOffset(patch.Min.X, y)
		j := (y - patch.Min.Y) * w
		if !bytes.Equal(dst.Pix[i:i+w], px[j:j+w]) {
			return false
		}
	}
	return true
}

// patchPut writes px, as patchGet took it, back over patch in dst.
func patchPut(dst *image.RGBA, patch image.Rectangle, px []byte) {
	w := 4 * patch.Dx()
	for y := patch.Min.Y; y < patch.Max.Y; y++ {
		i := dst.PixOffset(patch.Min.X, y)
		j := (y - patch.Min.Y) * w
		copy(dst.Pix[i:i+w], px[j:j+w])
	}
}
