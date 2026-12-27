//go:build !panel

package speaker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// A storm as reported runs at 14 underruns a second. The first reset comes within a few seconds, and one that
// does not help is tried again less and less often.
func TestStormAsksForResetsFurtherAndFurtherApart(t *testing.T) {
	var s storm
	start := time.Unix(1000, 0)
	var at []time.Duration
	for d := time.Duration(0); d < 5*time.Minute; d += 70 * time.Millisecond {
		if s.underrun(start.Add(d)) {
			at = append(at, d)
		}
	}
	if len(at) < 5 || at[0] > 4*time.Second {
		t.Fatalf("resets at %v, want the first within 4 s and more after it", at)
	}
	for i := 1; i < len(at); i++ {
		want := min(stormWait<<(i-1), stormWaitMost)
		if got := at[i] - at[i-1]; got < want || got > want+stormWithin {
			t.Errorf("reset %d came %v after the one before it, want %v", i+1, got, want)
		}
	}
}

// A busy processor's underruns, one a second, are no storm.
func TestScatteredUnderrunsAreNoStorm(t *testing.T) {
	var s storm
	start := time.Unix(1000, 0)
	for i := range 3600 {
		if s.underrun(start.Add(time.Duration(i) * time.Second)) {
			t.Fatalf("underrun %d, one a second, was taken for a storm", i+1)
		}
	}
}

// After a long calm the next storm is met as quickly as the first.
func TestStormAfterACalmStartsOver(t *testing.T) {
	s := storm{reset: time.Unix(1000, 0), wait: stormWaitMost}
	now := time.Unix(1000, 0).Add(stormCalm + time.Second)
	for i := range stormCount {
		if got, want := s.underrun(now.Add(time.Duration(i)*70*time.Millisecond)), i == stormCount-1; got != want {
			t.Fatalf("underrun %d: reset %v, want %v", i+1, got, want)
		}
	}
	if s.wait != stormWait {
		t.Errorf("the wait after it is %v, want %v", s.wait, stormWait)
	}
}

// send gives a storming stream up where the board resets one, and keeps at it everywhere else.
func TestSendGivesUpAStormingStream(t *testing.T) {
	p := &Player{stormReset: true}
	writes := 0
	w := writerFunc(func([]byte) (int, error) { writes++; return 0, alsa.ErrUnderrun })
	if err := p.send(context.Background(), w, make([]byte, 8)); !errors.Is(err, errStorm) {
		t.Fatalf("send = %v, want errStorm", err)
	}
	if writes != stormCount || p.Underruns() != stormCount {
		t.Errorf("%d writes, %d underruns, want %d of each", writes, p.Underruns(), stormCount)
	}

	p = &Player{}
	writes = 0
	w = func(b []byte) (int, error) {
		if writes++; writes <= 3*stormCount {
			return 0, alsa.ErrUnderrun
		}
		return len(b), nil
	}
	if err := p.send(context.Background(), w, make([]byte, 8)); err != nil {
		t.Errorf("send = %v on a board that resets nothing", err)
	}
}
