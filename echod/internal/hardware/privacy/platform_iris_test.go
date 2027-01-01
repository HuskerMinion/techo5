//go:build dot && iris

package privacy

import "testing"

// The mute is the daemon's own here: the one saved is in force before capture opens (Seed), and it is saved as
// it is, not as an outside mute that the device only reports (mute.save).
func TestIrisMuteIsBroughtBack(t *testing.T) {
	t.Cleanup(func() { softwareCut.Store(false) })
	m := Mute(irisMute{})
	for _, muted := range []bool{true, false} {
		Seed(muted)
		if got, err := m.Get(); err != nil || got != muted || SoftwareCut() != muted {
			t.Errorf("seeded %v: reads %v, cuts %v, %v", muted, got, SoftwareCut(), err)
		}
	}
	if _, outside := m.(interface{ Persisted() bool }); outside {
		t.Error("the mute is taken for an outside one")
	}
}
