//go:build panel

package screen

import (
	"image"
	"image/color"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen"
)

// A tablet stood on end (docs/panel-portrait-plan.md). The app's canvas is then taller than it is
// wide, and the pages, which are laid out for a screen wider than it is tall, are drawn on a band: as
// wide as the canvas and the tablet's own landscape shape, across the middle, with a band of one color
// above and below. Canvas and Size are the band, so everything that draws a page draws it there as it
// would on the tablet lying on its side, at the same scale (the scale goes by width). A page that has a
// tall layout is drawn on the whole canvas instead, for the frames the display says so (SetTall).

// portrait is the band of a Device whose canvas is taller than it is wide; band is nil on one that is
// not, and nothing here is then used.
type portrait struct {
	band *image.RGBA // what pages are drawn on
	top  int         // the band's first row in the canvas
	tall bool        // the frame in hand is drawn on the whole canvas

	// plain and skinned are the color of the bands above and below: as drawn, and as the skin's
	// filter would show it, for a frame that goes out through one. drawn is what the canvas's bands
	// hold now, when filled.
	plain, skinned color.RGBA
	drawn          color.RGBA
	filled         bool

	// stale is told when Present finds the app connected with another canvas than this one.
	stale func()
}

// Band is where pages are drawn on a canvas w by h: all of it when it is no taller than it is wide,
// and else a band as wide as the canvas and w*w/h tall, the tablet's landscape shape, in the middle.
func Band(w, h int) image.Rectangle {
	if h <= w || w <= 0 {
		return image.Rect(0, 0, w, h)
	}
	bh := w * w / h
	top := (h - bh) / 2
	return image.Rect(0, top, w, top+bh)
}

// fit makes the canvas for an app that asked for w by h, and its band when that is taller than wide.
// The filter is taken off: it was made for the size there was, and the display's next frame lays it on
// again for this one.
func (d *Device) fit(w, h int) {
	d.canvas, d.prev = image.NewRGBA(image.Rect(0, 0, w, h)), nil
	p := &d.portrait
	p.band, p.top, p.tall, p.filled = nil, 0, false, false
	if b := Band(w, h); b.Dy() < h {
		p.band, p.top = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy())), b.Min.Y
	}
	d.filter.set("", nil)
}

// Refit looks at the canvas the app connected now asks for, and makes the canvas again when it is
// another size than this one: a tablet turned, whose app ended the connection and said the new size in
// the next one's hello. It reports whether it did; the display then sizes itself again (Canvas and Size
// have changed). With no app connected it changes nothing, unless dial is set, when it connects first:
// the display asks for that when it was told the connection ended, so that the turn does not wait for
// the next frame that happens to be presented.
func (d *Device) Refit(dial bool) bool {
	c := panelscreen.Current()
	if c == nil && dial {
		var err error
		if c, err = panelscreen.Get(); err != nil {
			now := time.Now()
			d.dialFailed.Store(&now)
			return false
		}
	}
	if c == nil || (c.W == d.canvas.Rect.Dx() && c.H == d.canvas.Rect.Dy()) {
		return false
	}
	d.density = c.Density
	d.fit(c.W, c.H)
	return true
}

// OnStale has f called when Present finds the app asking for another canvas than the one drawn (it
// connected again between the display's look and the frame going out): the display looks again. Set
// once, before the first frame; f must not block.
func (d *Device) OnStale(f func()) { d.portrait.stale = f }

// Portrait is whether the tablet stands on end: the app's canvas is taller than it is wide.
func (d *Device) Portrait() bool { return d.portrait.band != nil }

// Surface is the size of the app's whole canvas, whatever is drawn on.
func (d *Device) Surface() (w, h int) { return d.canvas.Rect.Dx(), d.canvas.Rect.Dy() }

// Frame is where what is drawn on sits in the app's canvas: its first row and its height. A touch
// arrives in the canvas's pixels and is on the page that many rows further up (touch.SetFrame).
func (d *Device) Frame() (top, h int) {
	if p := &d.portrait; p.band != nil && !p.tall {
		return p.top, p.band.Rect.Dy()
	}
	return 0, d.canvas.Rect.Dy()
}

// Tall is whether frames are drawn on the whole canvas of a tablet stood on end (SetTall).
func (d *Device) Tall() bool { return d.portrait.tall }

// SetTall says whether the frames from here on are drawn on the whole canvas of a tablet stood on end
// (a page with a tall layout) or on its band (every other page), and reports whether that changed:
// Canvas and Size are then the other of the two, and the skin's filter, made for the size there was,
// is off until the display lays it on again. On a tablet lying on its side there is one canvas, and
// nothing changes.
func (d *Device) SetTall(on bool) bool {
	p := &d.portrait
	if p.band == nil || p.tall == on {
		return false
	}
	// A tall page is drawn over the bands, so they are filled again when the band comes back.
	p.tall, p.filled = on, false
	d.filter.set("", nil)
	return true
}

// SetBands is the color above and below the band: plain as drawn, and skinned as the skin's filter
// shows that color, used for a frame that goes out through the filter. The display says the skin's
// background, or black around a page that is dark on purpose.
func (d *Device) SetBands(plain, skinned color.RGBA) {
	d.portrait.plain, d.portrait.skinned = plain, skinned
}

// compose sets the band as it goes out (img: the band, or the band through the filter) into the
// canvas, between its bands of color, and returns the canvas. The bands are filled only when their
// color changed or a tall page was drawn over them; the band is copied every frame, 1.6 MB at 800 by
// 500, and Present then sends only what differs from the last frame.
func (d *Device) compose(img *image.RGBA, skinned bool) *image.RGBA {
	p := &d.portrait
	c := p.plain
	if skinned {
		c = p.skinned
	}
	c.A = 0xff // the app's surface has no alpha: a color never set is black, not clear
	w, h := d.canvas.Rect.Dx(), d.canvas.Rect.Dy()
	bh := img.Rect.Dy()
	if !p.filled || c != p.drawn {
		fill := func(from, to int) {
			if from >= to {
				return
			}
			first := d.canvas.Pix[from*d.canvas.Stride : from*d.canvas.Stride+w*4]
			for x := 0; x < w*4; x += 4 {
				first[x], first[x+1], first[x+2], first[x+3] = c.R, c.G, c.B, c.A
			}
			for y := from + 1; y < to; y++ {
				copy(d.canvas.Pix[y*d.canvas.Stride:y*d.canvas.Stride+w*4], first)
			}
		}
		fill(0, p.top)
		fill(p.top+bh, h)
		p.drawn, p.filled = c, true
	}
	for y := 0; y < bh; y++ {
		copy(d.canvas.Pix[(p.top+y)*d.canvas.Stride:(p.top+y)*d.canvas.Stride+w*4], img.Pix[y*img.Stride:y*img.Stride+w*4])
	}
	return d.canvas
}

// Offline is a Device with a canvas w by h and no app behind it, for the previews and the tests that
// draw what a tablet would show: Present fails, and Shown is what it would have sent.
func Offline(w, h int) *Device {
	d := &Device{}
	d.fit(w, h)
	return d
}

// Shown is a copy of the app's whole canvas as Present would send it now: through the skin's filter,
// and on a tablet stood on end with the band set between its two bands.
func (d *Device) Shown() *image.RGBA {
	src := d.source()
	out := image.NewRGBA(src.Rect)
	copy(out.Pix, src.Pix)
	return out
}
