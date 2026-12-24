//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/draw"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
)

// Weather over a picture of a drawn dashboard: a picture-elements card that asks for it (techo5_weather)
// has the weather page's rain, snow, hail, fog or wind over its picture and under its elements, so what
// it shows stays readable and its taps stay where they are. The effects are weatherfx.go's own.
//
// Between two frames that draw the whole page, a frame that only moves the weather draws the pictures
// alone again (picturesAgain). Whether it may is settled as the whole frame ends: only when nothing else
// was drawn over them, so a sheet, a pop-up or a pressed tile holds the weather still until it is gone.

// picStep is the most the weather moves on in one frame: after a slow frame, or one that something held
// up, it goes on from where it was rather than jumping to where it would have been.
const picStep = 250 * time.Millisecond

// pictureFx is what a sky does over a picture: only what falls or blows. A storm has its rain and no
// lightning, since a page with buttons on it is not to flash; a calm sky is the picture's own to show.
func pictureFx(fx skyFx) skyFx {
	switch {
	case fx == fxStorm:
		return fxPour
	case fx.calm():
		return fxNone
	}
	return fx
}

// pageFx is what falls over the pictures of a drawn page now, none when no card on it asks for any.
func pageFx(v dashboard.Drawn, w home.Weather, now time.Time) skyFx {
	if !v.Weather() {
		return fxNone
	}
	return pictureFx(skyNow(weatherNow(w, home.Get().Forecast(), now)))
}

// picWeather is the weather over the pictures of the page being drawn.
type picWeather struct {
	fx       skyFx
	at, seen time.Time // where the weather has got to, and the clock when it did
	moving   bool      // the last frame can be moved on by picturesAgain
	settled  bool      // the page under what may lie over it is drawn, and kept in each picture's shown
	screen   image.Rectangle
	drawn    []skyPicture
	scaled   []pictureAtSize
}

// skyPicture is a picture drawn with weather over it, and how it looked before anything else went on.
type skyPicture struct {
	pic, clip image.Rectangle
	p         dashboard.Picture
	pal       dashPal
	shown     []uint8
}

// pictureAtSize is a picture at the size it is drawn, kept while it is on the page: scaling it costs
// more than the weather does.
type pictureAtSize struct {
	src  image.Image
	img  *image.RGBA
	used bool
}

// add notes a picture of the page drawn with weather over it, in the room of the one drawn there before.
func (w *picWeather) add(k skyPicture) {
	if n := len(w.drawn); n < cap(w.drawn) {
		k.shown = w.drawn[:n+1][n].shown
	}
	w.drawn = append(w.drawn, k)
}

// begin starts a whole frame at now with fx over its pictures.
func (w *picWeather) begin(fx skyFx, now time.Time) {
	w.advance(now)
	w.fx, w.moving, w.settled = fx, false, false
	w.drawn = w.drawn[:0]
	for i := range w.scaled {
		w.scaled[i].used = false
	}
}

// advance moves the weather on to now, by picStep at most, and not at all while it was held still.
func (w *picWeather) advance(now time.Time) {
	switch gone := now.Sub(w.seen); {
	case w.at.IsZero():
		w.at = now
	case w.moving && gone > 0:
		w.at = w.at.Add(min(gone, picStep))
	}
	w.seen = now
}

// of is a picture at size.
func (w *picWeather) of(src image.Image, size image.Point) *image.RGBA {
	for i := range w.scaled {
		if k := &w.scaled[i]; k.src == src && k.img.Rect.Size() == size {
			k.used = true
			return k.img
		}
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	picscale.CatmullRom.Scale(img, img.Rect, src, src.Bounds(), draw.Src)
	w.scaled = append(w.scaled, pictureAtSize{src: src, img: img, used: true})
	return img
}

// skyOnPicture draws p at pic with the weather over it, clipped to the picture and the screen.
func (r *paint) skyOnPicture(pic image.Rectangle, p dashboard.Picture) {
	draw.Draw(r.dst, pic, r.picSky.of(p.Image, pic.Size()), image.Point{}, draw.Src)
	r.clipped(pic, func() { r.sky(r.picSky.fx, r.picSky.at, pic, image.Rectangle{}) })
}

// clipped runs f with nothing drawn outside b.
func (r *paint) clipped(b image.Rectangle, f func()) {
	whole := r.dst
	defer func() { r.dst = whole }()
	r.dst = whole.SubImage(b).(*image.RGBA)
	if !r.dst.Rect.Empty() {
		f()
	}
}

// picturesSettle keeps how the pictures with weather look with the page itself done, before what may lie
// over it. pressed is a tile drawn pressed, which a frame of the weather alone would wipe away.
func (r *paint) picturesSettle(pressed bool) {
	w := &r.picSky
	if pressed || len(w.drawn) == 0 {
		return
	}
	for i := range w.drawn {
		k := &w.drawn[i]
		k.shown = copyRows(k.shown[:0], r.dst, k.clip)
	}
	w.settled, w.screen = true, r.dst.Rect
}

// picturesEnd ends a whole frame: the weather moves on by itself from here when the pictures are as
// picturesSettle kept them. Scaled pictures no longer on the page are let go.
func (r *paint) picturesEnd() {
	w := &r.picSky
	kept := w.scaled[:0]
	for _, k := range w.scaled {
		if k.used {
			kept = append(kept, k)
		}
	}
	clear(w.scaled[len(kept):])
	w.scaled = kept
	clear(w.drawn[len(w.drawn):cap(w.drawn)])
	w.moving = w.settled
	for _, k := range w.drawn {
		w.moving = w.moving && sameRows(k.shown, r.dst, k.clip)
	}
}

// picturesAgain is a frame that only moves the weather: the pictures drawn again with it at now, and over
// what goes over the page anywhere on them. It says whether it could.
func (r *paint) picturesAgain(now time.Time, over func()) bool {
	w := &r.picSky
	if !w.moving || w.screen != r.dst.Rect {
		return false
	}
	w.advance(now)
	for _, k := range w.drawn {
		r.clipped(k.clip, func() {
			r.pictureFace(k.pic, k.p, k.pal)
			over()
		})
	}
	return true
}

// copyRows is b of img, a row after another, added to to.
func copyRows(to []uint8, img *image.RGBA, b image.Rectangle) []uint8 {
	for y := b.Min.Y; y < b.Max.Y; y++ {
		i := img.PixOffset(b.Min.X, y)
		to = append(to, img.Pix[i:i+4*b.Dx()]...)
	}
	return to
}

// sameRows is whether b of img is still what copyRows took.
func sameRows(was []uint8, img *image.RGBA, b image.Rectangle) bool {
	n := 4 * b.Dx()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		i, j := img.PixOffset(b.Min.X, y), n*(y-b.Min.Y)
		if !bytes.Equal(was[j:j+n], img.Pix[i:i+n]) {
			return false
		}
	}
	return true
}
