package ring

import (
	"testing"
	"time"
)

// cuts counts the chimes a hush cut, for the test, and puts the real cut back after.
func cuts(t *testing.T) *int {
	t.Helper()
	n := new(int)
	was := cutChime
	cutChime = func() { *n++ }
	t.Cleanup(func() { cutChime = was })
	return n
}

// A hush cuts the round playing, so the gap opens at once (#852); one that only pushes a running hush
// out cuts nothing more, and a hush with nothing ringing cuts nothing.
func TestAHushCutsTheChimePlaying(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	at(t, &now)
	n := cuts(t)

	Hush()
	if *n != 0 {
		t.Fatalf("a hush with nothing ringing cut %d chimes", *n)
	}

	done := Sounding()
	defer done()
	Hush()
	if *n != 1 {
		t.Fatalf("a hush over a ring cut %d chimes, want 1", *n)
	}
	now = now.Add(HushFor / 2)
	Hush()
	if *n != 1 {
		t.Errorf("pushing a running hush out cut again (%d)", *n)
	}
	now = now.Add(HushFor)
	Hush()
	if *n != 2 {
		t.Errorf("a new hush after the last one ended cut %d chimes in all, want 2", *n)
	}
}

// Hold holds the chime back as a hush does but never cuts the round playing: an alarm's words start
// right after its first chime, which has to be heard (the release review of #852).
func TestAHoldLetsTheChimePlayingFinish(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	at(t, &now)
	n := cuts(t)

	done := Sounding()
	defer done()
	Hold()
	if *n != 0 {
		t.Fatalf("a hold cut %d chimes, want 0", *n)
	}
	if !Hushed() {
		t.Fatal("a hold should hold the chime back")
	}
	now = now.Add(HushFor / 2)
	Hush()
	if *n != 1 {
		t.Errorf("a stop near miss during a hold cut %d chimes, want 1: the first chime may still be playing", *n)
	}
	Hush()
	if *n != 1 {
		t.Errorf("a second near miss in the same hush cut again (%d)", *n)
	}
}
