package addonhost

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// deviceIdle stands in for a device with nothing waiting for a press and Home Assistant connected, and
// puts the real lookups back afterwards.
func deviceIdle(t *testing.T) {
	t.Helper()
	saved := []func() bool{callUp, ringSounding, turnRunning, micInUse, pressOwned, soundPlaying, videoPlaying, haConnected}
	no := func() bool { return false }
	callUp, ringSounding, turnRunning, micInUse, pressOwned, soundPlaying, videoPlaying = no, no, no, no, no, no, no
	haConnected = func() bool { return true }
	t.Cleanup(func() {
		callUp, ringSounding, turnRunning, micInUse, pressOwned, soundPlaying, videoPlaying, haConnected =
			saved[0], saved[1], saved[2], saved[3], saved[4], saved[5], saved[6], saved[7]
	})
}

// An add-on has the press only while nothing on the device is waiting for it, and a hold only while
// Home Assistant is connected.
func TestBusyFor(t *testing.T) {
	deviceIdle(t)
	if why := busyFor(addonapi.PressPress); why != "" {
		t.Fatalf("idle device keeps the press for %q", why)
	}
	yes := func() bool { return true }
	for name, set := range map[string]*func() bool{
		"call": &callUp, "ring": &ringSounding, "turn": &turnRunning, "microphones": &micInUse,
		"setup page": &pressOwned, "announcement": &soundPlaying, "video": &videoPlaying,
	} {
		was := *set
		*set = yes
		if busyFor(addonapi.PressPress) == "" || busyFor(addonapi.PressDouble) == "" {
			t.Errorf("%s: the add-on had the press", name)
		}
		*set = was
	}
	haConnected = func() bool { return false }
	if busyFor(addonapi.PressHold) == "" || busyFor(addonapi.PressLong) == "" {
		t.Error("without Home Assistant an add-on had the hold, the only way left to the setup page")
	}
	if why := busyFor(addonapi.PressPress); why != "" {
		t.Errorf("without Home Assistant the tap is kept for %q", why)
	}
}
