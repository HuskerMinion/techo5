//go:build !dot && !spot && !panel

package mic

import (
	"errors"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
)

// The channel the echo canceller reads is the mix of the two speakers, and in mono, where the two
// are the same, it is exactly what was played.
func TestPutRefMixesTheFirstChannel(t *testing.T) {
	frame := make([]byte, 3*(RefFirst+2))
	var meter [athenaRefChannels]float64
	read := func(ch int) int32 { return audio.DecodeS24LE3(frame[3*(RefFirst+ch):]) }

	putRef(frame, 0.5, 0, &meter)
	if got, want := read(0), int32(0.25*(1<<23)); got != want {
		t.Errorf("stereo: first channel %d, want the mix %d", got, want)
	}
	if read(1) != 0 {
		t.Errorf("stereo: second channel %d, want it as played", read(1))
	}
	putRef(frame, 0.3, 0.3, &meter)
	if a, b := read(0), read(1); a != b {
		t.Errorf("mono: channels %d and %d, want the same", a, b)
	}
}

// The reference's lead over the microphones is told from both positions, whatever the time between the calls
// and one odd reading, in the reference's own frames.
func TestPairAhead(t *testing.T) {
	for name, tc := range map[string]struct {
		lead, refRate, micRate int
		odd                    int // added to one reading of the microphones
		want                   int
	}{
		"level":             {0, 16000, 16000, 0, 0},
		"ahead":             {47, 16000, 16000, 0, 47},
		"behind":            {-5, 16000, 16000, 0, -5},
		"one odd reading":   {47, 16000, 16000, 300, 47},
		"a reference of 48": {90, 48000, 96000, 0, 90},
	} {
		now, looks := 0, 0 // in units of 1/96000 s
		at := func(rate, lead int) int { now += 12; return now*rate/96000 + lead }
		ref := func() (int, error) { return 100 + at(tc.refRate, tc.lead), nil }
		mics := func() (int, error) {
			n := 100*tc.micRate/tc.refRate + at(tc.micRate, 0)
			if looks++; looks == 2 {
				n += tc.odd
			}
			return n, nil
		}
		if got, ok := pairAhead(ref, mics, tc.refRate, tc.micRate); !ok || got < tc.want-1 || got > tc.want+1 {
			t.Errorf("%s: %d, %v, want %d", name, got, ok, tc.want)
		}
	}
	if _, ok := pairAhead(func() (int, error) { return 0, errors.New("no position") }, func() (int, error) { return 0, nil }, 16000, 16000); ok {
		t.Error("a position that could not be read was used")
	}
}
