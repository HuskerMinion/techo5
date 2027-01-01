package camstream

import (
	"testing"
	"time"
)

// The RTP clock is 90 kHz in whole numbers, and wraps at 2^32 (13 h 15 min 21 s) rather than stopping there.
func TestRTPClockWraps(t *testing.T) {
	if got := rtpClock(1500 * time.Millisecond); got != 135000 {
		t.Errorf("1.5 s is %d, want 135000", got)
	}
	a, b := rtpClock(47721*time.Second), rtpClock(47723*time.Second)
	if b-a != 180000 || b > a {
		t.Errorf("no wrap at 2^32: %d then %d", a, b)
	}
	if d := 30 * 24 * time.Hour; rtpClock(d+time.Second)-rtpClock(d) != 90000 {
		t.Error("a month in, a second is not 90000 ticks")
	}
}
