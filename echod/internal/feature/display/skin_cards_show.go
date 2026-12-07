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
		c = frostFill(c, p)
	}
	r.roundRect(b, k, c)
	if p.Card.Outline > 0 {
		r.roundStroke(b, float64(k), r.sk()*p.Card.Outline, ember)
	}
}

// frostFill is a frosted card's fill c, a color with its own opacity, made see-through by card.blur
// so the frost shows under it: c premultiplied, scaled.
func frostFill(c color.Color, p *skinpack.Pack) color.RGBA {
	k := 1 - frostAlpha*min(p.Card.Blur, 1)
	r, g, b, a := c.RGBA()
	return color.RGBA{uint8(float64(r>>8)*k + 0.5), uint8(float64(g>>8)*k + 0.5), uint8(float64(b>>8)*k + 0.5),
		uint8(float64(a>>8)*k + 0.5)}
}
