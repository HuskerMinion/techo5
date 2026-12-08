//go:build !dot

package display

import (
	"image"
	"image/color"
	"math"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// Frosted glass and glow for a skin pack's cards (card.blur, card.glow), drawn on the cores for every
// screen: a card that sits on the backdrop (the home clock's panels, the drawn dashboard's tiles)
// shows what is behind it blurred, under its fill made see-through by as much, and a glow is a soft
// light of the accent around it. Cards drawn over a page (drawers, sheets, a card that comes up) keep
// their plain fill: what is behind them moves with every page.
//
// The backdrop is blurred whole, once, as soon as it is drawn (frostBegin), and each frosted card
// copies its part: a dashboard scrolled finds its tiles' frost where it was. The blur is kept while
// the backdrop stays the same, so the clock, drawn again once a minute over it, does not blur it
// again; a backdrop that moves a little (clouds drifting across the weather art, rain over it) is
// blurred again at most every frostRefresh, and one that changes past frostStale (another photo) at
// once. A blur is a quarter-size box blur, three passes, laid back at full size between its pixels.
//
// No skin depends on it to be read. The validator holds every word color to the card's own colors,
// but the backdrop under a card may be a picture it never saw (the house's photos, the weather art),
// so each card's fill is laid over its frost no thinner than keeps the pack's words at 4.5:1 on the
// mix (frostReadable): over a dark photo a light card thickens, and at worst is its own solid fill,
// which the validator checked.

// frostSamples is how many points of the backdrop it is compared at, each way.
const frostSamples = 32

// frostStale is the mean change, of the samples' 0 to 255 channels, under which the blur kept is
// still the backdrop's: clouds drifting, rain falling; and frostRefresh how often it is blurred again
// all the same.
const (
	frostStale   = 6
	frostRefresh = 10 * time.Second
)

// frostAlpha is how much less of a frosted card's fill is laid over its frost, at card.blur 1: the
// fill is drawn at 1 - frostAlpha*blur of its own opacity.
const frostAlpha = 0.45

// frostKept is the backdrop's blur, the one kept: its size, reach and samples, when it was made, and
// its pixels, RGBA at the canvas's size.
type frostKept struct {
	size    image.Point
	radius  int
	samples []uint8
	at      time.Time
	pix     []uint8
	fills   map[frostFillKey]float64 // frosted cards' fills worked out over it (frostReadable), under frostMu
}

var (
	frostMu   sync.Mutex
	frostLast *frostKept
	frostNow  = time.Now // for tests
)

// frostRadius is the blur's reach for card.blur amount, in this screen's pixels.
func (r *paint) frostRadius(amount float64) int {
	return max(int(math.Round(amount*float64(r.s(28)))), 0)
}

// frostBegin marks the cards drawn next as sitting on the backdrop drawn so far, which they glow
// over and, when the skin's cards are frosted, show blurred; frostEnd ends it.
func (r *paint) frostBegin() {
	r.frostPix, r.frostKept = nil, nil
	r.onBackdrop = !r.over.record
	p := skinPack()
	if p == nil || p.Card.Blur <= 0 || r.over.record || r.round {
		return
	}
	if radius := r.frostRadius(p.Card.Blur); radius >= 2 {
		r.frostKept = frostKeep(r.dst, radius)
		r.frostPix = r.frostKept.pix
	}
}

func (r *paint) frostEnd() { r.frostPix, r.frostKept, r.onBackdrop = nil, nil, false }

// frost lays the backdrop's blur inside the rounded rectangle b of corner radius rad, between
// frostBegin and frostEnd, and answers whether it did.
func (r *paint) frost(b image.Rectangle, rad float64) bool {
	pix := r.frostPix
	dw := r.dst.Rect.Dx()
	if pix == nil || r.over.record || len(pix) != dw*r.dst.Rect.Dy()*4 {
		return false
	}
	// The card's shape is b's, drawn only where the screen is: a tile scrolled half off keeps its
	// corners where they are, off the screen.
	x0, y0, x1, y1 := rectF(b)
	rad = min(rad, float64(min(b.Dx(), b.Dy()))/2)
	corner := int(math.Ceil(rad)) + 1
	area := b.Intersect(r.dst.Rect)
	if area.Empty() {
		return false
	}
	for y := area.Min.Y; y < area.Max.Y; y++ {
		o := r.dst.PixOffset(area.Min.X, y)
		po := ((y-r.dst.Rect.Min.Y)*dw + area.Min.X - r.dst.Rect.Min.X) * 4 // the same pixel in pix
		edge := y < b.Min.Y+corner || y >= b.Max.Y-corner
		// The columns, of area's, clear of b's corners: copied whole on a row clear of them too.
		mid0 := max(b.Min.X+corner, area.Min.X) - area.Min.X
		mid1 := min(b.Max.X-corner, area.Max.X) - area.Min.X
		if !edge && mid1 > mid0 {
			copy(r.dst.Pix[o+4*mid0:o+4*mid1], pix[po+4*mid0:po+4*mid1])
		}
		for x := 0; x < area.Dx(); x++ {
			if !edge && x == mid0 && mid1 > mid0 {
				x = mid1 - 1 // the middle is copied
				continue
			}
			cov := clamp01(0.5 - rrDist(float64(area.Min.X+x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad))
			if cov <= 0 {
				continue
			}
			i, j := o+4*x, po+4*x
			for k := 0; k < 3; k++ {
				r.dst.Pix[i+k] = uint8(float64(r.dst.Pix[i+k])*(1-cov) + float64(pix[j+k])*cov + 0.5)
			}
		}
	}
	return true
}

// frostTint lays a frosted card's fill over its frost: top to bottom down b, rounded by rad, at
// 1 - frostAlpha*blur of its opacity.
func (r *paint) frostTint(b image.Rectangle, rad float64, top, bottom color.RGBA, p *skinpack.Pack) {
	rad = max(0, min(rad, float64(min(b.Dx(), b.Dy()))/2))
	a := r.frostReadable(b, rad, top, bottom, p, 1-frostAlpha*min(p.Card.Blur, 1))
	x0, y0, x1, y1 := rectF(b)
	corner := min(int(math.Ceil(rad))+1, b.Dx()/2)
	for y := max(b.Min.Y, r.dst.Rect.Min.Y); y < min(b.Max.Y, r.dst.Rect.Max.Y); y++ {
		c := lerp(top, bottom, clamp01((float64(y)-y0)/(y1-y0)))
		for x := b.Min.X; x < b.Min.X+corner; x++ {
			r.blendAt(x, y, c, a*clamp01(0.5-rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)))
		}
		for x := b.Max.X - corner; x < b.Max.X; x++ {
			r.blendAt(x, y, c, a*clamp01(0.5-rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)))
		}
		r.blendSpan(y, max(b.Min.X+corner, r.dst.Rect.Min.X), min(b.Max.X-corner, r.dst.Rect.Max.X), c, a)
	}
}

// frostReadMin is the contrast the pack's words keep on a frosted card, as the validator holds them to
// on a plain one.
const frostReadMin = 4.5

// frostFillKey is what a frosted card's fill was worked out for: its place, corner radius, colors,
// pack and opacity before the check. Kept with the blur it was worked out over (frostKept.fills),
// so a card drawn again over the same blur, as on every frame of a dashboard, is not measured again.
type frostFillKey struct {
	b           image.Rectangle
	rad         float64
	top, bottom color.RGBA
	pack        *skinpack.Pack
	a           float64
}

// frostFillsMax bounds the fills kept with one blur: a dashboard scrolled draws its tiles at new
// places, each a new key, until the blur is made again.
const frostFillsMax = 256

// linear is each 0 to 255 channel value in linear light, for relative luminance (WCAG) without a
// power for each pixel measured.
var linear = func() (t [256]float64) {
	for i := range t {
		f := float64(i) / 255
		if f <= 0.03928 {
			t[i] = f / 12.92
		} else {
			t[i] = math.Pow((f+0.055)/1.055, 2.4)
		}
	}
	return t
}()

// relLum is c's relative luminance, 0 for black to 1 for white, as palette.Contrast works it out.
func relLum(c color.RGBA) float64 {
	return 0.2126*linear[c.R] + 0.7152*linear[c.G] + 0.0722*linear[c.B]
}

// frostReadable is the fill's opacity over the frost in b rounded by rad, from a up, at which every
// word color of the pack reads at frostReadMin on the mix of the fill and the frost, measured at a
// grid of points inside the rounded card: a, or more, or 1 (the fill alone, which the validator
// checked). The answer is kept with the blur in force, for as long as it is kept.
func (r *paint) frostReadable(b image.Rectangle, rad float64, top, bottom color.RGBA, p *skinpack.Pack, a float64) float64 {
	area := b.Intersect(r.dst.Rect)
	if area.Empty() {
		return a
	}
	rad = max(0, min(rad, float64(min(b.Dx(), b.Dy()))/2))
	key := frostFillKey{b: b, rad: rad, top: top, bottom: bottom, pack: p, a: a}
	k := r.frostKept
	if k != nil {
		frostMu.Lock()
		got, ok := k.fills[key]
		frostMu.Unlock()
		if ok {
			return got
		}
	}
	got := r.frostMeasure(area, b, rad, top, bottom, p, a)
	if k != nil {
		frostMu.Lock()
		if k.fills == nil || len(k.fills) >= frostFillsMax {
			k.fills = map[frostFillKey]float64{}
		}
		k.fills[key] = got
		frostMu.Unlock()
	}
	return got
}

// frostMeasure is frostReadable's measure, over the part of b on the screen inside its rounded
// corners of radius rad. Points outside the rounded rectangle are skipped so a dark backdrop,
// shadow or glow in the corners does not push the fill toward opaque; if every point would be
// excluded, the center samples are kept.
func (r *paint) frostMeasure(area, b image.Rectangle, rad float64, top, bottom color.RGBA, p *skinpack.Pack, a float64) float64 {
	words := [...]float64{relLum(rgb(p.Colors.Text)), relLum(rgb(p.Colors.Dim)), relLum(rgb(p.Colors.Accent))}
	const grid = 8
	type spot struct{ fill, under color.RGBA }
	var buf [grid * grid]spot
	spots := buf[:0]
	x0, y0, x1, y1 := rectF(b)
	for j := range grid {
		y := area.Min.Y + (2*j+1)*area.Dy()/(2*grid)
		fill := lerp(top, bottom, clamp01((float64(y)-y0)/(y1-y0)))
		for i := range grid {
			x := area.Min.X + (2*i+1)*area.Dx()/(2*grid)
			if rad > 0 && rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad) > 0 {
				continue
			}
			spots = append(spots, spot{fill, r.dst.RGBAAt(x, y)})
		}
	}
	if len(spots) == 0 {
		for j := grid/2 - 1; j <= grid/2; j++ {
			y := area.Min.Y + (2*j+1)*area.Dy()/(2*grid)
			fill := lerp(top, bottom, clamp01((float64(y)-y0)/(y1-y0)))
			for i := grid/2 - 1; i <= grid/2; i++ {
				x := area.Min.X + (2*i+1)*area.Dx()/(2*grid)
				spots = append(spots, spot{fill, r.dst.RGBAAt(x, y)})
			}
		}
	}
	readable := func(a float64) bool {
		for _, s := range spots {
			m := relLum(lerp(s.under, s.fill, a))
			for _, w := range words {
				hi, lo := max(w, m), min(w, m)
				if (hi+0.05)/(lo+0.05) < frostReadMin {
					return false
				}
			}
		}
		return true
	}
	for ; a < 1; a = min(a+0.05, 1) {
		if readable(a) {
			return a
		}
	}
	return 1
}

// cardGlow lays the accent's soft light around b for card.glow, before the card is drawn over it.
func (r *paint) cardGlow(b image.Rectangle, rad float64, p *skinpack.Pack) {
	if p == nil || p.Card.Glow <= 0 || r.over.record || b.Empty() {
		return
	}
	r.glassGlow(b, min(rad, float64(min(b.Dx(), b.Dy()))/2), r.sf(16), rgb(p.Colors.Accent), 0.55*min(p.Card.Glow, 1))
}

// frostFor is the blur of dst by radius: the one kept, while dst has not changed past frostStale
// since and it is under frostRefresh old, else made now.
func frostFor(dst *image.RGBA, radius int) []uint8 { return frostKeep(dst, radius).pix }

// frostKeep is frostFor's blur with what is kept with it.
func frostKeep(dst *image.RGBA, radius int) *frostKept {
	samples := frostSample(dst)
	now := frostNow()
	size := dst.Rect.Size()
	frostMu.Lock()
	k := frostLast
	frostMu.Unlock()
	if k != nil && k.size == size && k.radius == radius && frostSame(k.samples, samples) && now.Sub(k.at) < frostRefresh {
		return k
	}
	k = &frostKept{size: size, radius: radius, samples: samples, at: now, pix: blurUnder(dst, dst.Rect, radius)}
	frostMu.Lock()
	frostLast = k
	frostMu.Unlock()
	return k
}

// frostDrop lets the kept blur go, when the skin changes.
func frostDrop() {
	frostMu.Lock()
	frostLast = nil
	frostMu.Unlock()
}

// frostSample is dst at frostSamples^2 points, their RGB.
func frostSample(dst *image.RGBA) []uint8 {
	b := dst.Rect
	out := make([]uint8, 0, frostSamples*frostSamples*3)
	for j := 0; j < frostSamples; j++ {
		y := b.Min.Y + (2*j+1)*b.Dy()/(2*frostSamples)
		for i := 0; i < frostSamples; i++ {
			x := b.Min.X + (2*i+1)*b.Dx()/(2*frostSamples)
			o := dst.PixOffset(x, y)
			out = append(out, dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2])
		}
	}
	return out
}

// frostSame is whether two samples of a backdrop differ by under frostStale on average.
func frostSame(a, b []uint8) bool {
	if len(a) != len(b) {
		return false
	}
	sum := 0
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		sum += d
	}
	return sum < frostStale*len(a)
}

// blurUnder blurs dst under b by radius: the area around b, as far as the blur reaches and dst goes,
// averaged down to a quarter in each direction, box-blurred three times (near enough a Gaussian), and
// sampled back up between its pixels at b's size. The answer is b's RGBA, opaque, laid out as dst's
// Pix when b is dst's whole Rect. Down and up are whole rows at a time, in integers: they are what
// costs, a full screen of pixels each.
func blurUnder(dst *image.RGBA, b image.Rectangle, radius int) []uint8 {
	const f = 4
	area := b.Inset(-radius).Intersect(dst.Rect)
	sw, sh := (area.Dx()+f-1)/f, (area.Dy()+f-1)/f
	if sw < 2 || sh < 2 || b.Empty() {
		return nil
	}
	// Down: each small pixel the mean of the f*f (fewer at the edge) under it.
	small := make([]float32, sw*sh*3)
	sums := make([]uint32, sw*3)
	for sy := 0; sy < sh; sy++ {
		clear(sums)
		yA, yB := area.Min.Y+sy*f, min(area.Min.Y+(sy+1)*f, area.Max.Y)
		for y := yA; y < yB; y++ {
			row := dst.Pix[dst.PixOffset(area.Min.X, y):]
			for x := 0; x < area.Dx(); x++ {
				o, k := x*4, x/f*3
				sums[k] += uint32(row[o])
				sums[k+1] += uint32(row[o+1])
				sums[k+2] += uint32(row[o+2])
			}
		}
		out := small[sy*sw*3:]
		for sx := 0; sx < sw; sx++ {
			n := float32((yB - yA) * (min(area.Min.X+(sx+1)*f, area.Max.X) - (area.Min.X + sx*f)))
			out[sx*3], out[sx*3+1], out[sx*3+2] = float32(sums[sx*3])/n, float32(sums[sx*3+1])/n, float32(sums[sx*3+2])/n
		}
	}
	// Three box passes each way; their variances add up to the blur's, so each is a third of it.
	sr := max(int(math.Round(float64(radius)/f/math.Sqrt(3))), 1)
	boxBlur(small, make([]float32, len(small)), sw, sh, sr) // turn_draw.go's

	// Up, bilinear, at b's pixels: each column's two small pixels and weight worked out once, each
	// output row's two small rows mixed into one first, in 8.8 fixed point.
	type col struct{ a, b, t int32 }
	cols := make([]col, b.Dx())
	for x := range cols {
		fx := (float64(b.Min.X+x-area.Min.X)+0.5)/f - 0.5
		x0 := min(max(int(math.Floor(fx)), 0), sw-1)
		cols[x] = col{int32(x0 * 3), int32(min(x0+1, sw-1) * 3), int32(min(max(fx-float64(x0), 0), 1)*256 + 0.5)}
	}
	mixed := make([]int32, sw*3)
	out := make([]uint8, b.Dx()*b.Dy()*4)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		fy := (float64(y-area.Min.Y)+0.5)/f - 0.5
		y0 := min(max(int(math.Floor(fy)), 0), sh-1)
		y1 := min(y0+1, sh-1)
		ty := float32(min(max(fy-float64(y0), 0), 1))
		r0, r1 := small[y0*sw*3:(y0+1)*sw*3], small[y1*sw*3:(y1+1)*sw*3]
		for i := range mixed {
			mixed[i] = int32((r0[i] + (r1[i]-r0[i])*ty) * 256)
		}
		o := (y - b.Min.Y) * b.Dx() * 4
		for _, c := range cols {
			for k := int32(0); k < 3; k++ {
				p, q := mixed[c.a+k], mixed[c.b+k]
				v := (p*256 + (q-p)*c.t + 1<<15) >> 16
				out[o+int(k)] = uint8(min(max(v, 0), 255))
			}
			out[o+3] = 255
			o += 4
		}
	}
	return out
}
