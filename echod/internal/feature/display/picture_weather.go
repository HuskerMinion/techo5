//go:build !dot

package display

import (
	"hash/maphash"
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
// A picture that fades in over the last one (picture_fade.go) is moved on the same way.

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
	now      time.Time // the frame's
	moving   bool      // the last frame can be moved on by picturesAgain
	settled  bool      // the page under what may lie over it is drawn, and kept in each picture's shown
	screen   image.Rectangle
	drawn    []movingPicture
	scaled   []pictureAtSize
	fades    []*picFade // what the cards that may fade showed last (picture_fade.go)
}

// movingPicture is a picture drawn with weather over it or fading, and how it looked before anything else
// went on.
type movingPicture struct {
	frame, pic, clip image.Rectangle // its card's, its own, and what of it a frame of its own draws
	p                dashboard.Picture
	pal              dashPal
	card             bool     // cardFace draws it, else pictureFace
	weather          bool     // it has the weather over it
	fade             *picFade // nil when it is not fading
	shown            uint64   // picSum of clip
}

// pictureAtSize is a picture at the size it is drawn, kept while it is on the page: scaling it costs
// more than the weather does.
type pictureAtSize struct {
	src  image.Image
	img  *image.RGBA
	used bool
}

// begin starts a whole frame at now with fx over its pictures.
func (w *picWeather) begin(fx skyFx, now time.Time) {
	w.advance(now)
	w.now = now
	w.fx, w.moving, w.settled = fx, false, false
	for _, f := range w.fades {
		f.used = false
	}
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

// of is a picture at size: itself when it is that size already.
func (w *picWeather) of(src image.Image, size image.Point) *image.RGBA {
	if img, ok := src.(*image.RGBA); ok && img.Rect.Size() == size {
		return img
	}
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
	img := r.picSky.of(p.Image, pic.Size())
	draw.Draw(r.dst, pic, img, img.Rect.Min, draw.Src)
	r.weatherOn(pic)
}

// weatherOn draws the weather over what is at pic.
func (r *paint) weatherOn(pic image.Rectangle) {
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

// picturesSettle keeps how the pictures that move look with the page itself done, before what may lie
// over it. pressed is a tile drawn pressed, which a frame of the pictures alone would wipe away.
func (r *paint) picturesSettle(pressed bool) {
	w := &r.picSky
	if pressed || len(w.drawn) == 0 {
		return
	}
	if picturesAlone {
		for i := range w.drawn {
			w.drawn[i].shown = picSum(r.dst, w.drawn[i].clip)
		}
	}
	w.settled, w.screen = true, r.dst.Rect
}

// picturesEnd ends a whole frame: the pictures move on by themselves from here when they are as
// picturesSettle kept them. Scaled pictures no longer on the page are let go, and what cards no longer on
// it showed.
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
	fades := w.fades[:0]
	for _, f := range w.fades {
		if f.used {
			fades = append(fades, f)
		}
	}
	clear(w.fades[len(fades):])
	w.fades = fades
	clear(w.drawn[len(w.drawn):cap(w.drawn)])
	w.moving = w.settled
	if picturesAlone {
		for _, k := range w.drawn {
			w.moving = w.moving && k.shown == picSum(r.dst, k.clip)
		}
	}
}

// picSeed is picSum's own.
var picSeed = maphash.MakeSeed()

// picSum is a sum of b of img as it stands: enough to tell whether anything was drawn there since, without
// keeping a copy, which on a 1920x1080 screen would be another 8 MB.
func picSum(img *image.RGBA, b image.Rectangle) uint64 {
	var h maphash.Hash
	h.SetSeed(picSeed)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		i := img.PixOffset(b.Min.X, y)
		h.Write(img.Pix[i : i+4*b.Dx()])
	}
	return h.Sum64()
}
