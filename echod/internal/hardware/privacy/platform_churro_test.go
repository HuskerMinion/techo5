//go:build dot && cannoli && churro

package privacy

import "testing"

// The Echo Pop has no gpio-privacy driver: its mute is the CPLD latch read from gpio-keys, with the
// software mute on top.
func TestThePopUsesTheMainlineLatch(t *testing.T) {
	if present(gpioDir) {
		t.Skip("this machine has a gpio-privacy driver")
	}
	if !useMainlineLatch() {
		t.Error("the Echo Pop's mute is not the mainline latch")
	}
	m, err := platformMute()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.(mainlineLatch); !ok {
		t.Errorf("mute backend %T", m)
	}
}
