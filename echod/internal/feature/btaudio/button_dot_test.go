//go:build linux && dot

package btaudio

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
)

// A pairing hold of volume up, which ramps the volume as it goes, leaves it where the press found it.
func TestThePairingHoldPutsTheVolumeBack(t *testing.T) {
	was, wasSet := stepNow, setStep
	t.Cleanup(func() { stepNow, setStep = was, wasSet })
	level, set := 12, -1
	stepNow = func() int { return level }
	setStep = func(s int) { set = s }

	noteVolume(buttons.Edge{Name: buttons.VolumeDown, Down: true})
	noteVolume(buttons.Edge{Name: buttons.VolumeUp, Down: false})
	noteVolume(buttons.Edge{Name: buttons.VolumeUp, Down: true})
	level = 30 // the hold ramped it to the top
	restoreVolume()
	if set != 12 {
		t.Errorf("volume put back to %d, want 12", set)
	}
	set = -1
	restoreVolume() // once per press
	if set != -1 {
		t.Errorf("put back twice: %d", set)
	}
}
