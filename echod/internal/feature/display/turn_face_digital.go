//go:build !dot && !spot

package display

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/rainbow"
)

// The digital face, Rainbow and digital face's (render_rainbow_face.go): a woman's face as a picture
// made of light, the way films show a machine's face: the face itself, faint and blue, and over it a
// grid of ones and zeros lit by how bright the face is there, flickering as they change, with code
// running down through it. It is drawn from a small grey picture of a face (assets/digital-face.png,
// made with an image generator for this) and moved the little a picture can be: the eyes blink, the
// lips part and the chin drops with the answer being spoken, the digits brighten with the voice being
// heard and spoken, and while the device thinks the code runs faster and turns violet.

//go:embed assets/digital-face.png
var digitalFacePNG []byte

// digitalFace is the face's picture as brightness, 0 to 1, and how much of each pixel is the face
// rather than round it (its alpha, an oval fading to nothing at its edge), read once: w by h of it.
var digitalFace struct {
	once sync.Once
	w, h int
	v, m []float32
}

// Where the face's parts are on its picture, in its pixels: each eye's middle and half its size, the
// line between the lips and half its width, and the foot of the chin.
const (
	dfEyeLX, dfEyeRX, dfEyeY = 21.6, 58.7, 54.7
	dfEyeHW, dfEyeHH         = 8.5, 4.2
	dfMouthX, dfMouthY       = 40.3, 93.5
	dfMouthHW                = 18.0
	dfChinY                  = 118.0
	dfJaw                    = 4.5 // how far, in its pixels, the chin drops with the mouth wide open
)

func digitalFaceMap() (w, h int, v, m []float32) {
	digitalFace.once.Do(func() {
		img, err := png.Decode(bytes.NewReader(digitalFacePNG))
		if err != nil {
			slog.Error("reading the digital face failed", "err", err)
			return
		}
		b := img.Bounds()
		digitalFace.w, digitalFace.h = b.Dx(), b.Dy()
		digitalFace.v = make([]float32, b.Dx()*b.Dy())
		digitalFace.m = make([]float32, b.Dx()*b.Dy())
		for y := range b.Dy() {
			for x := range b.Dx() {
				c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
				digitalFace.v[y*b.Dx()+x] = float32(c.R) / 255
				// The mask, gone to nothing at the picture's edges (the neck and the hair run off it), so
				// the face has no straight edge to see on the page.
				edge := smooth01(float64(min(x, b.Dx()-1-x))/8) * smooth01(float64(y)/10) * smooth01(float64(b.Dy()-1-y)/16)
				digitalFace.m[y*b.Dx()+x] = float32(float64(c.A) / 255 * edge)
			}
		}
	})
	return digitalFace.w, digitalFace.h, digitalFace.v, digitalFace.m
}

// digitalFaceAspect is the face's width over its height, for the band it is drawn in.
func digitalFaceAspect() float64 {
	w, h, _, _ := digitalFaceMap()
	if h == 0 {
		return 0.72
	}
	return float64(w) / float64(h)
}

// digitalScaled is the face's picture scaled to w by h, as brightness of 255, kept for the size last
// asked for: the band is the same from frame to frame.
var digitalScaledKept struct {
	w, h int
	v, m []uint8
}

func digitalScaled(w, h int, at, maskAt func(x, y float64) float64) (v, m []uint8) {
	k := &digitalScaledKept
	if k.w == w && k.h == h && len(k.v) == w*h {
		return k.v, k.m
	}
	mw, mh, _, _ := digitalFaceMap()
	sx, sy := float64(mw)/float64(w), float64(mh)/float64(h)
	v, m = make([]uint8, w*h), make([]uint8, w*h)
	for y := range h {
		for x := range w {
			fx, fy := (float64(x)+0.5)*sx, (float64(y)+0.5)*sy
			v[y*w+x] = uint8(255*clamp01(at(fx, fy)) + 0.5)
			m[y*w+x] = uint8(255*clamp01(maskAt(fx, fy)) + 0.5)
		}
	}
	k.w, k.h, k.v, k.m = w, h, v, m
	return v, m
}

// drawDigitalFace draws the digital face filling band, shown alpha of the way, for the turn in v at now.
func drawDigitalFace(dst *image.RGBA, band image.Rectangle, v *eqView, now time.Time, alpha float64) {
	mw, mh, mv, mm := digitalFaceMap()
	if mw == 0 || band.Empty() || alpha <= 0.01 {
		return
	}
	t := float64(now.UnixMilli()%(1<<40)) / 1000
	f := faceNow(faceFor(v.phase, t), now)
	e := turnEnergy(v)

	// The colors: the face's dark and light, the digits, and the code running down; violet thinking.
	// (Never at night: Rainbow is Cue and captions then.)
	dark, light := color.RGBA{4, 22, 48, 255}, color.RGBA{150, 215, 255, 255}
	digit, rain := color.RGBA{200, 245, 255, 255}, color.RGBA{90, 200, 255, 255}
	if v.phase == "thinking" {
		light, digit, rain = color.RGBA{185, 170, 255, 255}, color.RGBA{225, 210, 255, 255}, color.RGBA{170, 110, 255, 255}
	}
	lift := 0.75 + 0.35*e // the voice brightens it

	// How the picture moves: the eyes' opening, and how far the lips part and the chin drops.
	open := blinkAt(t, f.blinkEvery)
	talk := f.speechDepth * e
	if talk > 0 {
		talk *= 0.7 + 0.3*math.Abs(math.Sin(t*11))
	}
	part := clamp01(talk/0.11) * dfJaw

	// sample is the face's brightness at x, y on its picture, the parts moved: the chin and the lower
	// lip dropped, the dark between the lips, and the eyelids down over the eyes.
	bilinear := func(src []float32, x, y float64) float64 {
		x, y = math.Max(0, math.Min(float64(mw-1), x)), math.Max(0, math.Min(float64(mh-1), y))
		x0, y0 := int(x), int(y)
		x1, y1 := min(x0+1, mw-1), min(y0+1, mh-1)
		fx, fy := x-float64(x0), y-float64(y0)
		top := float64(src[y0*mw+x0])*(1-fx) + float64(src[y0*mw+x1])*fx
		bot := float64(src[y1*mw+x0])*(1-fx) + float64(src[y1*mw+x1])*fx
		return top*(1-fy) + bot*fy
	}
	at := func(x, y float64) float64 { return bilinear(mv, x, y) }
	maskAt := func(x, y float64) float64 { return bilinear(mm, x, y) }
	sample := func(x, y float64) float64 {
		if part > 0.05 && y >= dfMouthY {
			// Under the lips the face drops, most at the middle and right below them, less toward the
			// mouth's corners and the foot of the chin.
			k := clamp01(1 - math.Abs(x-dfMouthX)/(dfMouthHW*1.6))
			k = k * k * (3 - 2*k)
			drop := part * k * clamp01((dfChinY+6-y)/(dfChinY+6-dfMouthY))
			if drop > 0.3 && y < dfMouthY+drop && math.Abs(x-dfMouthX) < dfMouthHW*(1-0.4*(y-dfMouthY)/drop) {
				return at(x, dfMouthY) * 0.15 // the dark between the lips
			}
			y -= drop
		}
		if open < 0.98 {
			for _, ex := range []float64{dfEyeLX, dfEyeRX} {
				dx, dy := (x-ex)/dfEyeHW, (y-dfEyeY)/dfEyeHH
				if dx*dx+dy*dy < 1.6 {
					// The lid: the skin over the eye, from just above it, coming down as it shuts.
					lid := at(x, dfEyeY-dfEyeHH*1.6)
					shut := (1 - open) * clamp01(1.6-(dx*dx+dy*dy))
					return at(x, y)*(1-shut) + lid*shut
				}
			}
		}
		return at(x, y)
	}

	// The picture, faint: each pixel of band, from the face's picture scaled to it once for the band's
	// size (digitalScaled), and worked out again only where it moves: round the eyes while they blink,
	// and under the lips while they part. Laid on with a table of the frame's colors by brightness, in
	// whole numbers: a Show's processor has a few hundred thousand of these a frame to do.
	sx, sy := float64(mw)/float64(band.Dx()), float64(mh)/float64(band.Dy())
	scaled, mask := digitalScaled(band.Dx(), band.Dy(), at, maskAt)
	var moving []image.Rectangle
	toBand := func(x0, y0, x1, y1 float64) image.Rectangle {
		return image.Rect(int(x0/sx), int(y0/sy), int(x1/sx)+1, int(y1/sy)+1)
	}
	if open < 0.98 {
		for _, ex := range []float64{dfEyeLX, dfEyeRX} {
			moving = append(moving, toBand(ex-dfEyeHW*1.3, dfEyeY-dfEyeHH*1.3, ex+dfEyeHW*1.3, dfEyeY+dfEyeHH*1.3))
		}
	}
	if part > 0.05 {
		moving = append(moving, toBand(dfMouthX-dfMouthHW*1.6, dfMouthY, dfMouthX+dfMouthHW*1.6, dfChinY+6))
	}
	// By brightness: the color, and how much of it there is where the face is whole, of 256: the
	// darks of the face cover the page too, so nothing of it shows through her.
	var lut [256][4]uint32
	k := alpha * 0.92 * lift
	for i := range lut {
		b := float64(i) / 255
		c := mix(dark, light, b)
		lut[i] = [4]uint32{uint32(c.R), uint32(c.G), uint32(c.B), uint32(256 * clamp01(k*(0.55+0.45*clamp01(b*1.8))))}
	}
	area := band.Intersect(dst.Rect)
	// Split over the cores Rainbow's light uses (rainbow.Workers), which are free while the face is drawn.
	parRows(area.Min.Y, area.Max.Y, rainbow.Workers, func(y int) {
		by := y - band.Min.Y
		row := dst.Pix[y*dst.Stride:]
		srow, mrow := scaled[by*band.Dx():], mask[by*band.Dx():]
		for x := area.Min.X; x < area.Max.X; x++ {
			bx := x - band.Min.X
			b := srow[bx]
			for _, m := range moving {
				if (image.Point{bx, by}).In(m) {
					b = uint8(255 * clamp01(sample((float64(bx)+0.5)*sx, (float64(by)+0.5)*sy)))
					break
				}
			}
			m := uint32(mrow[bx])
			if m < 3 {
				continue
			}
			l := &lut[b]
			a := l[3] * m >> 8
			p := row[x*4 : x*4+3 : x*4+3]
			p[0] = uint8((uint32(p[0])*(256-a) + l[0]*a) >> 8)
			p[1] = uint8((uint32(p[1])*(256-a) + l[1]*a) >> 8)
			p[2] = uint8((uint32(p[2])*(256-a) + l[2]*a) >> 8)
		}
	})

	// The digits: a grid over the face, each cell a one or a zero, changing now and then, lit by how
	// bright the face is there; and the code, runs of brighter cells falling down columns.
	cell := max(4, band.Dy()/52)
	cols, rows := band.Dx()/cell, band.Dy()/cell
	speed := 9.0
	if v.phase == "thinking" {
		speed = 22
	}
	for c := range cols {
		ch := faceHash(float64(c)*7.13 + 1)
		// The column's run: where its head is, falling at its own pace, and how long its tail is.
		head := math.Mod(t*speed*(0.6+0.8*ch)+ch*97, float64(rows)*1.8) - float64(rows)*0.4
		tail := 4 + 10*faceHash(float64(c)*3.7+5)
		for r := range rows {
			fx, fy := (float64(c)+0.5)*float64(cell)*sx, (float64(r)+0.5)*float64(cell)*sy
			b := sample(fx, fy)
			run := 0.0
			if d := head - float64(r); d >= 0 && d < tail {
				run = 1 - d/tail
			}
			face := maskAt(fx, fy)
			lit := b*b*1.1*lift*face + run*0.9*(0.25+b)*(0.3+0.7*face)
			if lit < 0.06 {
				continue
			}
			// The digit changes every so often, each cell on its own beat.
			beat := math.Floor(t*(1.5+3*faceHash(float64(c*131+r))) + faceHash(float64(r*17+c)))
			one := faceHash(float64(c*977+r*131)+beat*0.37) < 0.5
			ink := digit
			if run > 0.85 {
				ink = color.RGBA{255, 255, 255, 255} // the run's head, white
			} else if run > 0 && b < 0.3 {
				ink = rain
			}
			drawDigit(dst, band.Min.X+c*cell, band.Min.Y+r*cell, cell, one, ink, alpha*clamp01(lit))
		}
	}
}

// parRows runs fn for each row from y0 to y1, in about equal runs on k goroutines, this one among them.
// sample only reads; each row writes only its own pixels.
func parRows(y0, y1, k int, fn func(y int)) {
	n := y1 - y0
	k = max(1, min(k, n/16))
	var wg sync.WaitGroup
	for i := 1; i < k; i++ {
		wg.Add(1)
		go func(lo, hi int) {
			defer wg.Done()
			for y := lo; y < hi; y++ {
				fn(y)
			}
		}(y0+n*i/k, y0+n*(i+1)/k)
	}
	for y := y0; y < y0+n/k; y++ {
		fn(y)
	}
	wg.Wait()
}

// drawDigit draws a one or a zero in the cell size pixels square at x, y: a zero a narrow ring, a one
// a stroke with a flag, both a pixel wide, as small type is on a screen.
func drawDigit(dst *image.RGBA, x, y, size int, one bool, c color.RGBA, a float64) {
	if a <= 0.02 {
		return
	}
	full := uint32(256 * math.Min(a, 1))
	put := func(px, py int, k uint32) {
		if !(image.Point{px, py}).In(dst.Rect) {
			return
		}
		p := dst.Pix[dst.PixOffset(px, py):]
		p = p[:3:3]
		p[0] = uint8((uint32(p[0])*(256-k) + uint32(c.R)*k) >> 8)
		p[1] = uint8((uint32(p[1])*(256-k) + uint32(c.G)*k) >> 8)
		p[2] = uint8((uint32(p[2])*(256-k) + uint32(c.B)*k) >> 8)
	}
	w := max(2, size*45/100)
	h := max(3, size*75/100)
	x0 := x + (size-w)/2
	y0 := y + (size-h)/2
	if one {
		mx := x0 + w/2
		for yy := y0; yy < y0+h; yy++ {
			put(mx, yy, full)
		}
		put(mx-1, y0+1, full*8/10)
		return
	}
	for yy := y0; yy < y0+h; yy++ {
		edge := yy == y0 || yy == y0+h-1
		for xx := x0; xx < x0+w; xx++ {
			if edge || xx == x0 || xx == x0+w-1 {
				k := full
				if edge && (xx == x0 || xx == x0+w-1) {
					k = full * 4 / 10 // round its corners
				}
				put(xx, yy, k)
			}
		}
	}
}

// smooth01 eases t, clamped to 0 to 1, in and out.
func smooth01(t float64) float64 {
	t = clamp01(t)
	return t * t * (3 - 2*t)
}
