//go:build !dot

package display

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"log/slog"
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/picscale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/xfade"
)

// A dashboard's picture that changed, fading in over the last one: a picture card that asks for it
// (techo5_fade), as the slideshow's photos do. What a card showed last is known here, where it is drawn,
// so everything about a fade is the frame loop's alone: the pictures arrive elsewhere and are never
// written to once they are on a page.
//
// Both pictures are scaled once, when the fade begins, to the size they are drawn at, and kept only until
// it is over. Its frames draw the card's picture alone, as the weather's do (picture_weather.go).

// fadeForget is how long a card may go undrawn and still be the card that was on the screen. A page is
// drawn whole each second; after a dark screen the picture has changed unseen, and just stands there.
const fadeForget = 3 * time.Second

// picFade is what a card that may fade showed last, and its fade while one runs.
type picFade struct {
	card uint64      // dashboard.Picture.Fade
	img  image.Image // the picture it shows, or is fading to
	seen time.Time   // when it was last drawn
	used bool        // drawn in the frame being drawn

	from, to *image.RGBA // the two pictures as they are drawn; nil with no fade
	framed   bool        // they are the whole frame, as pictures of two shapes lie differently in it
	began    time.Time
	weight   uint32 // how much of to there is now
}

// step moves the fade on to now and says whether it still runs. Over, its pictures are let go. A clock
// set back ends it.
func (f *picFade) step(now time.Time) bool {
	f.seen = now
	if f.to == nil {
		return false
	}
	gone := now.Sub(f.began)
	if gone < 0 || gone >= xfade.Time {
		f.from, f.to = nil, nil
		return false
	}
	f.weight = xfade.Weight(float64(gone) / float64(xfade.Time))
	return true
}

// area is where the fade draws: the picture's place, or all of the frame it lies in.
func (f *picFade) area(frame, pic image.Rectangle) image.Rectangle {
	if f.framed {
		return frame
	}
	return pic
}

// fadeOf is p's fade as a whole frame draws it, or nil when it is drawn as it is: at pic, all of it lying
// in frame, or with crop filling pic, cut to its shape.
func (r *paint) fadeOf(p dashboard.Picture, frame, pic image.Rectangle, crop bool, pal dashPal) *picFade {
	if p.Fade == 0 || pic.Empty() {
		return nil
	}
	w := &r.picSky
	var f *picFade
	for _, k := range w.fades {
		if k.card == p.Fade {
			f = k
		}
	}
	switch {
	case f == nil:
		w.fades = append(w.fades, &picFade{card: p.Fade, img: p.Image, seen: w.now, used: true})
		return nil
	case f.used:
		return nil // the same card twice on a page: the first has the fade
	}
	f.used = true
	if gone := w.now.Sub(f.seen); gone < 0 || gone > fadeForget {
		*f = picFade{card: p.Fade, img: p.Image, seen: w.now, used: true}
		return nil
	}
	running := f.step(w.now)
	if running && f.to.Rect.Size() != f.area(frame, pic).Size() && f.img == p.Image {
		f.from, f.to, running = nil, nil, false // laid out anew: the new picture, at its new size
	}
	if f.img != p.Image {
		running = r.fadeTo(f, p.Image, frame, pic, crop, running, pal)
	}
	if !running {
		return nil
	}
	return f
}

// fadeTo begins the fade from what f's card shows, which is a blend when another fade was running, to
// img. It says whether there is one: the same picture fetched again is not a change.
func (r *paint) fadeTo(f *picFade, img image.Image, frame, pic image.Rectangle, crop, running bool, pal dashPal) bool {
	was := f.img
	f.img = img
	if running {
		if same := r.fadeLay(img, f.area(frame, pic), crop, f.framed, pal); samePicture(same, f.to) {
			return true // the picture it is fading to, fetched again
		}
		mid := image.NewRGBA(image.Rectangle{Max: f.to.Rect.Size()})
		xfade.Draw(mid, mid.Rect.Min, f.from, f.to, f.weight)
		was = mid
	}
	f.from, f.to = nil, nil
	if was == nil || was.Bounds().Empty() {
		return false
	}
	f.framed = !crop && fit(was.Bounds(), frame) != pic
	area := f.area(frame, pic)
	from, to := r.fadeLay(was, area, crop, f.framed, pal), r.fadeLay(img, area, crop, f.framed, pal)
	if samePicture(from, to) {
		return false
	}
	f.from, f.to, f.began, f.weight = from, to, r.picSky.now, 0
	return true
}

// fadeLay is img as it is drawn at area: scaled to it, cut to its shape with crop, or framed, whole in the
// middle of what is on the screen there now, which is what the picture lies on. An image that is its size
// already is itself.
func (r *paint) fadeLay(img image.Image, area image.Rectangle, crop, framed bool, pal dashPal) *image.RGBA {
	src := img.Bounds()
	if crop {
		src = cover(src, area)
	}
	if k, ok := img.(*image.RGBA); ok && src == k.Rect && src.Size() == area.Size() {
		return k
	}
	out := image.NewRGBA(image.Rectangle{Max: area.Size()})
	at := out.Rect
	if framed {
		if !area.In(r.dst.Rect) {
			fillCanvas(out, pal.card) // the card, off the screen's edge, should the page be scrolled meanwhile
		}
		draw.Draw(out, out.Rect, r.dst, area.Min, draw.Src)
		at = fit(src, out.Rect)
	}
	picscale.CatmullRom.Scale(out, at, img, src, draw.Src)
	return out
}

// samePicture is whether a and b are the same to the pixel.
func samePicture(a, b *image.RGBA) bool {
	if a == b {
		return true
	}
	if a.Rect.Size() != b.Rect.Size() {
		return false
	}
	n := 4 * a.Rect.Dx()
	for y := range a.Rect.Dy() {
		i, j := a.PixOffset(a.Rect.Min.X, a.Rect.Min.Y+y), b.PixOffset(b.Rect.Min.X, b.Rect.Min.Y+y)
		if !bytes.Equal(a.Pix[i:i+n], b.Pix[j:j+n]) {
			return false
		}
	}
	return true
}

// fading is whether a picture on the page is fading.
func (w *picWeather) fading() bool {
	for _, k := range w.drawn {
		if k.fade != nil {
			return true
		}
	}
	return false
}

// running is whether a card has a fade under way, also before the frame being drawn has come to the page.
func (w *picWeather) running() bool {
	for _, f := range w.fades {
		if f.to != nil {
			return true
		}
	}
	return false
}

// stay keeps what the cards showed over a frame that put the page back as it was rather than draw it.
func (w *picWeather) stay() {
	for _, f := range w.fades {
		f.used = true
	}
}

// next is how soon the page's pictures want another frame, the last having taken took, and false when
// nothing on them moves. A fade is paced from one frame's start to the next's and goes by the clock, so
// slow frames are fewer of them and not a longer fade. With something over its picture each frame is the
// whole page, and it gets the weather's few; so it does with something else moving beside the pictures,
// which then sets the pace.
func (w *picWeather) next(took time.Duration, beside bool) (time.Duration, bool) {
	switch fading := w.fading(); {
	case fading && w.moving && !beside:
		return max(xfade.Frame-took, turnBreath), true
	case fading || w.moving:
		return skyPace(artFxFrame, took), true
	}
	return 0, false
}

// picturesDone ends every frame, whichever way it returned. One that got as far as a page counted it
// (fadeFrame). Any other showed none - the screen dark, an add-on's or a video's, a deck kept - and what
// the cards showed last is let go, and a fade with it, uncounted.
func (d *Display) picturesDone() {
	if d.picturesDrawn {
		return
	}
	if d.r != nil {
		d.r.picSky.forget()
	}
	d.fades.cut()
}

// fadeFrame counts a frame that drew a page and was presented (fadeTally.frame).
func (d *Display) fadeFrame(dash, alone bool, began time.Time, draw time.Duration) {
	d.picturesDrawn = true
	d.fades.frame(&d.r.picSky, dash, alone, began, draw, d.dev.UsingGPU)
}

// forget lets every card's last picture go, and the fades with them: the screen is dark or another's.
func (w *picWeather) forget() {
	clear(w.fades)
	w.fades = w.fades[:0]
	clear(w.drawn)
	w.drawn, w.moving = w.drawn[:0], false
}

// fadeSaid is how often at most a fade is written to the log. A picture may change every other second, and
// a line for each would be megabytes a day on the flash the log is on; once a minute is 300 KB at the
// very most, and a photo that changes less often has a line for each fade.
const fadeSaid = time.Minute

// fadeTally sums up the frames of the fade on the screen for the log, as screen's frames are: what tells,
// on a device in use, what a fade costs it. Two that overlap are one.
type fadeTally struct {
	on           bool
	began        time.Time // its first frame
	frames       int
	whole        int           // the frames of them that drew the whole page
	draw         time.Duration // drawing the canvas, of all
	sum, worst   time.Duration // the whole of each frame, from its start to its being handed to the panel
	cards        int           // how many pictures faded
	card         uint64        // one of them (picFade.card)
	size         image.Point   // what of the largest is drawn
	said         time.Time     // the last line
	sinceSkipped int           // the fades since then that had none
}

// frame counts a frame just presented, which began at began and spent draw on the canvas, alone when it
// drew only the pictures of w; dash is whether it is a dashboard's. The first frame after the fade, the
// new picture as it is, is its last. byGPU is asked only as a line is written.
func (t *fadeTally) frame(w *picWeather, dash, alone bool, began time.Time, draw time.Duration, byGPU func() bool) {
	fading := w.fading()
	if !fading && !t.on {
		return
	}
	if !dash || !fading && !slices.ContainsFunc(w.fades, func(f *picFade) bool { return f.card == t.card }) {
		t.cut() // another page, or one over the dashboard: the fade did not end, it went
		return
	}
	if !t.on {
		t.on, t.began = true, began
	}
	now := time.Now()
	took := now.Sub(began)
	t.frames++
	t.sum, t.draw, t.worst = t.sum+took, t.draw+draw, max(t.worst, took)
	if !alone {
		t.whole++
	}
	if fading {
		cards := 0
		for _, k := range w.drawn {
			if k.fade == nil {
				continue
			}
			cards++
			t.card = k.fade.card
			if s := k.clip.Size(); s.X*s.Y > t.size.X*t.size.Y {
				t.size = s
			}
		}
		t.cards = max(t.cards, cards)
		return
	}
	if !t.said.IsZero() && now.Sub(t.said) < fadeSaid {
		t.sinceSkipped++
		t.cut()
		return
	}
	area, size, by := "card", t.size, "cores"
	if t.whole == t.frames {
		area, size = "page", w.screen.Size()
	}
	if byGPU() {
		by = "gpu"
	}
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	n := time.Duration(t.frames)
	slog.Info("picture fade", "frames", t.frames, "whole_page", t.whole, "took_ms", now.Sub(t.began).Milliseconds(),
		"mean_ms", ms(t.sum/n), "worst_ms", ms(t.worst), "draw_mean_ms", ms(t.draw/n),
		"area", area, "size", fmt.Sprintf("%dx%d", size.X, size.Y), "cards", t.cards, "drawn_by", by, "not_logged", t.sinceSkipped)
	*t = fadeTally{said: now}
}

// cut ends a fade that is not to be written: its page went away, or it is one too many.
func (t *fadeTally) cut() { *t = fadeTally{said: t.said, sinceSkipped: t.sinceSkipped} }
