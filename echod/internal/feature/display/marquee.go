//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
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
	marqueeFrame = 40 * time.Millisecond   // the least between two frames drawn whole while it slides
	marqueeFade  = 24                      // Show 5 pixels at an edge text is slid past
)

// marquees is what the renderer keeps of the sliding lines: since when each has been shown (a line
// new to the page starts at its start), which the frame under way drew, and how soon the next frame
// is wanted for them to move (0: none slides): next for a frame drawn whole, no sooner than
// marqueeFrame, and step for the lines alone, when the first of them next moves a pixel.
type marquees struct {
	since map[string]time.Time
	drawn map[string]bool
	next  time.Duration
	step  time.Duration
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
// stepped rather than slid. Now, while the page shows what it showed, a frame puts back the page under
// each sliding line and draws only the line where it has got to, a millisecond or two, as each pixel
// it moves comes due (marquees.step) but no sooner than marqueeQuick, about the panel's refresh; one
// in which no line has moved a pixel draws nothing and is not shown (marqueeAgain). The clock page
// knows it shows what it showed by its key (clockFrameKey); any other page (Now Playing) by nothing
// having woken the frame loop within the second it was drawn whole, nor its own wait being up.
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
	off               int // where it is drawn now
	buf               *image.RGBA
	// strip is the whole line drawn once, over pixels wider than room, for the frames that move it
	// alone to take where it has got to from (rather than draw its text again each time).
	strip *image.RGBA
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
	m.next, m.step = 0, 0
	m.now, m.still = time.Time{}, false
	m.kept, m.settled = m.kept[:0], false
}

// marqueeAt is how far left (pixels) a line over pixels wider than its room is slid t after it was
// first shown, and how long until it next moves a pixel. pace is the most any line sliding with it is
// over (itself, when alone): the cycle is that line's, and a shorter one waits at either end for it.
func marqueeAt(over, pace int, t time.Duration, speed int) (int, time.Duration) {
	if over <= 0 || speed <= 0 {
		return 0, 0
	}
	pace = max(pace, over)
	slide := time.Duration(pace) * time.Second / time.Duration(speed)
	cycle := 2 * (marqueeRest + slide)
	t %= cycle
	moved := func(d time.Duration) int { return int(int64(d) * int64(speed) / int64(time.Second)) }
	// The time from d into a slide to its pixel n.
	until := func(d time.Duration, n int) time.Duration {
		return max(time.Duration(n)*time.Second/time.Duration(speed)-d, time.Millisecond)
	}
	switch {
	case t < marqueeRest:
		return 0, marqueeRest - t
	case t < marqueeRest+slide:
		if off := moved(t - marqueeRest); off < over {
			return off, until(t-marqueeRest, off+1)
		}
		return over, 2*marqueeRest + slide - t
	case t < 2*marqueeRest+slide:
		return over, 2*marqueeRest + slide - t
	default:
		if back := moved(t - 2*marqueeRest - slide); back < over {
			return over - back, until(t-2*marqueeRest-slide, back+1)
		}
		return 0, cycle - t + marqueeRest
	}
}

// want is a line's next move, due in next (0: it does not move): the soonest of the frame's lines'.
func (m *marquees) want(next time.Duration) {
	if next <= 0 {
		return
	}
	if m.step == 0 || next < m.step {
		m.step = next
	}
	if whole := max(next, marqueeFrame); m.next == 0 || whole < m.next {
		m.next = whole
	}
}

// quick is the next frame asked for the lines alone, after a frame drawn whole that can be followed
// by such frames (marquees.settled): at the first one's next pixel, no sooner than marqueeQuick.
func (m *marquees) quick() {
	if m.step > 0 {
		m.next = max(m.step, marqueeQuick)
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
	m.want(next)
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
	overOnto(full, room, m.buf)
	m.kept = append(m.kept, marqueeLine{room: room, under: under, face: face, s: s,
		x: x, baseline: baseline, over: over, pace: pace, fade: fade, c: c, since: since, off: off})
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
	next, step := m.next, m.step
	r.marqueeLines(m.now, true)
	m.next, m.step = next, step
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
// they are at now, and sets when the first of them next moves (marquees.quick). ok is false, drawing
// nothing, when that frame had none or drew over them; moved is false when none has moved a pixel
// since it was last drawn, and nothing was drawn: there is nothing new to show.
func (r *renderer) marqueeAgain(now time.Time) (ok, moved bool) {
	m := &r.marq
	if !m.settled || len(m.kept) == 0 {
		return false, false
	}
	moved = r.marqueeLines(now, false)
	m.quick()
	return true, moved
}

// marqueeLines puts back the page under the kept lines, the last first, then draws them in their
// order where they are at now, as the frame drew them: rooms that touch come out as they did. Unless
// all is set it does neither when no line is anywhere new, and says whether it drew.
func (r *renderer) marqueeLines(now time.Time, all bool) bool {
	m := &r.marq
	m.next, m.step = 0, 0
	offs := make([]int, len(m.kept))
	moved := all
	for i, l := range m.kept {
		off, next := marqueeAt(l.over, l.pace, now.Sub(l.since), r.s(marqueeSpeed))
		m.want(next)
		offs[i] = off
		moved = moved || off != l.off
	}
	if !moved {
		return false
	}
	for i := len(m.kept) - 1; i >= 0; i-- {
		putPixels(r.dst, m.kept[i].room, m.kept[i].under)
	}
	for i := range m.kept {
		l := &m.kept[i]
		off := offs[i]
		l.off = off
		if l.strip == nil {
			// The text is drawn at whole pixels, so the strip slid by off is the line drawn off further
			// left; marqueeSettle checks it comes out as the frame drew it.
			l.strip = image.NewRGBA(image.Rect(l.room.Min.X, l.room.Min.Y, l.room.Max.X+l.over, l.room.Max.Y))
			full := r.dst
			r.dst = l.strip
			r.text(l.face, l.s, l.x, l.baseline, l.c)
			r.dst = full
		}
		if l.buf == nil {
			l.buf = image.NewRGBA(l.room)
		}
		w := 4 * l.room.Dx()
		for y := range l.room.Dy() {
			i := l.strip.PixOffset(l.room.Min.X+off, l.room.Min.Y+y)
			copy(l.buf.Pix[y*l.buf.Stride:y*l.buf.Stride+w], l.strip.Pix[i:i+w])
		}
		marqueeFadeEdges(l.buf, l.fade, off > 0, off < l.over)
		overOnto(r.dst, l.room, l.buf)
	}
	return true
}

// overOnto lays src (premultiplied, as image.RGBA is) over dst in b, giving what draw.Draw with
// draw.Over gives, a pixel at a time the same way; a pixel of a line with nothing in it (most, between
// and around its letters) leaves dst as it is, and a solid one is copied.
func overOnto(dst *image.RGBA, b image.Rectangle, src *image.RGBA) {
	b = b.Intersect(dst.Rect).Intersect(src.Rect)
	const m = 1<<16 - 1
	w := 4 * b.Dx()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		di, si := dst.PixOffset(b.Min.X, y), src.PixOffset(b.Min.X, y)
		d, s := dst.Pix[di:di+w:di+w], src.Pix[si:si+w:si+w]
		for i := 0; i < w; i += 4 {
			sp := s[i : i+4 : i+4]
			switch sa := sp[3]; {
			case sa == 0 && sp[0]|sp[1]|sp[2] == 0:
			case sa == 0xff:
				copy(d[i:i+4], sp)
			default:
				dp := d[i : i+4 : i+4]
				a := (m - uint32(sa)*0x101) * 0x101
				dp[0] = uint8((uint32(dp[0])*a/m + uint32(sp[0])*0x101) >> 8)
				dp[1] = uint8((uint32(dp[1])*a/m + uint32(sp[1])*0x101) >> 8)
				dp[2] = uint8((uint32(dp[2])*a/m + uint32(sp[2])*0x101) >> 8)
				dp[3] = uint8((uint32(dp[3])*a/m + uint32(sa)*0x101) >> 8)
			}
		}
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
