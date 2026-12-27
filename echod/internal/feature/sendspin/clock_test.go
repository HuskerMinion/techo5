package sendspin

import (
	"testing"
	"time"
)

// A device with no battery starts in 1970, and Home Assistant sets the clock after the first round
// (techo5-dot#199): the estimate made before it still holds after it, and so does the time to play at.
func TestTheClockHoldsThroughTheTimeBeingSet(t *testing.T) {
	was := startedAt
	startedAt = (17 * time.Second).Microseconds() // the wall clock says today; when TECHO5 started it said this
	defer func() { startedAt = was }()

	const ahead = int64(2_511_873_716_121) // the server's clock over the device's, as in that report
	c := NewClock()
	round := func() {
		at := Micros()
		c.Round(at-3000, at-2000+ahead, at-1500+ahead, at-500)
	}
	near := func(what string, got, want, within time.Duration) {
		t.Helper()
		if d := got - want; d < -within || d > within {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}
	for range 3 {
		round()
		near("the server's clock", time.Duration(c.Server()-Micros())*time.Microsecond, time.Duration(ahead)*time.Microsecond, 20*time.Millisecond)
		near("a chunk for 300 ms from now", c.Until(Micros()+ahead+300_000), 300*time.Millisecond, 20*time.Millisecond)
	}
}

// Micros starts from the wall clock and counts on from there, and never back.
func TestMicrosCountsOn(t *testing.T) {
	last := Micros()
	if d := time.Duration(time.Now().UnixMicro()-last) * time.Microsecond; d < -time.Second || d > time.Second {
		t.Errorf("%v from the wall clock", d)
	}
	for range 1000 {
		now := Micros()
		if now < last {
			t.Fatalf("went back from %d to %d", last, now)
		}
		last = now
	}
}
