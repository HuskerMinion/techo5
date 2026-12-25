//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// Card looks and tile on-state styles from the active skin pack (lib/skinpack). When no skin pack
// is active, or the active pack leaves every card field unset, card calls roundFill unchanged so
// built-in skins and the default look stay byte-for-byte identical.

// cardTextures and skinBgImages keep the pictures of one pack only, the last drawn, so a pack let go
// (another skin, an add-on's new pack, an add-on removed) takes its pictures and its files with it:
// an add-on sending packs that differ each time costs one pack's pictures, not one for each.
// skinPicturesDrop lets them go at once when the skin or an add-on's pack changes.
type cardTexEntry struct {
	pack *skinpack.Pack
	name string
	img  *image.NRGBA
}

var cardTextures struct {
	mu   sync.Mutex
	last cardTexEntry
}

type skinBgEntry struct {
	pack *skinpack.Pack
	name string
	w, h int
	img  *image.RGBA
}

var skinBgImages struct {
	mu   sync.Mutex
	last skinBgEntry
}

// skinPicturesDrop lets the kept pack pictures go.
func skinPicturesDrop() {
	cardTextures.mu.Lock()
	cardTextures.last = cardTexEntry{}
	cardTextures.mu.Unlock()
	skinBgImages.mu.Lock()
	skinBgImages.last = skinBgEntry{}
	skinBgImages.mu.Unlock()
}

// cardHasLook reports whether c overrides any card rendering attribute.
func cardHasLook(c skinpack.Card) bool {
	return c.RadiusSet || c.Fill == "solid" || c.Fill == "gradient" || c.Fill == "texture" || c.Outline > 0 ||
		c.Shadow > 0 || c.Glow > 0 || c.Blur > 0
}

// cardRadius returns the corner radius to draw b with: the skin pack's scaled radius capped at
// half the card's shorter side when RadiusSet is true, else rad unchanged.
func (r *paint) cardRadius(b image.Rectangle, rad float64) float64 {
	p := skinPack()
	if p == nil || !p.Card.RadiusSet {
		return rad
	}
	cr := r.sk() * p.Card.Radius
	return min(cr, float64(min(b.Dx(), b.Dy()))/2)
}

// card draws a rounded single-color card panel in b using the active skin pack's card fields.
func (r *paint) card(b image.Rectangle, rad float64, c color.RGBA) {
	r.cardTwo(b, rad, c, c)
}

// cardTwo draws a rounded two-color card panel in b using the active skin pack's card fields
// (shadow, radius, fill solid/gradient/texture, and outline). With no pack, or a pack whose card
// fields are all unset, it calls roundFill(b, rad, top, bottom) directly so built-in skins and
// the default look stay byte-for-byte identical.
func (r *paint) cardTwo(b image.Rectangle, rad float64, top, bottom color.RGBA) {
	p := skinPack()
	if p == nil || !cardHasLook(p.Card) {
		r.roundFill(b, rad, top, bottom)
		return
	}
	if b.Empty() {
		return
	}
	if r.cardKeptDraw(b, rad, top, bottom, p) {
		return
	}
	r.cardTwoDraw(b, rad, top, bottom, p)
}

// cardTwoDraw is cardTwo's drawing of a skin pack's card, pixel by pixel (card_keep.go keeps what it
// draws).
func (r *paint) cardTwoDraw(b image.Rectangle, rad float64, top, bottom color.RGBA, p *skinpack.Pack) {
	rad = r.cardRadius(b, rad)
	if r.onBackdrop {
		r.cardGlow(b, rad, p)
	}
	frosted := r.frostPix != nil
	if p.Card.Shadow > 0 {
		drop := b.Add(image.Pt(0, r.s(3)))
		step := r.s(2)
		alpha := p.Card.Shadow * shadowAlpha() / 4
		black := color.RGBA{0, 0, 0, 255}
		// Under the card's own fill the shadow is never seen: roundFill paints every row of b solid
		// between its corners, over whatever is there. Over the frost the fill lets it through.
		var under image.Rectangle
		if !frosted {
			corner := min(int(math.Ceil(rad))+1, b.Dx()/2)
			under = image.Rect(b.Min.X+corner, b.Min.Y, b.Max.X-corner, b.Max.Y)
		}
		for i := 1; i <= 4; i++ {
			grow := i * step
			r.roundBlendBut(drop.Inset(-grow), rad+float64(grow), black, alpha, under)
		}
	}
	if frosted && r.frost(b, rad) {
		// The fill over the frost, see-through by as much. A texture is not laid over it: the fill is
		// made thick enough for the words over the frost (frostReadable), and a pattern laid on after
		// could take them under 4.5:1 again; the frost is the card's surface instead.
		bottom := bottom
		switch p.Card.Fill {
		case "gradient":
			bottom = rgb(p.Card.Gradient)
		case "solid":
			bottom = top
		}
		r.frostTint(b, rad, top, bottom, p)
		if p.Card.Outline > 0 {
			r.roundStroke(b, rad, r.sk()*p.Card.Outline, ember)
		}
		return
	}
	switch p.Card.Fill {
	case "gradient":
		r.roundFill(b, rad, top, rgb(p.Card.Gradient))
	case "solid":
		r.roundFill(b, rad, top, top)
	case "texture":
		r.roundFill(b, rad, top, bottom)
		if tex := cardTexture(p); tex != nil {
			r.cardTextureOverlay(b, rad, tex)
		}
	default:
		r.roundFill(b, rad, top, bottom)
	}
	if p.Card.Outline > 0 {
		r.roundStroke(b, rad, r.sk()*p.Card.Outline, ember)
	}
}

// skinBgImage decodes a skin pack's background image, crops it to cover a w-by-h canvas, and
// keeps the scaled RGBA image for the last pack, image name and screen size so it is scaled once.
func skinBgImage(p *skinpack.Pack, w, h int) *image.RGBA {
	if p == nil || p.Background.Kind != "image" || p.Background.Image == "" || w <= 0 || h <= 0 {
		return nil
	}
	skinBgImages.mu.Lock()
	defer skinBgImages.mu.Unlock()
	if e := skinBgImages.last; e.pack == p && e.name == p.Background.Image && e.w == w && e.h == h {
		return e.img
	}
	var out *image.RGBA
	if raw := p.Files[p.Background.Image]; len(raw) > 0 {
		if src, _, err := image.Decode(bytes.NewReader(raw)); err == nil && !src.Bounds().Empty() {
			// Over the pack's ground, as the readability check measured it: a see-through picture
			// drawn with draw.Src came out over black, dark under a light skin's dark words.
			dst := image.NewRGBA(image.Rect(0, 0, w, h))
			fillCanvas(dst, rgb(p.Colors.Ground))
			picscale.CatmullRom.Scale(dst, dst.Rect, src, cover(src.Bounds(), dst.Rect), draw.Over)
			out = dst
		}
	}
	skinBgImages.last = skinBgEntry{pack: p, name: p.Background.Image, w: w, h: h, img: out}
	return out
}

// cardTexture decodes a pack's card texture image once for the last pack and keeps it as NRGBA so
// pixels can be blended directly over a card's base fill.
func cardTexture(p *skinpack.Pack) *image.NRGBA {
	if p == nil || p.Card.Texture == "" {
		return nil
	}
	cardTextures.mu.Lock()
	defer cardTextures.mu.Unlock()
	if e := cardTextures.last; e.pack == p && e.name == p.Card.Texture {
		return e.img
	}
	var out *image.NRGBA
	if raw := p.Files[p.Card.Texture]; len(raw) > 0 {
		if src, _, err := image.Decode(bytes.NewReader(raw)); err == nil {
			sb := src.Bounds()
			if !sb.Empty() {
				nrgba := image.NewNRGBA(image.Rect(0, 0, sb.Dx(), sb.Dy()))
				draw.Draw(nrgba, nrgba.Bounds(), src, sb.Min, draw.Src)
				out = nrgba
			}
		}
	}
	cardTextures.last = cardTexEntry{pack: p, name: p.Card.Texture, img: out}
	return out
}

// cardTextureOverlay tiles tex from b's top-left corner at its own pixel size inside the rounded
// rectangle b of radius rad, blending with the corner anti-aliasing coverage and pixel alpha.
func (r *paint) cardTextureOverlay(b image.Rectangle, rad float64, tex *image.NRGBA) {
	tw, th := tex.Bounds().Dx(), tex.Bounds().Dy()
	if tw <= 0 || th <= 0 {
		return
	}
	x0, y0, x1, y1 := rectF(b)
	corner := min(int(math.Ceil(rad))+1, b.Dx()/2)
	area := b.Intersect(r.dst.Rect)
	for y := area.Min.Y; y < area.Max.Y; y++ {
		ty := (y - b.Min.Y) % th
		rowOff := ty * tex.Stride
		py := float64(y) + 0.5
		inCornerRow := y < b.Min.Y+corner || y >= b.Max.Y-corner
		for x := area.Min.X; x < area.Max.X; x++ {
			cov := 1.0
			if inCornerRow && (x < b.Min.X+corner || x >= b.Max.X-corner) {
				cov = clamp01(0.5 - rrDist(float64(x)+0.5, py, x0, y0, x1, y1, rad))
				if cov <= 0 {
					continue
				}
			}
			off := rowOff + ((x-b.Min.X)%tw)*4
			ta := tex.Pix[off+3]
			if ta == 0 {
				continue
			}
			tc := color.RGBA{tex.Pix[off], tex.Pix[off+1], tex.Pix[off+2], 255}
			r.blendAt(x, y, tc, cov*float64(ta)/255)
		}
	}
}

// roundBlend lays a rounded rectangle over the canvas in c at opacity alpha with anti-aliased
// corners. Each pixel in b is blended at most once.
func (r *paint) roundBlend(b image.Rectangle, rad float64, c color.RGBA, alpha float64) {
	r.roundBlendBut(b, rad, c, alpha, image.Rectangle{})
}

// roundBlendBut is roundBlend leaving the pixels of hole alone: what is drawn over them next covers
// each whole, whatever is under it, so blending them first would be work thrown away (a card's
// shadow under the card's own fill, cardTwoDraw).
//
// Inside the corners every pixel is blended at the same opacity, so it is looked up rather than
// worked out: blendLUT holds, for each of a pixel's 256 values, exactly what blendAt's arithmetic
// gives for it, worked out by that arithmetic once per call instead of three times per pixel.
func (r *paint) roundBlendBut(b image.Rectangle, rad float64, c color.RGBA, alpha float64, hole image.Rectangle) {
	if b.Empty() || alpha <= 0 {
		return
	}
	x0, y0, x1, y1 := rectF(b)
	rad = min(rad, float64(min(b.Dx(), b.Dy()))/2)
	corner := min(int(math.Ceil(rad))+1, b.Dx()/2)
	yMin := max(b.Min.Y, r.dst.Rect.Min.Y)
	yMax := min(b.Max.Y, r.dst.Rect.Max.Y)
	xLeftEnd := b.Min.X + corner
	xRightStart := b.Max.X - corner
	lut := blendLUT(c, alpha)
	for y := yMin; y < yMax; y++ {
		py := float64(y) + 0.5
		inCornerRow := y < b.Min.Y+corner || y >= b.Max.Y-corner
		if inCornerRow {
			for x := max(b.Min.X, r.dst.Rect.Min.X); x < min(xLeftEnd, r.dst.Rect.Max.X); x++ {
				if cov := clamp01(0.5 - rrDist(float64(x)+0.5, py, x0, y0, x1, y1, rad)); cov > 0 {
					r.blendAt(x, y, c, cov*alpha)
				}
			}
			r.blendRunBut(y, xLeftEnd, xRightStart, c, lut, hole)
			for x := max(xRightStart, r.dst.Rect.Min.X); x < min(b.Max.X, r.dst.Rect.Max.X); x++ {
				if cov := clamp01(0.5 - rrDist(float64(x)+0.5, py, x0, y0, x1, y1, rad)); cov > 0 {
					r.blendAt(x, y, c, cov*alpha)
				}
			}
			continue
		}
		r.blendRunBut(y, b.Min.X, b.Max.X, c, lut, hole)
	}
}

// blendTable is what blendAt makes of each value of one channel, for each of R, G and B, at one color
// and opacity; nil where the opacity covers whole (blendAt writes the color itself).
type blendTable *[3][256]uint8

// blendLUT works blendTable out with blendAt's own arithmetic, so a looked-up pixel is the same
// byte blendAt would have written.
func blendLUT(c color.RGBA, a float64) blendTable {
	if a >= 1 || a <= 0 {
		return nil
	}
	var t [3][256]uint8
	for v := range 256 {
		t[0][v] = uint8(float64(uint8(v))*(1-a) + float64(c.R)*a + 0.5)
		t[1][v] = uint8(float64(uint8(v))*(1-a) + float64(c.G)*a + 0.5)
		t[2][v] = uint8(float64(uint8(v))*(1-a) + float64(c.B)*a + 0.5)
	}
	return &t
}

// blendRunBut blends x0 up to x1 on row y as blendAt would at the opacity lut was made for (a nil lut:
// covered whole, c itself), on the canvas only, leaving out the part inside hole.
func (r *paint) blendRunBut(y, x0, x1 int, c color.RGBA, lut blendTable, hole image.Rectangle) {
	if y < hole.Min.Y || y >= hole.Max.Y || hole.Min.X >= x1 || hole.Max.X <= x0 {
		r.blendRun(y, x0, x1, c, lut)
		return
	}
	r.blendRun(y, x0, hole.Min.X, c, lut)
	r.blendRun(y, hole.Max.X, x1, c, lut)
}

func (r *paint) blendRun(y, x0, x1 int, c color.RGBA, lut blendTable) {
	if lut == nil {
		r.span(y, x0, x1, c)
		return
	}
	if y < r.dst.Rect.Min.Y || y >= r.dst.Rect.Max.Y {
		return
	}
	x0, x1 = max(x0, r.dst.Rect.Min.X), min(x1, r.dst.Rect.Max.X)
	if x0 >= x1 {
		return
	}
	row := r.dst.Pix[r.dst.PixOffset(x0, y):r.dst.PixOffset(x1, y)]
	t := lut
	for i := 0; i+3 < len(row); i += 4 {
		p := row[i : i+4 : i+4]
		p[0], p[1], p[2], p[3] = t[0][p[0]], t[1][p[1]], t[2][p[2]], 255
	}
}

// roundFillClip fills the part of rounded rectangle b to the left of maxX in c, preserving b's
// anti-aliased corners and leaving a clean vertical edge at maxX.
func (r *paint) roundFillClip(b image.Rectangle, rad float64, maxX int, c color.RGBA) {
	if b.Empty() || maxX <= b.Min.X {
		return
	}
	if maxX >= b.Max.X {
		r.roundFill(b, rad, c, c)
		return
	}
	x0, y0, x1, y1 := rectF(b)
	rad = min(rad, float64(min(b.Dx(), b.Dy()))/2)
	corner := min(int(math.Ceil(rad))+1, b.Dx()/2)
	yMin := max(b.Min.Y, r.dst.Rect.Min.Y)
	yMax := min(b.Max.Y, r.dst.Rect.Max.Y)
	for y := yMin; y < yMax; y++ {
		py := float64(y) + 0.5
		inCornerRow := y < b.Min.Y+corner || y >= b.Max.Y-corner
		leftEnd := min(b.Min.X+corner, maxX)
		if inCornerRow {
			for x := b.Min.X; x < leftEnd; x++ {
				r.blendAt(x, y, c, clamp01(0.5-rrDist(float64(x)+0.5, py, x0, y0, x1, y1, rad)))
			}
		} else {
			r.span(y, b.Min.X, leftEnd, c)
		}
		midEnd := min(b.Max.X-corner, maxX)
		if midEnd > leftEnd {
			r.span(y, leftEnd, midEnd, c)
		}
		if maxX > b.Max.X-corner {
			rightStart := max(b.Max.X-corner, leftEnd)
			if inCornerRow {
				for x := rightStart; x < maxX; x++ {
					r.blendAt(x, y, c, clamp01(0.5-rrDist(float64(x)+0.5, py, x0, y0, x1, y1, rad)))
				}
			} else {
				r.span(y, rightStart, maxX, c)
			}
		}
	}
}

// tileOnColor returns the active color for tile t: its own color when set, else pal.active.
func tileOnColor(t dashboard.Tile, pal dashPal) color.RGBA {
	if t.Color.A != 0 {
		return t.Color
	}
	return pal.active
}

// readableOnTint mixes base toward onCol by amount, stepping back in 0.05 increments until ink
// reads at 4.5:1 contrast or better on the resulting fill.
func readableOnTint(base, onCol, ink color.RGBA, amount float64) color.RGBA {
	for amount > 0 && colorContrast(ink, lerp(base, onCol, amount)) < 4.5 {
		amount = max(amount-0.05, 0)
	}
	return lerp(base, onCol, amount)
}

// drawTileCard draws a drawn dashboard tile's card and, when the tile is on and not gone, applies
// the active skin pack's on style (fill, outline, glow, or brightness). With no pack or a pack
// that sets none of colors.card, colors.on, or on.style, it keeps tileCard unchanged.
func (r *paint) drawTileCard(b image.Rectangle, t dashboard.Tile, pal dashPal, sliding bool, nameInk color.RGBA) {
	if !t.On || t.Gone {
		r.card(b, pal.rad, pal.card)
		return
	}
	p := skinPack()
	if p == nil || (!p.Colors.CardSet && !p.Colors.OnSet && p.On.Style == "") {
		r.card(b, pal.rad, tileCard(t, pal))
		return
	}
	onCol := tileOnColor(t, pal)
	style := p.On.Style
	if style == "brightness" && (t.Adjust == nil || t.Adjust.Max <= t.Adjust.Min) {
		style = "fill"
	}
	switch style {
	case "outline":
		r.card(b, pal.rad, pal.card)
		r.roundStroke(b, r.cardRadius(b, pal.rad), r.sf(2), onCol)
	case "glow":
		effRad := r.cardRadius(b, pal.rad)
		grows := [3]int{r.s(2), r.s(4), r.s(6)}
		alphas := [3]float64{0.18, 0.10, 0.05}
		for i, grow := range grows {
			r.roundBlend(b.Inset(-grow), effRad+float64(grow), onCol, alphas[i])
		}
		r.card(b, pal.rad, readableOnTint(pal.card, onCol, nameInk, tileOnTint))
	case "brightness":
		r.card(b, pal.rad, pal.card)
		if !sliding {
			a := t.Adjust
			frac := min(max((a.Value-a.Min)/(a.Max-a.Min), 0), 1)
			fillW := int(float64(b.Dx()) * frac)
			if fillW > 0 {
				effRad := r.cardRadius(b, pal.rad)
				fill := readableOnTint(pal.card, onCol, nameInk, 0.35)
				r.roundFillClip(b, effRad, b.Min.X+fillW, fill)
				if p.Card.Outline > 0 {
					r.roundStroke(b, effRad, r.sk()*p.Card.Outline, ember)
				}
			}
		}
	default:
		r.card(b, pal.rad, readableOnTint(pal.card, onCol, nameInk, tileOnTint))
	}
}
