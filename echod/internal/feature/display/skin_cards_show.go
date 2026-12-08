//go:build !dot && !spot

package display

import (
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
	"image"
	"image/color"
	"math"
)

// cardRect draws a rounded card panel in b using roundRect and, when the active skin pack sets
// card fields, applies the pack's corner radius and outline while keeping the caller's fill color
// unchanged so translucent cards over photos or backdrops stay translucent. With no pack, or a
// pack whose card fields are all unset, it calls roundRect(b, k, c) directly.
func (r *renderer) cardRect(b image.Rectangle, k int, c color.Color) {
	p := skinPack()
	if p == nil || !cardHasLook(p.Card) {
		r.roundRect(b, k, c)
		return
	}
	if r.over.record || b.Empty() {
		return
	}
	if p.Card.RadiusSet {
		rad := max(int(math.Round(r.sk()*p.Card.Radius)), 0)
		k = min(rad, min(b.Dx(), b.Dy())/2)
	}
	if r.onBackdrop {
		r.cardGlow(b, float64(k), p)
	}
	if r.frost(b, float64(k)) {
		c = r.frostFill(b, float64(k), c, p)
	}
	r.roundRect(b, k, c)
	if p.Card.Outline > 0 {
		r.roundStroke(b, float64(k), r.sk()*p.Card.Outline, ember)
	}
}

// frostFill is a frosted card's fill c, a color with its own opacity, made see-through by card.blur
// so the frost in b rounded by rad shows under it, but no more than keeps the pack's words readable
// over that frost (frostReadable): c premultiplied, at the opacity found.
func (r *renderer) frostFill(b image.Rectangle, rad float64, c color.Color, p *skinpack.Pack) color.RGBA {
	cr, cg, cb, ca := c.RGBA()
	if ca == 0 {
		return color.RGBA{}
	}
	straight := color.RGBA{uint8(cr * 0xff / ca), uint8(cg * 0xff / ca), uint8(cb * 0xff / ca), 0xff}
	own := float64(ca) / 0xffff
	a := r.frostReadable(b, rad, straight, straight, p, own*(1-frostAlpha*min(p.Card.Blur, 1)))
	return color.RGBA{uint8(float64(straight.R)*a + 0.5), uint8(float64(straight.G)*a + 0.5),
		uint8(float64(straight.B)*a + 0.5), uint8(255*a + 0.5)}
}
