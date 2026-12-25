//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/draw"
	"time"

	"golang.org/x/image/font"
)

// A line of the playing page too long for its room (a stream's title, often) is not cut short: after a
// rest at its start it slides left until its end shows, rests there, and slides back, over and over.
const (
	marqueeRest  = 2500 * time.Millisecond // at either end
	marqueeSpeed = 40                      // Show 5 pixels a second (scaled, r.s)
	marqueeFrame = 40 * time.Millisecond   // while it slides
	marqueeFade  = 24                      // Show 5 pixels at an edge text is slid past
)

// marquees is what the renderer keeps of the sliding lines: since when each has been shown (a line
// new to the page starts at its start), which the frame under way drew, and how soon the next frame
// is wanted for them to move (0: none slides).
type marquees struct {
	since map[string]time.Time
	drawn map[string]bool
	next  time.Duration
	// now is the frame's time, set by the page that slides its lines (zero: they are cut, and stay);
	// still is the page under something (the drawer, a sheet), where they stay at their start.
	now   time.Time
	still bool
	// buf is where a sliding line is drawn before it goes on the page, kept for the next frame's.
	buf *image.RGBA
}

// begin is the start of a frame: lines the last one did not draw are forgotten, so one coming
// back starts again from its start.
func (m *marquees) begin() {
	for k := range m.since {
		if !m.drawn[k] {
			delete(m.since, k)
		}
	}
	clear(m.drawn)
	m.next = 0
	m.now, m.still = time.Time{}, false
}

// marqueeAt is how far left (pixels) a line over pixels wider than its room is slid t after it was
// first shown, and how long until it next moves.
func marqueeAt(over int, t time.Duration, speed int) (int, time.Duration) {
	if over <= 0 || speed <= 0 {
		return 0, 0
	}
	slide := time.Duration(over) * time.Second / time.Duration(speed)
	cycle := 2 * (marqueeRest + slide)
	t %= cycle
	switch {
	case t < marqueeRest:
		return 0, marqueeRest - t
	case t < marqueeRest+slide:
		return int(int64(t-marqueeRest) * int64(speed) / int64(time.Second)), marqueeFrame
	case t < 2*marqueeRest+slide:
		return over, 2*marqueeRest + slide - t
	default:
		back := t - 2*marqueeRest - slide
		return over - int(int64(back)*int64(speed)/int64(time.Second)), marqueeFrame
	}
}

// marqueeText draws s at x on baseline in w pixels: as it is when it fits, and otherwise sliding
// within them (marqueeAt), at its start while the page is still (something over it, marquees.still),
// and cut where nothing set the frame's time.
func (r *renderer) marqueeText(face font.Face, s string, x, baseline, w int, c color.Color) {
	over := r.width(face, s) - w
	if over <= 0 {
		r.text(face, s, x, baseline, c)
		return
	}
	m := &r.marq
	now := m.now
	if now.IsZero() || w <= 0 {
		r.text(face, r.clipTo(face, s, w), x, baseline, c)
		return
	}
	if m.since == nil {
		m.since, m.drawn = map[string]time.Time{}, map[string]bool{}
	}
	since, ok := m.since[s]
	if !ok || since.After(now) {
		since = now
		m.since[s] = since
	}
	m.drawn[s] = true
	if r.over.record || m.still {
		// What is over the photo is being measured (the scrim goes by the text's room), or the page is
		// under something: the line is shown cut, and stays put.
		r.text(face, r.clipTo(face, s, w), x, baseline, c)
		return
	}
	off, next := marqueeAt(over, now.Sub(since), r.s(marqueeSpeed))
	if next > 0 && (m.next == 0 || next < m.next) {
		m.next = next
	}
	m2 := face.Metrics()
	room := image.Rect(x, baseline-m2.Ascent.Ceil()-r.s(4), x+w, baseline+m2.Descent.Ceil()+r.s(4)).Intersect(r.dst.Rect)
	if room.Empty() {
		return
	}
	// Drawn on its own and laid over the page, fading out at an edge text is slid past, so a letter
	// there goes softly rather than cut in half.
	if m.buf == nil || m.buf.Rect != room {
		m.buf = image.NewRGBA(room)
	} else {
		clear(m.buf.Pix)
	}
	full := r.dst
	r.dst = m.buf
	r.text(face, s, x-off, baseline, c)
	r.dst = full
	fade := min(r.s(marqueeFade), room.Dx()/4)
	marqueeFadeEdges(m.buf, fade, off > 0, off < over)
	draw.Draw(full, room, m.buf, room.Min, draw.Over)
}

// marqueeFadeEdges fades img out over fade pixels at its left and right edges, as asked: the colors
// are premultiplied, so all four channels go down together.
func marqueeFadeEdges(img *image.RGBA, fade int, left, right bool) {
	if fade <= 0 {
		return
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	for col := range fade {
		k := uint32((col*255 + fade/2) / fade)
		for _, at := range [2]struct {
			on bool
			x  int
		}{{left, col}, {right, w - 1 - col}} {
			if !at.on {
				continue
			}
			for y := range h {
				i := y*img.Stride + at.x*4
				px := img.Pix[i : i+4 : i+4]
				px[0] = uint8(uint32(px[0]) * k / 255)
				px[1] = uint8(uint32(px[1]) * k / 255)
				px[2] = uint8(uint32(px[2]) * k / 255)
				px[3] = uint8(uint32(px[3]) * k / 255)
			}
		}
	}
}
