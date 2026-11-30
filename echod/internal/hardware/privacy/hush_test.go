package privacy

import "testing"

// A hush cuts the microphones until it is let go of, two at once until both are, and never moves the
// mute itself.
func TestHush(t *testing.T) {
	saved := softwareCut.Load()
	softwareCut.Store(false)
	t.Cleanup(func() { softwareCut.Store(saved) })
	if SoftwareCut() {
		t.Fatal("cut before any hush")
	}
	a := Hush()
	b := Hush()
	if !SoftwareCut() {
		t.Fatal("not cut while hushed")
	}
	a()
	a() // a second release of the same hush counts for nothing
	if !SoftwareCut() {
		t.Fatal("one release ended both hushes")
	}
	b()
	if SoftwareCut() {
		t.Error("still cut once every hush is let go of")
	}
	if softwareCut.Load() {
		t.Error("a hush moved the software mute")
	}
}
