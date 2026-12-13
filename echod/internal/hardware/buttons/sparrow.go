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

// The Lenovo Smart Clock's controls, as its kernel leaves them (measured on a unit 2026-12-12, a
// finger on each while the pins were sampled):
//
//   - Vol+ is a keypad key, row 0 / column 0. Lenovo's device tree leaves the keypad driver disabled,
//     so no input device reports it; the column (pin 42) reads low while the key is down.
//   - Vol- is the PMIC's home key. mtk-pmic-keys has an input device for it but, with the key routed
//     to its GPIO, never reports on it: the key's state is gpio 576 (mtk-pmic-gpiobase), 1 while down.
//   - The microphone switch on the back is pin 23: high with the microphones on, low with them cut
//     (privacy reads it). Each move is reported as a tap of the mute button, as on the ThinkSmart.
//
// None of them interrupts in a way userspace can wait on through these paths, so they are polled.
const (
	sparrowVolUpPin  = 42
	sparrowMicPin    = 23
	sparrowVolDown   = "/sys/class/gpio/gpio576/value"
	sparrowPoll      = 40 * time.Millisecond
	sparrowGPIOStart = "/sys/class/gpio/export"
)

func init() {
	if layout.Sparrow() {
		// The codes table (codes_cronos.go) still names all three, which is what Has answers from;
		// no input device here reports them.
		boardPoll = pollSparrow
	}
}

func sparrowVolDownDown() (bool, error) {
	b, err := os.ReadFile(sparrowVolDown)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(b)) == "1", nil
}

// pollSparrow reads the clock's controls until ctx ends.
func pollSparrow(ctx context.Context, c *Controller) error {
	if _, err := os.Stat(sparrowVolDown); err != nil {
		_ = os.WriteFile(sparrowGPIOStart, []byte("576"), 0o200)
	}
	read := func() (up, down, mic bool, err error) {
		lv, err := layout.SparrowPinLevels(sparrowVolUpPin, sparrowMicPin)
		if err != nil {
			return false, false, false, err
		}
		down, err = sparrowVolDownDown()
		if err != nil {
			return false, false, false, fmt.Errorf("vol-: %w", err)
		}
		return !lv[sparrowVolUpPin], down, lv[sparrowMicPin], nil
	}
	up, down, mic, err := read()
	if err != nil {
		return fmt.Errorf("buttons: sparrow: %w", err)
	}
	slog.Info("sparrow buttons polled", "vol_up_down", up, "vol_down_down", down, "mic_on", mic)

	var upHeld, downHeld *held
	defer func() {
		if upHeld != nil {
			upHeld.stop()
			c.mark(VolumeUp, false)
		}
		if downHeld != nil {
			downHeld.stop()
			c.mark(VolumeDown, false)
		}
	}()
	// A key already down at start is left until it comes up: its press was before this reader.
	wasUp, wasDown, wasMic := up, down, mic
	t := time.NewTicker(sparrowPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		up, down, mic, err := read()
		if err != nil {
			return fmt.Errorf("buttons: sparrow: %w", err)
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
