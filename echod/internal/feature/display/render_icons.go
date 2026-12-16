//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// Weather icons, drawn rather than shipped: a sun, a moon, clouds, rain, snow, a bolt, fog,
// composed from discs, rounded blocks and strokes so they scale to any size on the panel.
var (
	sunGold   = color.RGBA{0xf2, 0xb1, 0x3c, 0xff}
	sunPale   = color.RGBA{0xf7, 0xd0, 0x7a, 0xff}
	sunDeep   = color.RGBA{0x95, 0x5f, 0x0e, 0xff} // sunPale's words on a light theme's ground
	cloudGray = color.RGBA{0xb8, 0xc0, 0xc8, 0xff}
	cloudDark = color.RGBA{0x7c, 0x86, 0x90, 0xff}
	rainBlue  = color.RGBA{0x6f, 0xa8, 0xdc, 0xff}
	snowWhite = color.RGBA{0xe8, 0xf0, 0xf8, 0xff}
	boltGold  = color.RGBA{0xff, 0xd2, 0x4d, 0xff}
	moonPale  = color.RGBA{0xd8, 0xdc, 0xe4, 0xff}
)

// The same on a light theme. The colors above are made for a dark ground: on Paper's or Linen's the
// sun and the cloud were 1.5:1, the rain 2.1:1 and the snow no more than the ground itself. Each has
// a deeper one of its own hue, 3:1 or better on either ground, and the rain, which is also the
// color of words, 4.5:1.
var (
	sunGoldDeep   = color.RGBA{0xa8, 0x70, 0x08, 0xff}
	sunRayDeep    = color.RGBA{0xb0, 0x7a, 0x10, 0xff}
	cloudGrayDeep = color.RGBA{0x78, 0x83, 0x8d, 0xff}
	cloudDarkDeep = color.RGBA{0x5a, 0x64, 0x6e, 0xff}
	rainBlueDeep  = color.RGBA{0x2c, 0x69, 0xa2, 0xff}
	snowDeep      = color.RGBA{0x5a, 0x8a, 0xb4, 0xff}
	boltDeep      = color.RGBA{0xa9, 0x7a, 0x00, 0xff}
	moonDeep      = color.RGBA{0x76, 0x7c, 0x8e, 0xff}
)

// skyInk is one of the weather's colors as the theme in force needs it: pale on a dark ground, deep on
// a light one. Over a photo a light theme is drawn as a dark one (onPhoto), and takes the pale ones.
func skyInk(pale, deep color.RGBA) color.RGBA {
	if dark() {
		return pale
	}
	return deep
}

func sunInk() color.RGBA       { return skyInk(sunGold, sunGoldDeep) }
func sunRayInk() color.RGBA    { return skyInk(sunPale, sunRayDeep) }
func cloudInk() color.RGBA     { return skyInk(cloudGray, cloudGrayDeep) }
func cloudDarkInk() color.RGBA { return skyInk(cloudDark, cloudDarkDeep) }
func rainInk() color.RGBA      { return skyInk(rainBlue, rainBlueDeep) }
func snowInk() color.RGBA      { return skyInk(snowWhite, snowDeep) }
func boltInk() color.RGBA      { return skyInk(boltGold, boltDeep) }
func moonInk() color.RGBA      { return skyInk(moonPale, moonDeep) }

// faded runs paint onto a scratch layer and lays it over the canvas at the given opacity (0–255),
// for a picture that sits behind the page rather than on it.
func (r *renderer) faded(alpha uint8, paint func()) {
	real := r.dst
	layer := image.NewRGBA(real.Bounds())
	r.dst = layer
	paint()
	r.dst = real
	draw.DrawMask(real, real.Bounds(), layer, image.Point{}, image.NewUniform(color.Alpha{A: alpha}), image.Point{}, draw.Over)
}

// disc fills a circle.
func (r *renderer) disc(cx, cy, rad int, c color.Color) {
	src := image.NewUniform(c)
	for y := -rad; y <= rad; y++ {
		half := int(math.Sqrt(float64(rad*rad - y*y)))
		draw.Draw(r.dst, image.Rect(cx-half, cy+y, cx+half+1, cy+y+1), src, image.Point{}, draw.Over)
	}
}

// stroke draws a line of a given thickness, sampled per pixel — short lines only.
func (r *renderer) stroke(x0, y0, x1, y1, thick int, c color.Color) {
	dx, dy := float64(x1-x0), float64(y1-y0)
	n := int(math.Max(math.Abs(dx), math.Abs(dy)))
	if n == 0 {
		n = 1
	}
	for i := 0; i <= n; i++ {
		t := float64(i) / float64(n)
		r.disc(x0+int(dx*t), y0+int(dy*t), thick/2, c)
	}
}

// cloud is the classic shape: three discs on a rounded base, its bottom edge at y, width w. The
// base runs between the two lower discs' centers, so the right disc rounds the cloud's end.
func (r *renderer) cloud(cx, y, w int, c color.Color) {
	h := w / 3
	r.disc(cx-w/4, y-h/2, h/2, c)
	r.disc(cx+w/6, y-h/2, h*2/3, c)
	r.disc(cx-w/16, y-h*5/6, h*3/5, c)
	washOver(r.dst, image.Rect(cx-w/4, y-h/2, cx+w/6, y), c)
}

func (r *renderer) sun(cx, cy, rad int) {
	for i := 0; i < 8; i++ {
		a := float64(i) * math.Pi / 4
		x0 := cx + int(float64(rad)*1.35*math.Cos(a))
		y0 := cy + int(float64(rad)*1.35*math.Sin(a))
		x1 := cx + int(float64(rad)*1.8*math.Cos(a))
		y1 := cy + int(float64(rad)*1.8*math.Sin(a))
		r.stroke(x0, y0, x1, y1, max(rad/5, 2), sunRayInk())
	}
	r.disc(cx, cy, rad, sunInk())
}

// moon is a crescent: the disc with a second one, up and to the right, taken out of it. Taken out row
// by row rather than painted over in the ground's color, so it is a crescent over a photo or a panel too.
func (r *renderer) moon(cx, cy, rad int) {
	src := image.NewUniform(moonInk())
	kx, ky, krad := cx+rad/2, cy-rad/3, rad*4/5
	for y := -rad; y <= rad; y++ {
		half := int(math.Sqrt(float64(rad*rad - y*y)))
		a, b := cx-half, cx+half+1
		ka, kb := b, b // the cut's span on this row, none by default
		if dy := cy + y - ky; dy >= -krad && dy <= krad {
			kh := int(math.Sqrt(float64(krad*krad - dy*dy)))
			ka, kb = kx-kh, kx+kh+1
		}
		// (image.Rect would put a span that ends before it starts the other way round: drawn only if not.)
		if e := min(b, ka); e > a {
			draw.Draw(r.dst, image.Rect(a, cy+y, e, cy+y+1), src, image.Point{}, draw.Over)
		}
		if f := max(a, kb); b > f {
			draw.Draw(r.dst, image.Rect(f, cy+y, b, cy+y+1), src, image.Point{}, draw.Over)
		}
	}
}

func (r *renderer) drops(cx, y, w int, c color.Color, n int) {
	for i := 0; i < n; i++ {
		x := cx - w/3 + i*(w*2/3)/max(n-1, 1)
		r.stroke(x+r.s(4), y+r.s(4), x-r.s(2), y+w/5, max(w/16, r.s(2)), c)
	}
}

func (r *renderer) flakes(cx, y, w int) {
	for i := 0; i < 3; i++ {
		x := cx - w/3 + i*(w/3)
		r.disc(x, y+w/8+(i%2)*w/12, max(w/14, 2), snowInk())
	}
}

func (r *renderer) bolt(cx, y, w int) {
	s := w / 5
	r.stroke(cx+s/2, y-s/2, cx-s/2, y+s, max(s/3, 2), boltInk())
	r.stroke(cx-s/2, y+s, cx+s/2, y+s, max(s/3, 2), boltInk())
	r.stroke(cx+s/2, y+s, cx-s/3, y+s*5/2, max(s/3, 2), boltInk())
}

func (r *renderer) fog(cx, y, w int) {
	for i := 0; i < 3; i++ {
		yy := y - w/6 + i*(w/8)
		r.stroke(cx-w/2, yy, cx+w/2, yy, max(w/18, 2), cloudInk())
	}
}

// weatherIcon draws Home Assistant's condition centered at cx, cy in a box about size across.
func (r *renderer) weatherIcon(cond string, cx, cy, size int) {
	w := size
	switch cond {
	case "sunny":
		r.sun(cx, cy, w/4)
	case "clear-night":
		r.moon(cx, cy, w/4)
	case "partlycloudy":
		r.sun(cx-w/6, cy-w/6, w/6)
		r.cloud(cx+w/12, cy+w/4, w*3/4, cloudInk())
	case home.PartlyCloudyNight:
		r.moon(cx-w/6, cy-w/6, w/5)
		r.cloud(cx+w/12, cy+w/4, w*3/4, cloudInk())
	case "cloudy":
		r.cloud(cx, cy+w/4, w, cloudInk())
	case "rainy":
		r.cloud(cx, cy+w/8, w*4/5, cloudInk())
		r.drops(cx, cy+w/6, w*4/5, rainInk(), 3)
	case "pouring":
		r.cloud(cx, cy+w/8, w*4/5, cloudDarkInk())
		r.drops(cx, cy+w/6, w*4/5, rainInk(), 5)
	case "lightning", "lightning-rainy":
		r.cloud(cx, cy+w/8, w*4/5, cloudDarkInk())
		r.bolt(cx, cy+w/5, w)
		if cond == "lightning-rainy" {
			r.drops(cx+w/4, cy+w/6, w/2, rainInk(), 2)
		}
	case "snowy", "snowy-rainy":
		r.cloud(cx, cy+w/8, w*4/5, cloudInk())
		r.flakes(cx, cy+w/6, w*4/5)
		if cond == "snowy-rainy" {
			r.drops(cx+w/4, cy+w/6, w/3, rainInk(), 2)
		}
	case "fog":
		r.cloud(cx, cy, w*3/4, cloudInk())
		r.fog(cx, cy+w/4, w)
	case "hail":
		r.cloud(cx, cy+w/8, w*4/5, cloudDarkInk())
		r.flakes(cx, cy+w/6, w*4/5)
	case "windy", "windy-variant":
		r.cloud(cx, cy+w/8, w*3/4, cloudInk())
		r.fog(cx+w/6, cy+w/3, w*3/4)
	case "exceptional":
		r.disc(cx, cy, w/4, boltInk())
	case "", "unknown", "unavailable":
		return
	default:
		r.cloud(cx, cy+w/4, w, cloudInk())
	}
}
