//go:build linux && dot

package btaudio

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
)

func volumeFakes(t *testing.T, level int) (set chan int) {
	t.Helper()
	was, wasSet := stepNow, setStep
	t.Cleanup(func() { stepNow, setStep = was, wasSet; stepAtPress.Store(-1) })
	set = make(chan int, 4)
	stepNow = func() int { return level }
	setStep = func(s int) { set <- s }
	return set
}

func settled(set chan int) (int, bool) {
	select {
	case s := <-set:
		return s, true
	case <-time.After(100 * time.Millisecond):
		return 0, false
	}
}

// A pairing hold of volume up, which ramps the volume as it goes, leaves it where the press found it.
func TestThePairingHoldPutsTheVolumeBack(t *testing.T) {
	set := volumeFakes(t, 12)
	noteVolume(buttons.Edge{Name: buttons.VolumeDown, Down: true})
	noteVolume(buttons.Edge{Name: buttons.VolumeUp, Down: false})
	noteVolume(buttons.Edge{Name: buttons.VolumeUp, Down: true})
	stepNow = func() int { return 30 } // the hold ramped it to the top
	restoreVolume()
	if s, ok := settled(set); !ok || s != 12 {
		t.Errorf("volume put back to %d (%v), want 12", s, ok)
	}
	restoreVolume() // once per press
	if s, ok := settled(set); ok {
		t.Errorf("put back twice: %d", s)
	}
}

// The restore only undoes the climb: a level that is lower now (turned down meanwhile) is left, and a
// press that has ended has nothing to put back.
func TestTheRestoreNeverRaisesTheVolume(t *testing.T) {
	set := volumeFakes(t, 12)
	noteVolume(buttons.Edge{Name: buttons.VolumeUp, Down: true})
	stepNow = func() int { return 5 }
	restoreVolume()
	if s, ok := settled(set); ok {
		t.Errorf("raised the volume to %d", s)
	}

	noteVolume(buttons.Edge{Name: buttons.VolumeUp, Down: true})
	noteVolume(buttons.Edge{Name: buttons.VolumeUp, Down: false})
	stepNow = func() int { return 30 }
	restoreVolume()
	if s, ok := settled(set); ok {
		t.Errorf("restored %d after the key was let go", s)
	}
}
