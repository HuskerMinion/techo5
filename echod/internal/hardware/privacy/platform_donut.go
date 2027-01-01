//go:build dot && (donut || cannoli || lidar || octave)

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
// The Echo Plus 2nd gen (lidar) is only ever on a mainline kernel: its latch is on GPIO 18 and its button,
// KEY_MICMUTE (248), on GPIO 108, both on gpio-keys.
//
// On a mainline kernel without gpio-privacy, the hardware mute latch state is exposed on "gpio-keys" as
// SW_MUTE_DEVICE (0x0e).
//
// Either way Home Assistant's mute is a software one beside the latch (softMute), as on the 2nd gen
// Show 5, so Home Assistant can take it off again. The latch stays the button's, and its release lifts
// the software mute too.
const (
	gpioDir      = "/sys/devices/platform/gpio-privacy"
	swMuteDevice = 0x0e
)

// gpioPrivacyDir is gpioDir; tests replace it to exercise both 4.9 (present) and mainline (absent) paths.
var gpioPrivacyDir = gpioDir

// latch is the gpio-privacy mute.
type latch struct{ softMute }

// latchSwitch is the input device on which gpio-privacy reports the latch as SW_MUTE_DEVICE.
const latchSwitch = "gpio-privacy-state"

// OnMove calls fn each time the latch moves, its release having lifted the software mute first. Where the
// driver has no such device (the Echo Input) the latch is polled. It reports false without the driver.
func (latch) OnMove(fn func()) bool {
	if !present(gpioPrivacyDir) {
		return false
	}
	follow := func(read func() (input.Event, error)) {
		followLatch(read, func(latched bool) {
			latchMoved(latched)
			fn()
		})
	}
	device, err := input.Find(latchSwitch)
	if err != nil {
		next := pollLatch(donutLatch, latchPollStopped, latchPoll)
		safe.Go("mute latch poll", func() { follow(next) })
		return true
	}
	_ = device.Close()
	watchSwitch(latchSwitch, follow)
	return true
}

// latchPollStopped ends the poll of the latch. Only tests end it.
var latchPollStopped = func() bool { return false }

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

// donutLatch reads the button's latch: gpio-privacy's state file, or mainline's gpio-keys switch. Tests
// replace it.
var donutLatch = func() (bool, error) {
	if present(gpioPrivacyDir) {
		return reads(gpioPrivacyDir+"/state", "1")
	}
	dev, err := input.Find("gpio-keys")
	if err != nil {
		return false, fmt.Errorf("privacy: %w", err)
	}
	defer dev.Close()
	return dev.Switch(swMuteDevice)
}

var (
	// donutOpen is whether the latch was open as the software mute went on and has not been on since. A
	// release heard now is from before that mute, and doesn't lift it.
	donutOpen     atomic.Bool
	donutLifted   atomic.Bool
	donutSoftMu   sync.Mutex
	donutKeyGrace = 150 * time.Millisecond
)

// softMute is the button's latch with a software mute beside it.
type softMute struct{}

// mainlineLatch is softMute on a kernel without gpio-privacy.
type mainlineLatch struct{ softMute }

// Get is muted when either mute is on.
func (softMute) Get() (bool, error) {
	if softwareCut.Load() {
		return true, nil
	}
	return donutLatch()
}

func (softMute) Latched() (bool, error) { return latchOn() }

// latchOn reads the latch, and notes that it has been on.
func latchOn() (bool, error) {
	on, err := donutLatch()
	if err == nil && on {
		donutOpen.Store(false)
	}
	return on, err
}

// latchSet pulses the board's MUTE_SET line where there is no gpio-privacy to do it and software can
// reach the line (latchset_brownie.go), and latchSettle is how long the latch is given to show it took.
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
func (softMute) SetLatch() (bool, error) {
	set := latchSet
	if present(gpioPrivacyDir) {
		set = func() error { return write(gpioPrivacyDir+"/enable", "1") }
	}
	if set == nil {
		return false, nil
	}
	if err := set(); err != nil {
		return true, err
	}
	for waited := time.Duration(0); ; waited += 25 * time.Millisecond {
		if on, err := latchOn(); err == nil && on {
			return true, nil
		}
		if waited >= latchSettle {
			return true, errors.New("privacy: the mute latch did not set")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (softMute) heldByTheDaemon() {}

// HardwareActs is true either way: the press has changed the latch before its key event arrives.
func (softMute) HardwareActs(bool) bool { return true }

// Lag is how long after the key event the state is to be believed. Not measured yet; the Fire OS 6
// keypad driver's figure (driver.go) until it is.
func (softMute) Lag() time.Duration { return 500 * time.Millisecond }

func (softMute) Set(muted bool) error {
	latched, err := latchOn()
	if muted {
		donutSoftMu.Lock()
		defer donutSoftMu.Unlock()
		donutOpen.Store(err == nil && !latched)
		donutLifted.Store(false)
		softwareCut.Store(true)
		return codecCut(true)
	}
	if err != nil {
		return err
	}
	if latched {
		return ErrButtonOnly
	}
	donutSoftMu.Lock()
	defer donutSoftMu.Unlock()
	softwareCut.Store(false)
	return codecCut(false)
}

func (m softMute) Toggle() (bool, error) {
	is, err := m.Get()
	if err != nil {
		return false, err
	}
	return !is, m.Set(!is)
}

func (softMute) SoftwareMuted() bool  { return softwareCut.Load() }
func (softMute) LiftedByButton() bool { return donutLifted.Swap(false) }

func donutLift() (lifted bool, err error) {
	donutSoftMu.Lock()
	defer donutSoftMu.Unlock()
	if !softwareCut.Load() || donutOpen.Load() {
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
		latchMoved(latched)
		time.Sleep(donutKeyGrace)
		fn()
	})
}

// latchMoved takes a move of the latch into account for the software mute beside it.
func latchMoved(latched bool) {
	if latched {
		donutOpen.Store(false)
		return
	}
	liftWithButton()
}

// liftWithButton takes the software mute off with the latch the button has just released.
func liftWithButton() {
	lifted, err := donutLift()
	if err != nil {
		slog.Error("privacy: lifting software mute with button failed", "err", err)
	}
	if lifted {
		slog.Info("privacy: mute button lifted software mute with hardware latch")
	}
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
	slog.Info("privacy: mute backend", "backend", "gpio-privacy+software")
	return latch{}, nil
}

func platformLight() (LED, error) { return noLED{}, nil }

func platformLightHasLevels() bool { return false }

// seedSoftwareCut puts the saved mute in force before capture opens. See privacy.Seed.
func seedSoftwareCut(muted bool) { softwareCut.Store(muted) }
