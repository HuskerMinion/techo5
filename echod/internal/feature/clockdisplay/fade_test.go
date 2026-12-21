package clockdisplay

import (
	"math"
	"testing"
	"time"
)

// The first level and a jump are shown at once; a change fades over fadeTime, evenly in how bright the
// readout looks; a change partway through fades on from where the readout is.
func TestFade(t *testing.T) {
	var f fade
	now := at(20, 0, 0)
	if v, fading := f.level(160, now, false); v != 160 || fading {
		t.Fatalf("the first level: %d, fading %v; want 160 at once", v, fading)
	}
	if v, fading := f.level(160, now.Add(time.Second), false); v != 160 || fading {
		t.Fatalf("the same level: %d, fading %v; want 160, not fading", v, fading)
	}

	now = now.Add(time.Minute)
	if v, fading := f.level(20, now, false); v != 160 || !fading {
		t.Fatalf("as a fade to 20 starts: %d, fading %v; want 160, fading", v, fading)
	}
	half := (looks(160) + looks(20)) / 2
	want := byte(math.Round(255 * math.Pow(half, adaptiveGamma)))
	if v, _ := f.level(20, now.Add(fadeTime/2), false); v != want {
		t.Errorf("halfway: %d, want %d, half as bright to the eye", v, want)
	}
	if want <= (160+20)/2-30 || want >= (160+20)/2 {
		t.Errorf("halfway is %d: want it under the plain middle, %d, as it looks", want, (160+20)/2)
	}
	if v, fading := f.level(20, now.Add(fadeTime), false); v != 20 || fading {
		t.Errorf("at the end: %d, fading %v; want 20, done", v, fading)
	}

	// Turned back up partway down, it goes up from where it is rather than starting from 20.
	now = now.Add(time.Minute)
	f.level(160, now, false)
	mid, _ := f.level(160, now.Add(fadeTime/2), false)
	if v, _ := f.level(20, now.Add(fadeTime/2), false); v != mid {
		t.Errorf("turned back partway: %d, want it to start from %d", v, mid)
	}

	// Something ringing jumps to its level; so does a clock stepped back.
	if v, fading := f.level(255, now.Add(time.Minute), true); v != 255 || fading {
		t.Errorf("a jump: %d, fading %v; want 255 at once", v, fading)
	}
	if v, fading := f.level(40, now, false); v != 40 || fading {
		t.Errorf("the clock stepped back: %d, fading %v; want 40 at once", v, fading)
	}
}
