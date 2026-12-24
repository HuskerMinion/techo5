//go:build !dot && !spot && !panel

package privacy

import (
	"errors"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The display's switch reads high with the microphones on and low with them muted, from pin 105 and no
// other, and software can neither mute nor unmute past it.
func TestTheSmartDisplaySwitchIsTheMute(t *testing.T) {
	defer func(f func(...int) (map[int]bool, error)) { ivyPins = f }(ivyPins)
	var level bool
	var fail error
	ivyPins = func(pins ...int) (map[int]bool, error) {
		if len(pins) != 1 || pins[0] != 105 {
			t.Errorf("read pins %v, want 105 alone", pins)
		}
		return map[int]bool{layout.IvyMicPin: level}, fail
	}
	m := ivyMute{}

	level = true
	if muted, err := m.Get(); err != nil || muted {
		t.Errorf("high read muted=%v err=%v, want live", muted, err)
	}
	if err := m.Set(false); err != nil {
		t.Errorf("unmuting a live switch: %v", err)
	}
	if err := m.Set(true); err == nil {
		t.Error("software muted past the switch")
	}

	level = false
	if muted, err := m.Get(); err != nil || !muted {
		t.Errorf("low read muted=%v err=%v, want muted", muted, err)
	}
	if err := m.Set(true); err != nil {
		t.Errorf("muting a muted switch: %v", err)
	}
	if err := m.Set(false); !errors.Is(err, ErrButtonOnly) {
		t.Errorf("unmuting gave %v, want ErrButtonOnly", err)
	}
	if !m.HardwareActs(true) || !m.HardwareActs(false) {
		t.Error("a move of the switch would be acted on a second time")
	}

	fail = errors.New("no table")
	if _, err := m.Get(); !errors.Is(err, fail) {
		t.Errorf("an unreadable table gave %v", err)
	}
}
