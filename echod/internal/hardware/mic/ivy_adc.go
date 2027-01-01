//go:build !dot && !spot && !panel

package mic

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/i2c"
)

// The Smart Display 7's microphone converter, a TLV320 on I2C bus 1 at 0x1b, with its reset on SoC pin
// 19. Lenovo's kernel leaves the pin low, holding the converter in reset, and has no driver for it: on
// Android an app of Lenovo's pulsed the pin and wrote the converter's setup table. This does the same.
//
// The table is Lenovo's and is never in this source or a release. It comes from the unit's own stock
// system_a when TECHO5 is put on it, as the clock's comes from its OEM app, and is kept with the unit's
// other Lenovo files.
//
// Pins 105 and 107 follow the microphone switch and are never driven.
const (
	ivyADCBus     = 1
	ivyADCAddr    = 0x1b
	ivyResetPin   = 19
	ivyResetHold  = 100 * time.Millisecond
	ivyTableBytes = 512 // far more than the table; a longer file is not one
)

// Where things are. Tests stand in for all of them.
var (
	ivyTablePath = "/store/lenovo/mic_init.bin"
	ivyGPIO      = "/sys/class/gpio"
	ivyMicPin    = func() (bool, error) {
		lv, err := layout.SparrowPinLevels(layout.IvyMicPin)
		return lv[layout.IvyMicPin], err
	}
	ivyOpenADC = func() (ivyRegs, error) { return i2c.Open(ivyADCBus, ivyADCAddr, false) }
)

type ivyRegs interface {
	WriteReg(reg, val uint8) error
	Close() error
}

// ivyTable reads the converter's setup: (register, value) byte pairs, in the order they are written.
func ivyTable() ([]byte, error) {
	b, err := os.ReadFile(ivyTablePath)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 || len(b)%2 != 0 || len(b) > ivyTableBytes {
		return nil, fmt.Errorf("%s is not a setup table (%d bytes)", ivyTablePath, len(b))
	}
	return b, nil
}

// ivyReset drives the converter's reset pin.
func ivyReset(level string) error {
	// The pins' numbers start at the SoC controller's base. It is looked up, so that a kernel which
	// numbers them otherwise never has the wrong pin driven.
	labels, _ := filepath.Glob(filepath.Join(ivyGPIO, "gpiochip*", "label"))
	for _, l := range labels {
		name, err := os.ReadFile(l)
		if err != nil || !strings.HasSuffix(strings.TrimSpace(string(name)), "1000b000.pinctrl") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(filepath.Dir(l), "base"))
		if err != nil {
			return err
		}
		base, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			return err
		}
		n := strconv.Itoa(base + ivyResetPin)
		dir := filepath.Join(ivyGPIO, "gpio"+n, "direction")
		if _, err := os.Stat(dir); err != nil {
			if err := os.WriteFile(filepath.Join(ivyGPIO, "export"), []byte(n), 0o200); err != nil {
				return err
			}
		}
		return os.WriteFile(dir, []byte(level), 0o200)
	}
	return errors.New("the SoC's pins were not found")
}

// ivyWaking is held for a wake: the capture opening and the watch below may both want one.
var ivyWaking sync.Mutex

// ivyWake resets the converter and writes its setup. It stops at the first write that fails and puts the
// converter back in reset, rather than leave it running half set up.
func ivyWake() (err error) {
	ivyWaking.Lock()
	defer ivyWaking.Unlock()
	table, err := ivyTable()
	if err != nil {
		return err
	}
	adc, err := ivyOpenADC()
	if err != nil {
		return err
	}
	defer adc.Close()
	defer func() {
		if err != nil {
			_ = ivyReset("low")
		}
	}()
	if err := ivyReset("low"); err != nil {
		return err
	}
	time.Sleep(ivyResetHold)
	if err := ivyReset("high"); err != nil {
		return err
	}
	time.Sleep(ivyResetHold)
	for i := 0; i < len(table); i += 2 {
		if err := adc.WriteReg(table[i], table[i+1]); err != nil {
			return fmt.Errorf("setup write %d of %d: %w", i/2+1, len(table)/2, err)
		}
	}
	slog.Info("ivy: microphone converter set up", "writes", len(table)/2)
	return nil
}

// ivyWakeAtOpen runs before the capture opens: at every start of TECHO5, after a boot or not. A failure
// does not stop the capture; the watch tries once more when the switch is on and nothing is heard.
func ivyWakeAtOpen() {
	if err := ivyWake(); err != nil {
		openLog.error("ivy: setting up the microphone converter failed", "err", err)
	}
}

// ivySilence is how long the microphones may read exactly zero with the switch on before the converter
// is woken again. A live converter's noise never does, and the switch cuts the data to exact zero.
const ivySilence = 3 * time.Second

// silenceWatch wakes the converter again, once, when the microphones stay dead with the switch on: after
// an unmute, or a start with the switch off, where the converter may have had no power to be set up. It
// tries again only after something was heard or the switch was off.
type silenceWatch struct {
	now   func() time.Time
	wake  func() error
	spawn func(func())

	quiet time.Time // since when every sample was zero with the switch on; zero while something is heard
	asked time.Time // when the switch was last read
	tried bool
	told  bool
}

var ivyWatch = &silenceWatch{now: time.Now, wake: ivyWake, spawn: func(f func()) { go f() }}

// heard is given every block as captured, on the capture's own goroutine, so it never waits: the wake
// runs on another.
func (w *silenceWatch) heard(pcm []byte) {
	for _, b := range pcm {
		if b != 0 {
			w.quiet, w.tried, w.told = time.Time{}, false, false
			return
		}
	}
	now := w.now()
	if now.Sub(w.asked) < 250*time.Millisecond {
		return
	}
	w.asked = now
	on, err := ivyMicPin()
	if err != nil {
		return
	}
	if !on {
		w.quiet, w.tried, w.told = time.Time{}, false, false
		return
	}
	if w.quiet.IsZero() {
		w.quiet = now
		return
	}
	if now.Sub(w.quiet) < ivySilence {
		return
	}
	if w.tried {
		if !w.told {
			w.told = true
			slog.Error("ivy: the microphones are still silent after the converter was set up again")
		}
		return
	}
	w.tried, w.quiet = true, now
	slog.Warn("ivy: the microphones read nothing with the switch on; setting the converter up again")
	w.spawn(func() {
		if err := w.wake(); err != nil {
			slog.Error("ivy: setting up the microphone converter again failed", "err", err)
		}
	})
}
