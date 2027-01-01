//go:build !dot && !spot && !panel

package buttons

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Lenovo Smart Display 7's volume buttons, like the Smart Clock's (sparrow.go), are not an input
// device's: mtk-pmic-keys (event0) declares KEY_VOLUMEDOWN and KEY_POWER but, with the keys routed to
// GPIO, never reports a press (confirmed on a unit 2026-12-24: event0 stayed silent through a button
// held down). Lenovo's kernel leaves the keypad driver off, as on the clock, so the keys are polled
// from the pins instead. It is the same SoC, and the volume keys are on the clock's pins:
//
//   - Vol- is the PMIC's key on gpio 576 (mtk-pmic-gpiobase, gpiochip576 is present), 1 while down.
//
//   - Vol+ is a keypad column, pin 42 of the pinctrl table (layout.SparrowPinLevels), low while down.
//
//   - The microphone switch is pin 105 (layout.IvyMicPin; the clock's is 23): high with the microphones
//     on, low with them muted (privacy reads it). Each move is reported as a tap of the mute button.
//
// mtk-pmic-keys stays in the ignore list (notButtons): reading its evdev would only block on keys it
// never sends.
const (
	ivyVolUpPin    = 42 // keypad column, low while Vol+ is held
	ivyVolDownGPIO = "576"
	ivyGPIOExport  = "/sys/class/gpio/export"
	ivyPoll        = 40 * time.Millisecond
)

// Where the pins are read. Tests stand in for both.
var (
	ivyVolDownVal = "/sys/class/gpio/gpio576/value"
	ivyPins       = layout.SparrowPinLevels
)

func init() {
	if layout.Ivy() {
		// The codes table (codes_cronos.go) still names the keys, which is what Has answers from; no
		// input device here reports them, so they are read by polling the pins.
		boardPoll = pollIvy
	}
}

// ivyVolDownDown reads the PMIC key's GPIO: true while Vol- is held.
func ivyVolDownDown() (bool, error) {
	b, err := os.ReadFile(ivyVolDownVal)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(b)) == "1", nil
}

// pollIvy reads the display's volume keys and microphone switch from their pins until ctx ends, as
// pollSparrow does for the clock.
func pollIvy(ctx context.Context, c *Controller) error {
	if _, err := os.Stat(ivyVolDownVal); err != nil {
		_ = os.WriteFile(ivyGPIOExport, []byte(ivyVolDownGPIO), 0o200)
	}
	read := func() (up, down, mic bool, err error) {
		lv, err := ivyPins(ivyVolUpPin, layout.IvyMicPin)
		if err != nil {
			return false, false, false, err
		}
		down, err = ivyVolDownDown()
		if err != nil {
			return false, false, false, fmt.Errorf("vol-: %w", err)
		}
		return !lv[ivyVolUpPin], down, lv[layout.IvyMicPin], nil
	}
	up, down, mic, err := read()
	if err != nil {
		return fmt.Errorf("buttons: ivy: %w", err)
	}
	slog.Info("ivy buttons polled", "vol_up_down", up, "vol_down_down", down, "mic_on", mic)

	var upHeld, downHeld *held
	defer func() {
		if upHeld != nil {
			c.abandon(VolumeUp, upHeld)
		}
		if downHeld != nil {
			c.abandon(VolumeDown, downHeld)
		}
	}()
	// A key already down at start is left until it comes up: its press was before this reader.
	wasUp, wasDown, wasMic := up, down, mic
	t := time.NewTicker(ivyPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		up, down, mic, err := read()
		if err != nil {
			return fmt.Errorf("buttons: ivy: %w", err)
		}
		switch {
		case up && !wasUp:
			upHeld = c.pressed(VolumeUp)
		case !up && wasUp && upHeld != nil:
			c.released(VolumeUp, upHeld)
			upHeld = nil
		}
		switch {
		case down && !wasDown:
			downHeld = c.pressed(VolumeDown)
		case !down && wasDown && downHeld != nil:
			c.released(VolumeDown, downHeld)
			downHeld = nil
		}
		if mic != wasMic {
			slog.Info("microphone switch moved", "on", mic)
			c.emit(Mute, Tap)
		}
		wasUp, wasDown, wasMic = up, down, mic
	}
}
