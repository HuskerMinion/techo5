//go:build !dot && !spot && !panel

package privacy

import (
	"errors"
	"fmt"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Lenovo Smart Display 7 mutes its microphones with a slide switch, as the Smart Clock does
// (sparrow.go), and software cannot move it. layout.IvyMicPin reads where it is: high with the
// microphones on, low with them muted. buttons reports each move as a tap of the mute button.
type ivyMute struct{}

// ivyPins reads the pin table; tests stand in for it.
var ivyPins = layout.SparrowPinLevels

func (ivyMute) Get() (bool, error) {
	lv, err := ivyPins(layout.IvyMicPin)
	if err != nil {
		return false, fmt.Errorf("privacy: %w", err)
	}
	return !lv[layout.IvyMicPin], nil
}

func (ivyMute) HardwareActs(bool) bool { return true }

func (ivyMute) Lag() time.Duration { return 0 }

func (m ivyMute) Set(muted bool) error {
	is, err := m.Get()
	if err != nil {
		return err
	}
	if is == muted {
		return nil
	}
	if !muted {
		return ErrButtonOnly
	}
	return errors.New("privacy: the microphones are muted with the switch on the display")
}

func (m ivyMute) Toggle() (bool, error) {
	is, err := m.Get()
	if err != nil {
		return false, err
	}
	return !is, m.Set(!is)
}

func init() {
	if layout.Ivy() {
		boardMute = ivyMute{}
	}
}
