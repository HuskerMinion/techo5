package detect

import (
	"testing"
	"time"
)

// A "stop" said into a loud ring can score well under NearMiss (#852: a Dot 3 at ring volume 12 logged
// nothing for about fifteen of them). Over the ring's own floor it now opens the hush, so the next try
// is said into a gap.
func TestAFaintStopOverARingHushesIt(t *testing.T) {
	k := newDeck()
	k.ringing = true
	k.playing = false

	k.d.faint(StopSlot, 0.34)

	if k.hushes != 1 {
		t.Fatalf("a faint stop over a ring should hush it once, got %d", k.hushes)
	}
	if len(k.ducked) != 0 {
		t.Errorf("a faint stop ducked the music: %v", k.ducked)
	}
}

// Under the ring's floor, with nothing ringing, or on a wake word, a faint miss does nothing.
func TestAFaintMissElseDoesNothing(t *testing.T) {
	for _, c := range []struct {
		why     string
		slot    int
		peak    float64
		ringing bool
	}{
		{"under the ring's floor", StopSlot, ringStopFloor - 0.01, true},
		{"nothing ringing", StopSlot, 0.45, false},
		{"a wake word", 0, 0.45, true},
	} {
		k := newDeck()
		k.ringing = c.ringing
		k.d.faint(c.slot, c.peak)
		if k.hushes != 0 || len(k.ducked) != 0 {
			t.Errorf("%s: hushes %d, ducked %v, want nothing", c.why, k.hushes, k.ducked)
		}
	}
}

// Faint misses share the hush's floor on how often with the near misses: a noisy room still keeps at
// most a third of the ring quiet.
func TestFaintMissesShareTheHushesFloor(t *testing.T) {
	k := newDeck()
	k.ringing = true

	k.d.faint(StopSlot, 0.40)
	k.tick(time.Second)
	k.d.heard(StopSlot, 0.55)
	k.d.faint(StopSlot, 0.40)
	if k.hushes != 1 {
		t.Fatalf("three tries inside ringHushQuiet hushed %d times, want 1", k.hushes)
	}
	k.tick(ringHushQuiet)
	k.d.faint(StopSlot, 0.40)
	if k.hushes != 2 {
		t.Fatalf("a try after ringHushQuiet hushed %d times in all, want 2", k.hushes)
	}
}

// The engine passes a near miss under NearMiss that its floor let through to OnFaintMiss, and not to
// OnNearMiss; one over NearMiss goes only to OnNearMiss.
func TestTheEnginePassesFaintMissesOn(t *testing.T) {
	e, told := stopRig(t, &floorRig{cutoff: 0.60, playing: true})
	faint := make(chan float64, 4)
	e.OnFaintMiss = func(slot int, peak float64) {
		if slot == StopSlot {
			faint <- peak
		}
	}

	tryAt(e, StopSlot, 0.47, time.Now())
	select {
	case p := <-faint:
		if p != 0.47 {
			t.Errorf("faint miss peak %v, want 0.47", p)
		}
	case <-time.After(time.Second):
		t.Fatal("a stop at 0.47 over its 0.45 floor was not passed to OnFaintMiss")
	}
	noneTold(t, told, "a peak under NearMiss")

	tryAt(e, StopSlot, 0.55, time.Now().Add(5*time.Second))
	select {
	case <-told:
	case <-time.After(time.Second):
		t.Fatal("a stop at 0.55 was not passed to OnNearMiss")
	}
	select {
	case p := <-faint:
		t.Errorf("a near miss over NearMiss went to OnFaintMiss too (%v)", p)
	case <-time.After(50 * time.Millisecond):
	}
}
