package addonhost

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// deviceIdle stands in for a device with nothing waiting for a press and Home Assistant connected, and
// puts the real lookups back afterwards.
func deviceIdle(t *testing.T) {
	t.Helper()
	saved := []func() bool{callUp, ringSounding, turnRunning, micInUse, pressOwned, soundPlaying, videoPlaying, haConnected, musicPlaying, lightHeld}
	wasWaiting := wifiWaiting
	no := func() bool { return false }
	callUp, ringSounding, turnRunning, micInUse, pressOwned, soundPlaying, videoPlaying = no, no, no, no, no, no, no
	musicPlaying, lightHeld = no, no
	wifiWaiting = func(buttons.Event) bool { return false }
	haConnected = func() bool { return true }
	t.Cleanup(func() {
		callUp, ringSounding, turnRunning, micInUse, pressOwned, soundPlaying, videoPlaying, haConnected =
			saved[0], saved[1], saved[2], saved[3], saved[4], saved[5], saved[6], saved[7]
		musicPlaying, lightHeld, wifiWaiting = saved[8], saved[9], wasWaiting
	})
}

// action stands for the event of a press; what a press is for goes by its name but for Await.
var action = buttons.Event{Name: buttons.Action}

// An add-on has the press only while nothing on the device is waiting for it, and a hold only while
// Home Assistant is connected.
func TestBusyFor(t *testing.T) {
	deviceIdle(t)
	if why := busyFor(action, addonapi.PressPress); why != "" {
		t.Fatalf("idle device keeps the press for %q", why)
	}
	yes := func() bool { return true }
	for name, set := range map[string]*func() bool{
		"call": &callUp, "ring": &ringSounding, "turn": &turnRunning, "microphones": &micInUse,
		"setup page": &pressOwned, "announcement": &soundPlaying, "video": &videoPlaying,
	} {
		was := *set
		*set = yes
		if busyFor(action, addonapi.PressPress) == "" || busyFor(action, addonapi.PressDouble) == "" {
			t.Errorf("%s: the add-on had the press", name)
		}
		*set = was
	}
	haConnected = func() bool { return false }
	if busyFor(action, addonapi.PressHold) == "" || busyFor(action, addonapi.PressLong) == "" {
		t.Error("without Home Assistant an add-on had the hold, the only way left to the setup page")
	}
	if why := busyFor(action, addonapi.PressPress); why != "" {
		t.Errorf("without Home Assistant the tap is kept for %q", why)
	}
}

// The press that turns off the wake light an alarm left on is the device's; with music playing it would
// pause that instead, so it is the add-on's, and so is every other press.
func TestTheWakeLightKeepsThePress(t *testing.T) {
	deviceIdle(t)
	yes := func() bool { return true }
	lightHeld = yes
	if busyFor(action, addonapi.PressPress) == "" {
		t.Error("the add-on had the press that turns the light off")
	}
	for _, p := range []string{addonapi.PressDouble, addonapi.PressTriple, addonapi.PressHold, addonapi.PressLong} {
		if why := busyFor(action, p); why != "" {
			t.Errorf("%s kept for %q", p, why)
		}
	}
	musicPlaying = yes
	if why := busyFor(action, addonapi.PressPress); why != "" {
		t.Errorf("with music playing the press is kept for %q", why)
	}
}

// A press Wi-Fi setup over Bluetooth waits for is the device's.
func TestWifiSetupKeepsThePress(t *testing.T) {
	deviceIdle(t)
	wifiWaiting = buttons.Awaited
	cancel := buttons.Await(func(e buttons.Event) bool { return e.Name == buttons.Action })
	if busyFor(action, addonapi.PressPress) == "" || busyFor(action, addonapi.PressHold) == "" {
		t.Error("the add-on had the press that lets the phone in")
	}
	cancel()
	if why := busyFor(action, addonapi.PressPress); why != "" {
		t.Errorf("kept for %q once the setup is over", why)
	}
}
