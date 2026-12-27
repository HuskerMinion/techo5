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
// Two such lines (a song and its artist) slide together: they start at the same moment, at the same
// speed, the shorter waits at its end for the longer, and both start back together, so they never
// drift apart.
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
	// kept are the frame's sliding lines with the page under each, for the frames that move only
	// them (marqueeAgain); settled is the frame having ended with nothing drawn over them since.
	kept    []marqueeLine
	settled bool
	// pace and paceSince are the last frame's sliding lines together: the most any of them is over its
	// room, which sets the length of the one cycle they all keep, and the latest any of them was first
	// shown, when that cycle started (a line that changes starts them all again).
	pace      int
	paceSince time.Time
}

// On the clock page the music strip's line slid at 25 frames a second, each the whole page drawn again
// (21 ms on a Smart Display 8, its clock, weather and the strip's buttons) to move a line of text: it
// stepped rather than slid. While the clock shows what it showed (clockFrameKey), a frame now puts
// back the page under each sliding line and draws only the line where it has got to, a millisecond or
// two, at marqueeQuick.
const marqueeQuick = 16 * time.Millisecond

// marqueeLine is a sliding line as a frame drew it: where, what, and the page under it.
type marqueeLine struct {
	room              image.Rectangle
	under             []byte // the page in room before the line
	face              font.Face
	s                 string
	x, baseline, over int
	fade              int
	c                 color.Color
	pace              int
	since             time.Time
	buf               *image.RGBA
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
	m.pace, m.paceSince = 0, time.Time{}
	for _, l := range m.kept {
		m.pace = max(m.pace, l.over)
		if l.since.After(m.paceSince) {
			m.paceSince = l.since
		}
	}
	m.next = 0
	m.now, m.still = time.Time{}, false
	m.kept, m.settled = m.kept[:0], false
}

// marqueeAt is how far left (pixels) a line over pixels wider than its room is slid t after it was
// first shown, and how long until it next moves. pace is the most any line sliding with it is over
// (itself, when alone): the cycle is that line's, and a shorter one waits at either end for it.
func marqueeAt(over, pace int, t time.Duration, speed int) (int, time.Duration) {
	if over <= 0 || speed <= 0 {
		return 0, 0
	}
	pace = max(pace, over)
	slide := time.Duration(pace) * time.Second / time.Duration(speed)
	cycle := 2 * (marqueeRest + slide)
	t %= cycle
	moved := func(d time.Duration) int { return int(int64(d) * int64(speed) / int64(time.Second)) }
	switch {
	case t < marqueeRest:
		return 0, marqueeRest - t
	case t < marqueeRest+slide:
		if off := moved(t - marqueeRest); off < over {
			return off, marqueeFrame
		}
		return over, 2*marqueeRest + slide - t
	case t < 2*marqueeRest+slide:
		return over, 2*marqueeRest + slide - t
	default:
		if back := moved(t - 2*marqueeRest - slide); back < over {
			return over - back, marqueeFrame
		}
		return 0, cycle - t + marqueeRest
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
	// The cycle the lines on the page keep together (marquees.pace): from the last frame's lines, as this
	// one's are not all drawn yet. A line new to the page starts at its start with the rest anyway.
	pace := max(over, m.pace)
	if m.paceSince.After(since) && !m.paceSince.After(now) {
		since = m.paceSince
	}
	if r.over.record || m.still {
		// What is over the photo is being measured (the scrim goes by the text's room), or the page is
		// under something: the line is shown cut, and stays put.
		r.text(face, r.clipTo(face, s, w), x, baseline, c)
		return
	}
	off, next := marqueeAt(over, pace, now.Sub(since), r.s(marqueeSpeed))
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
	under := pixelsIn(full, room)
	draw.Draw(full, room, m.buf, room.Min, draw.Over)
	m.kept = append(m.kept, marqueeLine{room: room, under: under, face: face, s: s,
		x: x, baseline: baseline, over: over, pace: pace, fade: fade, c: c, since: since})
}

// pixelsIn is a copy of img's pixels in b, a row after another.
func pixelsIn(img *image.RGBA, b image.Rectangle) []byte {
	out := make([]byte, 0, 4*b.Dx()*b.Dy())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		i := img.PixOffset(b.Min.X, y)
		out = append(out, img.Pix[i:i+4*b.Dx()]...)
	}
	return out
}

// putPixels puts back into img's b the pixels pixelsIn took from it.
func putPixels(img *image.RGBA, b image.Rectangle, p []byte) {
	w := 4 * b.Dx()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		i := img.PixOffset(b.Min.X, y)
		copy(img.Pix[i:i+w], p[(y-b.Min.Y)*w:])
	}
}

// marqueeSettle is the end of a frame drawn whole: its sliding lines can be moved alone after
// (marqueeAgain) when moving them to where they are now gives the very pixels the frame has, nothing
// drawn over them since (the volume slider, a skin's look laid over the whole frame).
func (r *renderer) marqueeSettle() {
	m := &r.marq
	m.settled = false
	if len(m.kept) == 0 || m.now.IsZero() {
		return
	}
	shown := make([][]byte, len(m.kept))
	for i, l := range m.kept {
		if !l.room.In(r.dst.Rect) {
			return
		}
		shown[i] = pixelsIn(r.dst, l.room)
	}
	next := m.next
	r.marqueeLines(m.now)
	m.next = next
	same := true
	for i, l := range m.kept {
		if string(pixelsIn(r.dst, l.room)) != string(shown[i]) {
			same = false
		}
	}
	if !same {
		for i, l := range m.kept {
			putPixels(r.dst, l.room, shown[i])
		}
		return
	}
	m.settled = true
}

// marqueeAgain moves the sliding lines of the frame last drawn whole on the canvas as it is, to where
// they are at now, and sets when they next move; false, drawing nothing, when that frame had none or
// drew over them.
func (r *renderer) marqueeAgain(now time.Time) bool {
	m := &r.marq
	if !m.settled || len(m.kept) == 0 {
		return false
	}
	r.marqueeLines(now)
	if m.next == marqueeFrame {
		m.next = marqueeQuick
	}
	return true
}

// marqueeLines puts back the page under the kept lines, the last first, then draws them in their
// order where they are at now, as the frame drew them: rooms that touch come out as they did.
func (r *renderer) marqueeLines(now time.Time) {
	m := &r.marq
	for i := len(m.kept) - 1; i >= 0; i-- {
		putPixels(r.dst, m.kept[i].room, m.kept[i].under)
	}
	m.next = 0
	for i := range m.kept {
		l := &m.kept[i]
		off, next := marqueeAt(l.over, l.pace, now.Sub(l.since), r.s(marqueeSpeed))
		if next > 0 && (m.next == 0 || next < m.next) {
			m.next = next
		}
		if l.buf == nil {
			l.buf = image.NewRGBA(l.room)
		} else {
			clear(l.buf.Pix)
		}
		full := r.dst
		r.dst = l.buf
		r.text(l.face, l.s, l.x-off, l.baseline, l.c)
		r.dst = full
		marqueeFadeEdges(l.buf, l.fade, off > 0, off < l.over)
		draw.Draw(full, l.room, l.buf, l.room.Min, draw.Over)
	}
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
