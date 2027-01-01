//go:build dot && lidar

package privacy

import "testing"

// The Echo Plus 2nd gen has no gpio-privacy driver: its mute is the latch read from gpio-keys, with the
// software mute beside it. Software has no line that sets the latch, so Home Assistant's mute is the
// software one, and what it turned on it can turn off.
func TestTheEchoPlus2UsesTheMainlineLatch(t *testing.T) {
	if present(gpioDir) {
		t.Skip("this machine has a gpio-privacy driver")
	}
	if !useMainlineLatch() {
		t.Error("the Echo Plus 2nd gen's mute is not the mainline latch")
	}
	m, err := platformMute()
	if err != nil {
		t.Fatal(err)
	}
	l, ok := m.(mainlineLatch)
	if !ok {
		t.Fatalf("mute backend %T", m)
	}
	if can, err := l.SetLatch(); can || err != nil {
		t.Errorf("SetLatch = %v, %v; want false, nil: there is no line to set it by", can, err)
	}
}

func TestHomeAssistantUndoesItsOwnMuteOnTheEchoPlus2(t *testing.T) {
	oldRead, oldCut, oldOpen := donutLatch, softwareCut.Load(), donutOpen.Load()
	latched := false
	donutLatch = func() (bool, error) { return latched, nil }
	t.Cleanup(func() { donutLatch = oldRead; softwareCut.Store(oldCut); donutOpen.Store(oldOpen) })
	softwareCut.Store(false)

	m := mainlineLatch{}
	if err := m.Set(true); err != nil {
		t.Fatal(err)
	}
	if on, err := m.Get(); !on || err != nil || !SoftwareCut() {
		t.Errorf("muted: %v, %v, capture silenced %v", on, err, SoftwareCut())
	}
	if err := m.Set(false); err != nil {
		t.Fatal(err)
	}
	if on, err := m.Get(); on || err != nil || SoftwareCut() {
		t.Errorf("unmuted: %v, %v, capture silenced %v", on, err, SoftwareCut())
	}

	// The button's latch is the button's: software can't let the microphones back.
	latched = true
	if err := m.Set(false); err == nil {
		t.Error("software lifted the button's latch")
	}
	if on, _ := m.Get(); !on {
		t.Error("the latch is on and the mute reads off")
	}
}
