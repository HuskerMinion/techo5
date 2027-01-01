//go:build dot && iris

package privacy

import (
	"log/slog"
	"os"
	"strings"
	"time"
)

const irisMuteLEDGPIO = "500"

// The Iris has a hardware mute switch on the back that cuts the microphones and lights
// the mute display icon independently of software. Toggle is a no-op so the front
// "mute" button (GPIO 411) only serves as alarm dismiss/snooze (handled in mute.pressed
// before Toggle is reached). Set still drives the LED for explicit mute from HA.
//
// GPIO 500 (MIC_MUTE_gpio, aobus) drives the mute indicator LED on the front panel.
// HIGH = LED on (muted), LOW = LED off (unmuted).
type irisMute struct{}

func (irisMute) Get() (bool, error)      { return softwareCut.Load(), nil }
func (irisMute) Set(muted bool) error    { softwareCut.Store(muted); irisMuteLEDSet(muted); return nil }
func (m irisMute) Toggle() (bool, error) { was, _ := m.Get(); return was, nil }
func (irisMute) HardwareActs(bool) bool  { return true }
func (irisMute) OnMove(func()) bool      { return true }
func (irisMute) heldByTheDaemon()        {}
func (irisMute) Lag() time.Duration      { return 0 }

func platformMute() (Mute, error) {
	initIrisMuteLED()
	return irisMute{}, nil
}

func initIrisMuteLED() {
	base := "/sys/class/gpio/gpio" + irisMuteLEDGPIO
	if _, err := os.Stat(base); err != nil {
		os.WriteFile("/sys/class/gpio/export", []byte(irisMuteLEDGPIO), 0o644)
	}
	os.WriteFile(base+"/direction", []byte("out"), 0o644)
	os.WriteFile(base+"/value", []byte("0"), 0o644) // boot unmuted = LED off
}

func irisMuteLEDSet(on bool) {
	v := "0"
	if on {
		v = "1"
	}
	if err := os.WriteFile("/sys/class/gpio/gpio"+irisMuteLEDGPIO+"/value", []byte(v), 0o644); err != nil {
		slog.Error("mute LED write failed", "err", err)
	}
}

type irisLED struct{}

func (irisLED) SetBright(bool) error { return nil }
func (irisLED) Bright() (bool, error) {
	b, err := os.ReadFile("/sys/class/gpio/gpio" + irisMuteLEDGPIO + "/value")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(b)) == "1", nil
}

func platformLight() (LED, error) { return irisLED{}, nil }

// The light is a GPIO: on or off, with no level to choose.
func platformLightHasLevels() bool { return false }

// seedSoftwareCut puts the saved mute in force before capture opens. See privacy.Seed.
func seedSoftwareCut(muted bool) { softwareCut.Store(muted) }
