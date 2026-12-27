package detect

import (
	"math"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// The scale runs from nothing to certain without ever turning back, so a likelier word never counts for
// less, and the marks the stop word is judged by sit where the measurements put them (#1261).
func TestTheStopScaleRisesThroughItsMarks(t *testing.T) {
	last := -1.0
	for i := 0; i <= 1000; i++ {
		got := stopScale(float64(i) / 1000)
		if got <= last || got < 0 || got > 1 {
			t.Fatalf("stopScale(%.3f) = %v after %v", float64(i)/1000, got, last)
		}
		last = got
	}
	for _, k := range stopKnots {
		if got := stopScale(k[0]); math.Abs(got-k[1]) > 1e-9 {
			t.Errorf("stopScale(%v) = %v, want %v", k[0], got, k[1])
		}
	}
	if stopScale(-0.1) != 0 || stopScale(1.1) != 1 {
		t.Error("a score out of range left the scale")
	}

	// At the default threshold, over the device's own voice and in a quiet room.
	playing := thresholdFor(StopSlot, nil, config.DefaultStopThreshold, true)
	quiet := thresholdFor(StopSlot, nil, config.DefaultStopThreshold, false)
	for _, c := range []struct {
		score, cutoff float64
		want          bool
	}{{0.91, playing, true}, {0.89, playing, false}, {0.98, quiet, true}, {0.96, quiet, false}} {
		if got := stopScale(c.score) >= c.cutoff; got != c.want {
			t.Errorf("a score of %v against %v: heard = %v, want %v", c.score, c.cutoff, got, c.want)
		}
	}
}

// Only the daemon's own stop word moves, and only where the other words are on the approximate front end:
// a wake word's sensitivity, and a board already on the exact one, keep meaning what they did.
func TestOnlyTheBuiltInStopWordIsRescaled(t *testing.T) {
	stop, err := stopModelIn(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other := stop
	other.ID, other.BuiltInStop = "other", false
	for _, c := range []struct {
		name          string
		m             wake.Model
		board         bool
		exact, scaled bool
	}{
		{"stop", stop, false, true, true},
		{"stop on an exact board", stop, true, true, false},
		{"another word", other, false, false, false},
		{"another word on an exact board", other, true, true, false},
	} {
		if got := exactFor(c.m, c.board); got != c.exact {
			t.Errorf("%s: exact = %v, want %v", c.name, got, c.exact)
		}
		b := newMicroBackend(c.board)
		if err := b.load(c.m); err != nil {
			t.Fatal(err)
		}
		if b.scaled[c.m.ID] != c.scaled {
			t.Errorf("%s: scaled = %v, want %v", c.name, b.scaled[c.m.ID], c.scaled)
		}
		b.unload(c.m.ID)
		if b.scaled[c.m.ID] {
			t.Errorf("%s: still scaled once unloaded", c.name)
		}
	}

	was := stopExact
	defer func() { stopExact = was }()
	stopExact = false
	if exactFor(stop, false) || onStopScale(stop, false) {
		t.Error("asked for the approximate front end, the stop word stayed on the exact one")
	}
}
