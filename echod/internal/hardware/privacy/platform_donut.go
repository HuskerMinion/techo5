//go:build dot && (donut || cannoli || lidar)

package privacy

import (
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// The Echo Dot 3rd gen's mute is Amazon's gpio-privacy driver: the button's press is a latch in the
// hardware that cuts the microphones, its state is in sysfs, and the key (113) arrives on the
// "gpio-privacy" input device. Software can set the latch through enable but cannot clear it: only the
// button lets the microphones back (echo-dot-assist, devices/donut/README.md; the sysfs files read on
// unit 1, 2026-10-23). The Echo Input (cupcake) has the same driver and the same files: its device
// trees put the latch on another GPIO by board revision, which the kernel hides from sysfs
// (echo-dot-assist, docs/re-cupcake.md). The Echo Dot 5th gen (cannoli) has Amazon's 5.4 port of the
// same driver with the same two files (drivers/input/keyboard/gpio_privacy.c in its GPL tree, enable
// refusing 0 the same way); its lines are on the CPLD (SLG4BZ45575): the state on MUTE_STATE_L, the
// button on BTN_MUTE_L and the cut on SW_MUTE_SET, a 50 ms pulse. Its state and button are two input
// devices, gpio-privacy-state (SW_MUTE_DEVICE) and gpio-privacy-button (KEY_MUTE). The Echo Dot 4th gen
// (brownie) uses gpio-privacy on Amazon's 4.9 kernel and gpio-keys SW_MUTE_DEVICE (GPIO 13
// MUTE_STATUS_OD_L) on TECHO5's mainline 6.18 kernel.
//
// On a mainline kernel without gpio-privacy, the hardware mute latch state is exposed on "gpio-keys" as
// SW_MUTE_DEVICE (0x0e). There, mainlineLatch reads the hardware latch from evdev and layers a
// software mute on top so Home Assistant can toggle mute on and off while the physical button still
// controls the real hardware latch and lifts any software mute on release.
const (
	gpioDir      = "/sys/devices/platform/gpio-privacy"
	swMuteDevice = 0x0e
)

// gpioPrivacyDir is gpioDir; tests replace it to exercise both 4.9 (present) and mainline (absent) paths.
var gpioPrivacyDir = gpioDir

// errButtonOnly is Set asked to release a mute that only the button can release.
var errButtonOnly = errors.New("privacy: this Echo releases its mute only with the button")

// latch is the gpio-privacy mute.
type latch struct{}

func (latch) Get() (bool, error) { return reads(gpioPrivacyDir+"/state", "1") }

// HardwareActs is true either way: the press has changed the latch before its key event arrives.
func (latch) HardwareActs(bool) bool { return true }

// Lag is how long after the key event the state is to be believed. Not measured yet; the Fire OS 6
// keypad driver's figure (driver.go) until it is.
func (latch) Lag() time.Duration { return 500 * time.Millisecond }

// Set cuts the microphones, and does nothing when they are already where they are asked to be.
// Releasing is the button's alone.
func (l latch) Set(muted bool) error {
	switch is, err := l.Get(); {
	case err != nil:
		return err
	case is == muted:
		return nil
	case muted:
		return write(gpioPrivacyDir+"/enable", "1")
	}
	return errButtonOnly
}

func (l latch) Toggle() (bool, error) {
	is, err := l.Get()
	if err != nil {
		return false, err
	}
	return !is, l.Set(!is)
}

// latchSwitch is the input device on which gpio-privacy reports the latch as SW_MUTE_DEVICE.
const latchSwitch = "gpio-privacy-state"

// OnMove calls fn each time the latch moves. It reports false where the driver has no such device.
func (latch) OnMove(fn func()) bool {
	device, err := input.Find(latchSwitch)
	if err != nil {
		return false
	}
	_ = device.Close()
	watchSwitch(latchSwitch, func(read func() (input.Event, error)) {
		followLatch(read, func(bool) { fn() })
	})
	return true
}

// followLatch calls moved with each new position of the mute switch, until a read fails.
func followLatch(read func() (input.Event, error), moved func(latched bool)) {
	for {
		event, err := read()
		if err != nil {
			return
		}
		if event.Type == input.EvSw && event.Code == swMuteDevice {
			moved(event.Value != 0)
		}
	}
}

// donutLatch reads the hardware mute switch from mainline gpio-keys. Tests replace it.
var donutLatch = func() (bool, error) {
	dev, err := input.Find("gpio-keys")
	if err != nil {
		return false, fmt.Errorf("privacy: %w", err)
	}
	defer dev.Close()
	return dev.Switch(swMuteDevice)
}

var (
	donutLifted   atomic.Bool
	donutSoftMu   sync.Mutex
	donutKeyGrace = 150 * time.Millisecond
)

// mainlineLatch tracks the hardware latch via gpio-keys SW_MUTE_DEVICE alongside a software mute.
type mainlineLatch struct{}

func (mainlineLatch) Get() (bool, error) {
	latched, err := donutLatch()
	if err != nil {
		return softwareCut.Load(), err
	}
	return latched || softwareCut.Load(), nil
}

func (mainlineLatch) Latched() (bool, error) { return donutLatch() }

// latchSet pulses the board's MUTE_SET line where software can reach it (latchset_brownie.go), and
// latchSettle is how long the latch is given to show it took.
//
// TODO: On lidar, MT8516 GPIO107 (MSDC1_DAT1, active-low, default output-high in the mainline DT)
// can force the hardware privacy latch on from software. Measure the required active-low pulse width
// and verify the gpiochip0 line offset on a lidar unit before wiring latchSet for lidar.
var (
	latchSet    func() error
	latchSettle = 500 * time.Millisecond
)

// SetLatch sets the button's latch from software, as a press would, where the board has the line for
// it: the first answer says whether it has. The latch only sets this way; the button alone releases
// it (measured on the Echo Dot 4th gen, 2026-12-21).
func (mainlineLatch) SetLatch() (bool, error) {
	if latchSet == nil {
		return false, nil
	}
	if err := latchSet(); err != nil {
		return true, err
	}
	for waited := time.Duration(0); ; waited += 25 * time.Millisecond {
		if on, err := donutLatch(); err == nil && on {
			return true, nil
		}
		if waited >= latchSettle {
			return true, errors.New("privacy: the mute latch did not set")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (mainlineLatch) heldByTheDaemon() {}

func (mainlineLatch) HardwareActs(bool) bool { return true }

func (mainlineLatch) Lag() time.Duration { return 500 * time.Millisecond }

func (mainlineLatch) Set(muted bool) error {
	if muted {
		donutSoftMu.Lock()
		defer donutSoftMu.Unlock()
		donutLifted.Store(false)
		softwareCut.Store(true)
		return codecCut(true)
	}
	latched, err := donutLatch()
	if err != nil {
		return err
	}
	if latched {
		return errButtonOnly
	}
	donutSoftMu.Lock()
	defer donutSoftMu.Unlock()
	softwareCut.Store(false)
	return codecCut(false)
}

func (m mainlineLatch) Toggle() (bool, error) {
	is, err := m.Get()
	if err != nil {
		return false, err
	}
	return !is, m.Set(!is)
}

func (mainlineLatch) Saved() bool          { return softwareCut.Load() }
func (mainlineLatch) SoftwareMuted() bool  { return softwareCut.Load() }
func (mainlineLatch) LiftedByButton() bool { return donutLifted.Swap(false) }

func donutLift() (lifted bool, err error) {
	donutSoftMu.Lock()
	defer donutSoftMu.Unlock()
	if !softwareCut.Load() {
		return false, nil
	}
	softwareCut.Store(false)
	err = codecCut(false)
	donutLifted.Store(true)
	return true, err
}

func (mainlineLatch) Observe(fn func()) (cancel func()) {
	return watchSwitch("gpio-keys", func(read func() (input.Event, error)) { donutFollow(read, fn) })
}

// watchSwitch gives follow the input device named device, and again each time follow returns.
func watchSwitch(device string, follow func(read func() (input.Event, error))) (cancel func()) {
	var stop atomic.Bool
	var current atomic.Pointer[input.Device]
	safe.Go("mute latch watch", func() {
		for !stop.Load() {
			dev, err := input.Find(device)
			if err != nil {
				slog.Warn("privacy: mute latch cannot be followed", "err", err)
				time.Sleep(5 * time.Second)
				continue
			}
			current.Store(dev)
			if stop.Load() { // canceled while it was being found: cancel saw no device to close
				_ = dev.Close()
				return
			}
			follow(dev.Read)
			_ = dev.Close()
			if !stop.Load() {
				time.Sleep(time.Second)
			}
		}
	})
	return func() {
		stop.Store(true)
		if dev := current.Load(); dev != nil {
			_ = dev.Close()
		}
	}
}

func donutFollow(read func() (input.Event, error), fn func()) {
	followLatch(read, func(latched bool) {
		if !latched {
			lifted, err := donutLift()
			if err != nil {
				slog.Error("privacy: lifting software mute with button failed", "err", err)
			}
			if lifted {
				slog.Info("privacy: mute button lifted software mute with hardware latch")
			}
		}
		time.Sleep(donutKeyGrace)
		fn()
	})
}

// noLED stands in for a mute light the Dot 3 does not have: its ring shows the mute (the Echo Input's
// one LED, there).
type noLED struct{}

func (noLED) SetBright(bool) error  { return nil }
func (noLED) Bright() (bool, error) { return true, nil }

func useMainlineLatch() bool {
	return (layout.Cannoli() || layout.Lidar()) && !present(gpioPrivacyDir)
}

func platformMute() (Mute, error) {
	if useMainlineLatch() {
		slog.Info("privacy: mute backend", "backend", "gpio-keys+software")
		return mainlineLatch{}, nil
	}
	slog.Info("privacy: mute backend", "backend", "gpio-privacy")
	return latch{}, nil
}

func platformLight() (LED, error) { return noLED{}, nil }

func seedSoftwareCut(muted bool) {
	if useMainlineLatch() {
		softwareCut.Store(muted)
	}
}
