//go:build !dot && !spot && !panel

package privacy

import (
	"errors"
	"fmt"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
)

// The Lenovo ThinkSmart View cuts its microphones with a slide switch on top of the device. Software
// cannot move it; gpio-keys reports where it is as SW_MICROPHONE_INSERT (4), 1 while the microphones
// are connected and 0 while they are cut (1 on a unit that was hearing the room, 2026-11-19).
const swMicrophoneInsert = 0x04

type thinkSmartMute struct{}

// thinkSmartKeys is gpio-keys, kept open: the switch is read every frame the screen draws, and
// opening the node each time took 12 ms of each on a Smart Display 8 (input.Held).
var thinkSmartKeys = input.Hold("gpio-keys")

func (thinkSmartMute) Get() (bool, error) {
	connected, err := thinkSmartKeys.Switch(swMicrophoneInsert)
	if err != nil {
		return false, fmt.Errorf("privacy: %w", err)
	}
	return !connected, nil
}

func (thinkSmartMute) HardwareActs(bool) bool { return true }

func (thinkSmartMute) Lag() time.Duration { return 0 }

func (m thinkSmartMute) Set(muted bool) error {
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
	return errors.New("privacy: the microphones are muted with the switch on the device")
}

func (m thinkSmartMute) Toggle() (bool, error) {
	is, err := m.Get()
	if err != nil {
		return false, err
	}
	return !is, m.Set(!is)
}

func init() {
	if layout.ThinkSmartKernel() {
		boardMute = thinkSmartMute{}
	}
}
