package detect

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
)

// Both ways a start goes, by what the engine's start reads after the saved mute is put back: no change of
// mute tells of either (techo5-dot#182).
func TestTheLevelHoldFollowsAStart(t *testing.T) {
	e := New(2, nil)
	d := &Detect{engine: e, busy: newWakeBusy(led.NewDriver(nil).Busy(), func(int) bool { return true })}
	m := mic.Get()
	m.ReleaseLevel(-time.Second) // whatever a test before this one left
	if m.LevelHeld() {
		t.Fatal("held before the start")
	}

	// Live: nothing is held, however often the words load.
	d.quietFor(false)
	d.quietFor(false)
	if m.LevelHeld() {
		t.Fatal("a start with live microphones holds the level")
	}

	// Muted: held until somebody unmutes, so the unmute itself is covered from its first moment.
	d.quietFor(true)
	d.quietFor(true)
	if !m.LevelHeld() {
		t.Fatal("a start that comes back muted does not hold the level")
	}
	began := time.Now()
	d.quietFor(false)
	if !m.LevelHeld() {
		t.Fatal("not held for the settle after the unmute")
	}
	for limit := unmuteSettle() + time.Second; m.LevelHeld(); time.Sleep(20 * time.Millisecond) {
		if time.Since(began) > limit {
			t.Fatalf("still held %v after the unmute", time.Since(began))
		}
		d.quietFor(false) // a load during the settle moves nothing
	}
}
