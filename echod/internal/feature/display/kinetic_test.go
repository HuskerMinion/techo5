//go:build !dot && !spot

package display

import (
	"math"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

func touchNotch() int { return touch.Notch() }

func scrollAt(finger, travel int) touch.Scroll { return touch.Scroll{Finger: finger, Travel: travel} }

// A thrown list slows to a stop about its speed times flingTau further on, and stops at its ends.
func TestFlingStep(t *testing.T) {
	pos, v, done := 100.0, 2000.0, false
	steps := 0
	for !done && steps < 1000 {
		pos, v, done = flingStep(pos, v, 0.016, 10000)
		steps++
	}
	if want := 100 + 2000*flingTau; math.Abs(pos-want) > 20 {
		t.Errorf("stopped at %.0f, want about %.0f", pos, want)
	}
	if steps*16 > 2500 {
		t.Errorf("took %d ms to stop", steps*16)
	}
	if p, v, done := flingStep(10, -3000, 0.016, 500); p != 0 || v != 0 || !done {
		t.Errorf("past the top: %v %v %v", p, v, done)
	}
	if p, _, done := flingStep(490, 3000, 0.016, 500); p != 500 || !done {
		t.Errorf("past the end: %v %v", p, done)
	}
}

// A list follows the finger that took it by its first notch, carries on after a quick lift, and steps
// by notches as before when nothing reports the finger's travel.
func TestKineticFollow(t *testing.T) {
	d := &Display{poke: make(chan struct{}, 1)}
	field := 0
	most := func() int { return 1000 }
	if d.kinFollow(&field, most, 56) {
		t.Fatal("took a notch with no finger reported")
	}
	scale := 56.0 / float64(touchNotch())
	d.kinScroll(scrollAt(1, touchNotch()))
	if !d.kinFollow(&field, most, 56) || field != 56 {
		t.Fatalf("first notch: took it %v, list at %d", true, field)
	}
	d.kinScroll(scrollAt(1, touchNotch()+30))
	if want := 56 + int(math.Round(30*scale)); field != want {
		t.Errorf("following: list at %d, want %d", field, want)
	}
	if !d.kinFollow(&field, most, 56) {
		t.Error("a later notch of the same finger was not taken")
	}
	d.kinScroll(scrollAt(1, touchNotch()+30))
	if want := 56 + int(math.Round(30*scale)); field != want {
		t.Errorf("a later notch moved the list: %d, want %d", field, want)
	}
	d.kinHalt()
}
