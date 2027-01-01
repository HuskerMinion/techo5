//go:build !dot && !spot && !panel

package privacy

import (
	"errors"
	"fmt"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Lenovo Smart Clock cuts its microphones with a slide switch on the back, which software cannot
// move. Pin 23 reads where it is: high with the microphones on, low with them cut (measured on a unit
// 2026-12-12). buttons reports each move as a tap of the mute button.
const sparrowMicPin = 23

type sparrowMute struct{}

func (sparrowMute) Get() (bool, error) {
	lv, err := layout.SparrowPinLevels(sparrowMicPin)
	if err != nil {
		return false, fmt.Errorf("privacy: %w", err)
	}
	return !lv[sparrowMicPin], nil
}

func (sparrowMute) HardwareActs(bool) bool { return true }

func (sparrowMute) Lag() time.Duration { return 0 }

func (m sparrowMute) Set(muted bool) error {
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
	return errors.New("privacy: the microphones are muted with the switch on the back of the clock")
}

func (m sparrowMute) Toggle() (bool, error) {
	is, err := m.Get()
	if err != nil {
		return false, err
	}
	return !is, m.Set(!is)
}

func init() {
	if layout.Sparrow() {
		boardMute = sparrowMute{}
	}
}
