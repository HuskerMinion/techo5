//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

func TestMarqueeAtRestsSlidesAndComesBack(t *testing.T) {
	const over, speed = 100, 50 // two seconds to slide
	for _, c := range []struct {
		at       time.Duration
		off      int
		nextOver time.Duration // the next frame comes no later than this
	}{
		{0, 0, marqueeRest},
		{marqueeRest - time.Second, 0, time.Second},
		{marqueeRest + time.Second, 50, marqueeFrame},
		{marqueeRest + 2*time.Second + time.Second, over, marqueeRest},
		{2*marqueeRest + 2*time.Second + time.Second, 50, marqueeFrame},
		{2 * (marqueeRest + 2*time.Second), 0, marqueeRest}, // round again
	} {
		off, next := marqueeAt(over, over, c.at, speed)
		if off != c.off || next <= 0 || next > c.nextOver {
			t.Errorf("at %v: off %d next %v, want off %d next in (0, %v]", c.at, off, next, c.off, c.nextOver)
		}
	}
	if off, next := marqueeAt(0, 0, time.Hour, speed); off != 0 || next != 0 {
		t.Errorf("a line that fits: off %d next %v, want 0 0", off, next)
	}
}

// A line sliding with a longer one keeps the longer one's cycle: they start together, the shorter waits
// at its end, they start back together and the shorter waits at its start, so after any number of
// rounds they are where they were in the first.
func TestMarqueeAtKeepsTheLongerLinesPace(t *testing.T) {
	const short, long, speed = 50, 150, 50 // one second and three seconds to slide
	slide := 3 * time.Second
	cycle := 2 * (marqueeRest + slide)
	for _, round := range []time.Duration{0, 7 * cycle} {
		for _, c := range []struct {
			at        time.Duration
			off, offL int
		}{
			{marqueeRest / 2, 0, 0},
			{marqueeRest + 500*time.Millisecond, 25, 25},
			{marqueeRest + 2*time.Second, short, 100}, // the short one waits at its end
			{2*marqueeRest + slide - time.Millisecond, short, long},
			{2*marqueeRest + slide + 500*time.Millisecond, short - 25, long - 25}, // back together
			{2*marqueeRest + slide + 2*time.Second, 0, 50},                        // the short one home
			{cycle + marqueeRest/2, 0, 0},
		} {
			off, next := marqueeAt(short, long, round+c.at, speed)
			offL, _ := marqueeAt(long, long, round+c.at, speed)
			if off != c.off || offL != c.offL || next <= 0 {
				t.Errorf("at %v: short %d long %d (next %v), want %d %d", round+c.at, off, offL, next, c.off, c.offL)
			}
		}
	}
}

// The music strip's two long lines (the song, the station) of different lengths keep one cycle as frames
// go by, and a line that changes starts them both again.
func TestTheStripsTwoLongLinesStayTogether(t *testing.T) {
	at := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	s := scene{now: at, phase: "idle", strip: true, playing: true,
		radio: home.Radio{Playing: true, Now: "Radio Nowy Świat, the Station With a Name Long Enough to Slide in the Strip",
			Title: "Xmas in February (Live at the Somewhere Hall, 1989, the whole of it)", Artist: "Lou Reed", Music: true}}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	together := func(when string) {
		t.Helper()
		if len(r.marq.kept) != 2 {
			t.Fatalf("%s: %d sliding lines, want 2", when, len(r.marq.kept))
		}
		a, b := r.marq.kept[0], r.marq.kept[1]
		if a.over == b.over {
			t.Fatalf("%s: the lines are over by the same %d: no test", when, a.over)
		}
		if !a.since.Equal(b.since) || a.pace != b.pace || a.pace != max(a.over, b.over) {
			t.Fatalf("%s: since %v / %v, pace %d / %d (over %d, %d): not one cycle", when, a.since, b.since, a.pace, b.pace, a.over, b.over)
		}
	}
	for i := range 40 {
		s.now = at.Add(time.Duration(i) * 1700 * time.Millisecond)
		r.draw(s)
		if i > 0 {
			together("frame " + time.Duration(i*1700*int(time.Millisecond)).String())
		}
	}
	s.radio.Artist = "Lou Reed and the Band"
	changed := s.now.Add(time.Second)
	for i := range 3 {
		s.now = changed.Add(time.Duration(i) * time.Second)
		r.draw(s)
	}
	together("after the artist changed")
	if !r.marq.kept[0].since.Equal(changed) {
		t.Fatalf("after the artist changed the cycle started at %v, want %v", r.marq.kept[0].since, changed)
	}
}

// A song title too long for the playing page slides after its rest (and asks for the frames to
// do it), stays put under the drawer, and a short one asks for nothing.
func TestNowPlayingLongTitleSlides(t *testing.T) {
	for _, modern := range []bool{false, true} {
		at := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
		long := nowPlayingTimerScene(at, modern)
		long.radio.Title = "Wonderful Christmastime (Remastered 2011 Version With A Rather Long Name)"
		long.radio.Artist = "Paul McCartney, Wings, The London Symphony Orchestra and Choir of Somewhere"

		r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		r.draw(long)
		if r.marq.next <= 0 || r.marq.next > marqueeRest {
			t.Fatalf("modern %v: next frame %v, want within the rest", modern, r.marq.next)
		}
		first := bytes.Clone(r.dst.Pix)

		long.now = at.Add(marqueeRest + 2*time.Second)
		r.draw(long)
		if r.marq.next != marqueeFrame {
			t.Fatalf("modern %v: sliding, next frame %v, want %v", modern, r.marq.next, marqueeFrame)
		}
		if bytes.Equal(first, r.dst.Pix) {
			t.Fatalf("modern %v: the long lines did not move", modern)
		}

		under := long
		under.showDrawer = true
		r.draw(under)
		if r.marq.next != 0 {
			t.Fatalf("modern %v: under the drawer, next frame %v, want none", modern, r.marq.next)
		}

		short := nowPlayingTimerScene(at, modern)
		rs := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		rs.draw(short)
		if rs.marq.next != 0 {
			t.Fatalf("modern %v: a short title asks for a frame in %v", modern, rs.marq.next)
		}
	}
}

// The clock page's music strip slides a long song and source the same way, and its frames stop when
// it is short.
func TestMusicStripLongTitleSlides(t *testing.T) {
	at := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	s := scene{now: at, phase: "idle", strip: true, playing: true,
		radio: home.Radio{Playing: true, Now: "Radio Nowy Świat", Title: "Xmas in February (Live at the Somewhere Hall, 1989)", Artist: "Lou Reed", Music: true}}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	r.draw(s)
	if r.marq.next <= 0 || r.marq.next > marqueeRest {
		t.Fatalf("next frame %v, want within the rest", r.marq.next)
	}
	first := bytes.Clone(r.dst.Pix)
	s.now = at.Add(marqueeRest + 2*time.Second)
	r.draw(s)
	if r.marq.next != marqueeFrame || bytes.Equal(first, r.dst.Pix) {
		t.Fatalf("sliding: next frame %v, moved %v", r.marq.next, !bytes.Equal(first, r.dst.Pix))
	}
	s.radio.Title, s.radio.Artist, s.radio.Now = "SOS", "ABBA", "RNŚ"
	r.draw(s)
	if r.marq.next != 0 {
		t.Fatalf("a short song asks for a frame in %v", r.marq.next)
	}
}

// Moving only the music strip's sliding lines over the clock frame drawn last (marqueeAgain) gives
// the very pixels drawing the whole clock page at that moment gives, and asks for the next frame at
// marqueeQuick while they slide; over the drawer nothing is kept to move.
func TestTheStripsLinesMovedAloneAreTheWholeFrame(t *testing.T) {
	for _, skin := range []string{"", skinFieldNotes} {
		keepPalette(t)
		oldPreview := skinPreview
		skinPreview = skin
		applyTheme(current())
		at := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
		long := scene{now: at, phase: "idle", strip: true, playing: true,
			radio: home.Radio{Now: "Radio GRA Toruń", Title: "Wonderful Christmastime (Remastered 2011 Version With A Rather Long Name)",
				Artist: "Paul McCartney, Wings, The London Symphony Orchestra and Choir of Somewhere"}}
		a := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		b := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		a.draw(long)
		b.draw(long)
		whole := long
		whole.now = at.Add(marqueeRest + 500*time.Millisecond)
		a.draw(whole)
		a.marqueeSettle()
		if !a.marq.settled {
			t.Fatalf("skin %q: the strip's lines over the clock were not kept to move alone", skin)
		}
		for _, after := range []time.Duration{16, 160, 400} {
			now := whole.now.Add(after * time.Millisecond)
			if !a.marqueeAgain(now) {
				t.Fatalf("skin %q: the lines were not moved alone", skin)
			}
			if a.marq.next != marqueeQuick {
				t.Fatalf("skin %q: sliding alone, next frame %v, want %v", skin, a.marq.next, marqueeQuick)
			}
			same := long
			same.now = now
			b.draw(same)
			if !bytes.Equal(a.dst.Pix, b.dst.Pix) {
				t.Fatalf("skin %q +%v: the lines moved alone are not the frame drawn whole", skin, after)
			}
		}
		under := whole
		under.showDrawer = true
		a.draw(under)
		a.marqueeSettle()
		if a.marq.settled || a.marqueeAgain(under.now) {
			t.Fatalf("skin %q: under the drawer the lines were kept to move", skin)
		}
		skinPreview = oldPreview
	}
}
