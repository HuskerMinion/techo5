//go:build dot && iris

package buttons

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"
)

// The Iris's four buttons are on GPIOs polled by tonly_button in the stock firmware.
// With tonly_button stopped, boardPoll reads them directly. The mc3416 accelerometer
// (mc3416_input) also fires on button vibration but cannot distinguish which button
// was pressed, so it is ignored (notButtons) and its threshold is left at 6000.
const (
	irisGPIOVolDown = 417
	irisGPIOVolUp   = 418
	irisGPIOAction  = 504
	irisGPIOMute    = 411
	irisPoll        = 40 * time.Millisecond
)

var irisButtons = [4]struct {
	gpio int
	name Name
}{
	{irisGPIOVolDown, VolumeDown},
	{irisGPIOVolUp, VolumeUp},
	{irisGPIOAction, Action},
	{irisGPIOMute, Mute},
}

func init() {
	boardInit = irisInit
	boardPoll = pollIris
}

func irisInit() error {
	for _, b := range irisButtons {
		path := fmt.Sprintf("/sys/class/gpio/gpio%d", b.gpio)
		if _, err := os.Stat(path); err != nil {
			_ = os.WriteFile("/sys/class/gpio/export", []byte(fmt.Sprintf("%d", b.gpio)), 0o200)
		}
		_ = os.WriteFile(fmt.Sprintf("%s/direction", path), []byte("in"), 0o200)
	}
	return nil
}

func irisReadGPIO(gpio int) (bool, error) {
	b, err := os.ReadFile(fmt.Sprintf("/sys/class/gpio/gpio%d/value", gpio))
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(b)) == "0", nil
}

func pollIris(ctx context.Context, c *Controller) error {
	type state struct {
		down bool
		held *held
	}
	var states [4]state

	for i, b := range irisButtons {
		down, err := irisReadGPIO(b.gpio)
		if err != nil {
			return fmt.Errorf("buttons: iris gpio %d: %w", b.gpio, err)
		}
		states[i].down = down
	}
	slog.Info("iris buttons ready",
		"vol_down", states[0].down, "vol_up", states[1].down,
		"action", states[2].down, "mute", states[3].down)

	defer func() {
		for i, b := range irisButtons {
			if states[i].held != nil {
				c.abandon(b.name, states[i].held)
			}
		}
	}()

	t := time.NewTicker(irisPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		for i, b := range irisButtons {
			down, err := irisReadGPIO(b.gpio)
			if err != nil {
				return fmt.Errorf("buttons: iris gpio %d: %w", b.gpio, err)
			}
			was := states[i].down
			states[i].down = down
			switch {
			case down && !was:
				states[i].held = c.pressed(b.name)
			case !down && was && states[i].held != nil:
				c.released(b.name, states[i].held)
				states[i].held = nil
			}
		}
	}
}
