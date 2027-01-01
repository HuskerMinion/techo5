//go:build !dot && !panel

package video

import (
	"testing"
	"time"
)

func extSession() *session {
	s := newSession(1, Request{}, nil, Screen{W: 960, H: 480}, 480, 960)
	s.stream = true
	return s
}

// The first clock report puts queued frames back on the stream's own times (hwBase 0) and the clock
// then follows the report.
func TestExtClockFirstReportRebasesFrames(t *testing.T) {
	s := extSession()
	s.hwBase = 100 * time.Second
	s.ready = []*Frame{{PTS: 0, HasPTS: true}, {PTS: 33 * time.Millisecond, HasPTS: true}}
	s.setExtClock(100*time.Second, false, 1)
	if s.hwBase != 0 || s.ready[0].PTS != 100*time.Second || s.ready[1].PTS != 100*time.Second+33*time.Millisecond {
		t.Fatalf("hwBase %v, frames %v %v", s.hwBase, s.ready[0].PTS, s.ready[1].PTS)
	}
	if c := s.clock(); c < 100*time.Second || c > 100*time.Second+50*time.Millisecond {
		t.Fatalf("clock %v right after a 100 s report", c)
	}
}

// Small differences are ignored, middling ones met a part at a time, large ones jumped to; a pause
// freezes the clock and counts as paused.
func TestExtClockIgnoreSlewSnapPause(t *testing.T) {
	s := extSession()
	s.setExtClock(10*time.Second, true, 1) // paused: the clock stands at 10 s
	if c := s.clock(); c != 10*time.Second {
		t.Fatalf("paused clock %v", c)
	}
	if !s.paused() {
		t.Fatal("a paused report should pause the session")
	}
	s.setExtClock(10*time.Second+10*time.Millisecond, true, 1) // within extIgnore
	if c := s.clock(); c != 10*time.Second {
		t.Fatalf("a 10 ms difference moved the clock to %v", c)
	}
	s.setExtClock(10*time.Second+100*time.Millisecond, true, 1) // slew: 30% of 100 ms
	if c := s.clock(); c != 10*time.Second+30*time.Millisecond {
		t.Fatalf("slew gave %v, want 10.030 s", c)
	}
	s.setExtClock(20*time.Second, true, 1) // snap
	if c := s.clock(); c != 20*time.Second {
		t.Fatalf("snap gave %v", c)
	}
	s.setExtClock(5*time.Second, true, 1) // a seek back snaps back too
	if c := s.clock(); c != 5*time.Second {
		t.Fatalf("snap back gave %v", c)
	}
	s.setExtClock(5*time.Second, false, 1) // playing: the clock runs
	time.Sleep(60 * time.Millisecond)
	if c := s.clock(); c < 5*time.Second+40*time.Millisecond || c > 5*time.Second+500*time.Millisecond {
		t.Fatalf("running clock %v after 60 ms", c)
	}
	if s.paused() {
		t.Fatal("a playing report should not leave the session paused")
	}
}

// A frame is shown when the add-on's clock reaches it: early frames wait, overtaken ones are dropped.
func TestExtClockPacesFrames(t *testing.T) {
	s := extSession()
	s.setExtClock(50*time.Second, true, 1)
	s.ready = []*Frame{
		{PTS: 49 * time.Second, HasPTS: true},
		{PTS: 49*time.Second + 500*time.Millisecond, HasPTS: true},
		{PTS: 51 * time.Second, HasPTS: true},
	}
	fr, wait := s.next()
	if fr == nil || fr.PTS != 49*time.Second+500*time.Millisecond {
		t.Fatalf("got %v (wait %v), want the 49.5 s frame with the 49 s one dropped", fr, wait)
	}
	fr, wait = s.next()
	if fr != nil || wait < 900*time.Millisecond || wait > 1100*time.Millisecond {
		t.Fatalf("the 51 s frame should wait about 1 s at clock 50 s: frame %v, wait %v", fr, wait)
	}
}

// A jump back drops the queued frames from where the clock was, so the picture does not wait for
// the clock to come back round to them.
func TestExtClockJumpBackDropsFramesAhead(t *testing.T) {
	s := extSession()
	s.setExtClock(60*time.Second, true, 1)
	s.ready = []*Frame{
		{PTS: 60 * time.Second, HasPTS: true},
		{PTS: 61 * time.Second, HasPTS: true},
	}
	s.setExtClock(5*time.Second, true, 1)
	if len(s.ready) != 0 {
		t.Fatalf("%d frames from 60 s kept after a jump back to 5 s", len(s.ready))
	}
	// A jump forward keeps what is queued (the early frames drop as the clock passes them).
	s.ready = []*Frame{{PTS: 5 * time.Second, HasPTS: true}}
	s.setExtClock(30*time.Second, true, 1)
	if len(s.ready) != 1 {
		t.Fatal("a jump forward dropped queued frames")
	}
}

// At twice the speed a frame 1 s of stream time ahead is half a second of wall time away.
func TestExtClockWaitScalesWithRate(t *testing.T) {
	s := extSession()
	s.setExtClock(10*time.Second, false, 2)
	s.ready = []*Frame{{PTS: 11 * time.Second, HasPTS: true}}
	_, wait := s.next()
	if wait < 400*time.Millisecond || wait > 520*time.Millisecond {
		t.Fatalf("wait %v at rate 2 for a frame 1 s ahead, want about 0.5 s", wait)
	}
}
