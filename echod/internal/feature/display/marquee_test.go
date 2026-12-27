//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"image/draw"
	"math/rand/v2"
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
		{marqueeRest + time.Second, 50, time.Second / speed},
		{marqueeRest + 2*time.Second + time.Second, over, marqueeRest},
		{2*marqueeRest + 2*time.Second + time.Second, 50, time.Second / speed},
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
			if ok, _ := a.marqueeAgain(now); !ok {
				t.Fatalf("skin %q: the lines were not moved alone", skin)
			}
			if a.marq.next < marqueeQuick || a.marq.next > marqueeFrame {
				t.Fatalf("skin %q: sliding alone, next frame %v, want %v to %v", skin, a.marq.next, marqueeQuick, marqueeFrame)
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
		if ok, _ := a.marqueeAgain(under.now); a.marq.settled || ok {
			t.Fatalf("skin %q: under the drawer the lines were kept to move", skin)
		}
		skinPreview = oldPreview
	}
}

// A frame of the lines alone in which none of them has moved a pixel draws nothing, and says so: it
// is not shown. Its next frame is at the first line's next pixel, no sooner than marqueeQuick.
func TestLinesAloneThatHaveNotMovedAreNotDrawn(t *testing.T) {
	at := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	s := nowPlayingTimerScene(at, false)
	s.radio.Title = "Wonderful Christmastime (Remastered 2011 Version With A Rather Long Name)"
	s.radio.Artist = "Paul McCartney, Wings, The London Symphony Orchestra and Choir of Somewhere"
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	r.draw(s)
	s.now = at.Add(marqueeRest + 500*time.Millisecond)
	r.draw(s)
	r.marqueeSettle()
	if !r.marq.settled {
		t.Fatal("the Now Playing page's lines were not kept to move alone")
	}
	before := bytes.Clone(r.dst.Pix)
	if ok, moved := r.marqueeAgain(s.now); !ok || moved || !bytes.Equal(before, r.dst.Pix) {
		t.Fatalf("at the frame's own time: ok %v moved %v, changed %v", ok, moved, !bytes.Equal(before, r.dst.Pix))
	}
	step := r.marq.next
	if step < marqueeQuick || step > marqueeFrame {
		t.Fatalf("next frame %v, want %v to %v", step, marqueeQuick, marqueeFrame)
	}
	if ok, moved := r.marqueeAgain(s.now.Add(step)); !ok || !moved || bytes.Equal(before, r.dst.Pix) {
		t.Fatalf("a pixel later: ok %v moved %v", ok, moved)
	}
}

// Now Playing's lines moved alone are the frame drawn whole at that moment, as the strip's are.
func TestNowPlayingsLinesMovedAloneAreTheWholeFrame(t *testing.T) {
	for _, modern := range []bool{false, true} {
		at := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
		s := nowPlayingTimerScene(at, modern)
		s.radio.Title = "Wonderful Christmastime (Remastered 2011 Version With A Rather Long Name)"
		s.radio.Artist = "Paul McCartney, Wings, The London Symphony Orchestra and Choir of Somewhere"
		a := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		b := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		a.draw(s)
		b.draw(s)
		s.now = at.Add(marqueeRest + 300*time.Millisecond)
		a.draw(s)
		a.marqueeSettle()
		if !a.marq.settled {
			t.Fatalf("modern %v: the lines were not kept to move alone", modern)
		}
		for _, after := range []time.Duration{20, 200, 600} {
			now := s.now.Add(after * time.Millisecond)
			if ok, _ := a.marqueeAgain(now); !ok {
				t.Fatalf("modern %v: the lines were not moved alone", modern)
			}
			same := s
			same.now = now
			b.draw(same)
			if !bytes.Equal(a.dst.Pix, b.dst.Pix) {
				t.Fatalf("modern %v +%v: the lines moved alone are not the frame drawn whole", modern, after)
			}
		}
	}
}

// Which frames move the lines alone: after one that drew them whole or moved them, with nothing in
// front of the clock's sky and the screen not wanting a frame of its own; on the clock while its key is
// the one drawn, elsewhere while nothing woke the loop, within the second the page was drawn in and
// before its own next frame.
func TestWhichFramesMoveTheLinesAlone(t *testing.T) {
	whole := time.Date(2026, 12, 25, 15, 0, 0, 100*int(time.Millisecond), time.UTC)
	d := &Display{r: newRenderer(image.NewRGBA(image.Rect(0, 0, 8, 8))), clockDrawn: "clock", clockDrawnAt: whole,
		marqWhole: whole, marqWait: 900 * time.Millisecond}
	dev := &fakeWanter{}
	soon := whole.Add(100 * time.Millisecond)
	for _, c := range []struct {
		name string
		set  func()
		may  bool
		ckey string
		now  time.Time
		want bool
	}{
		{"clock", nil, true, "clock", soon, true},
		{"clock, a second on", nil, true, "clock", whole.Add(3 * time.Second), true},
		{"clock with a photo fading", func() { d.marqCalm = false }, true, "clock", soon, true},
		{"clock with a photo fading, a second on", func() { d.marqCalm = false }, true, "clock", whole.Add(3 * time.Second), false},
		{"clock with a photo fading, its frame due", func() { d.marqCalm, d.marqWait = false, 50*time.Millisecond }, true, "clock", soon, false},
		{"clock changed", nil, true, "other", soon, false},
		{"after a frame of something else", nil, false, "clock", soon, false},
		{"now playing", func() { d.clockDrawn = "" }, true, "", soon, true},
		{"now playing, the next second", func() { d.clockDrawn = "" }, true, "", whole.Add(900 * time.Millisecond), false},
		{"now playing, its own frame due", func() { d.clockDrawn, d.marqWait = "", 50*time.Millisecond }, true, "", soon, false},
		{"now playing, poked", func() { d.clockDrawn, d.poked = "", true }, true, "", soon, false},
		{"now playing after the clock", nil, true, "", soon, false},
		{"the sky kept in front", func() { d.r.skyKept = true }, true, "clock", soon, false},
		{"the screen wants a frame", func() { dev.wants = true }, true, "clock", soon, false},
	} {
		d.poked, d.r.skyKept, dev.wants, d.marqWait, d.marqCalm, d.clockDrawn = false, false, false, 900*time.Millisecond, true, "clock"
		if c.set != nil {
			c.set()
		}
		if got, _ := d.linesAlone(c.may, c.ckey, c.now, dev); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestOverOntoLaysALineAsDrawOverDoes(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 8))
	b := image.Rect(3, 2, 40, 19)
	src := image.NewRGBA(b)
	for i := 0; i < len(src.Pix); i += 4 {
		var a uint8
		switch rng.IntN(4) {
		case 0: // nothing: most of a line
		case 1:
			a = 0xff
		default:
			a = uint8(rng.IntN(256))
		}
		for c := range 3 {
			src.Pix[i+c] = uint8(rng.IntN(int(a) + 1))
		}
		src.Pix[i+3] = a
	}
	want := image.NewRGBA(image.Rect(0, 0, 50, 30))
	for i := range want.Pix {
		want.Pix[i] = uint8(rng.IntN(256))
	}
	got := image.NewRGBA(want.Rect)
	copy(got.Pix, want.Pix)
	draw.Draw(want, b, src, b.Min, draw.Over)
	overOnto(got, b, src)
	if !bytes.Equal(got.Pix, want.Pix) {
		t.Fatal("overOnto laid the line differently from draw.Over")
	}
}

func TestAPagesOwnFrameOverdueAfterItsLinesComesAtOnce(t *testing.T) {
	d := &Display{marqWhole: time.Now().Add(-time.Second), marqWait: 500 * time.Millisecond}
	if got := d.linesWait(false, 16*time.Millisecond); got != 0 {
		t.Errorf("the page's own frame overdue: next in %v, want at once", got)
	}
	if got := d.linesWait(true, 16*time.Millisecond); got > 16*time.Millisecond {
		t.Errorf("the calm clock: next in %v, want the line's 16ms at most", got)
	}
	d.marqWhole = time.Now()
	if got := d.linesWait(false, 16*time.Millisecond); got != 16*time.Millisecond {
		t.Errorf("the page's own frame not due: next in %v, want the line's 16ms", got)
	}
	if got := d.linesWait(false, 2*time.Second); got > 500*time.Millisecond {
		t.Errorf("a line slower than the page's own frame: next in %v, want the page's", got)
	}
}

func TestTheCalmClocksLinesNeverSleepPastTheSecond(t *testing.T) {
	d := &Display{marqWhole: time.Now(), marqWait: time.Hour}
	// A line resting at either end asks for its next pixel marqueeRest away; the clock's next second
	// (a timer counting down, the minute turning) comes first.
	for _, next := range []time.Duration{marqueeRest, 0} {
		if got := d.linesWait(true, next); got > idleFrame || got <= 0 {
			t.Errorf("the calm clock, its line next moving in %v: next frame in %v, want by the next second", next, got)
		}
	}
}
