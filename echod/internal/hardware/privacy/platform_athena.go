//go:build !dot && !spot && !panel

package privacy

import (
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// The 2nd gen Show 8 on TECHO5's mainline kernel, and the 2nd gen Show 5 on either kernel, have two
// mutes, one on top of the other, as a Home Assistant Voice PE has:
//
//   - The button's: the hardware latch. TECHO5's mainline kernel has no gpio-privacy driver, so the
//     latch's state line (GPIO63) is a gpio-keys switch, SW_MUTE_DEVICE, 1 while muted (seen
//     2026-10-15: 1 on the first press, 0 on the second). The red light follows it in hardware. The
//     enable line (GPIO159) is left unclaimed and is not driven from here. Measured on a unit
//     2026-11-22: a 1000 ms high pulse on it engages the latch, and no pulse (50, 1000 or 3000 ms)
//     releases it, whether the button or a pulse set it. As on the 2nd gen Show 5, only the button
//     lets the microphones back from the latch. Timed off the switch's events on a unit 2026-11-22:
//     a press releases the latch about 0.25 s after the button goes down, but sets it only about
//     1.3 s after (the enable pulse), and a second press inside that window is lost: the latch ends
//     up set.
//   - Home Assistant's and the screen's: the software mute. The microphone converter (TLV320ADC5140)
//     stops putting its four channels on the bus (CHn_ASI_EN off: every sample reads exactly zero,
//     measured 2026-11-22, and it switches both ways under a running capture), and the capture hands
//     on silence from the next frame (softwareCut), so the pre-roll history hears nothing while the
//     converter catches up. It does not light the red light, which is the latch's own; the screen's
//     "microphone off" pill says it, and says only it: a mute of the button's alone has the light.
//     Software can lift it, so it is as strong as root, as the Echo Dot 2nd gen's mute_lamp is.
//
// The button is the stronger of the two, both ways:
//
//   - Pressed while only the software mute is on, it sets the latch as always (the hardware does that
//     itself), and both are on.
//   - Pressed to release the latch, it lifts the software mute with it, so the microphones are live.
//     Somebody at the device who presses the button to get the microphones back gets them back,
//     instead of a red light that goes out over microphones that stay cut. The screen says that a mute
//     set from Home Assistant or the screen went with it (LiftedByButton, feature/mute).
//   - Home Assistant and the screen cannot release the latch: unmuting while the button holds it is
//     ErrButtonOnly, and leaves the software mute as it is.
//
// The latch can move with no key event: a pulse on GPIO159 sets it with only the switch changing. So
// the switch itself is followed (Observe), not only the button, and Home Assistant hears about every
// move.
//
// The 2nd gen Show 5 (cronos) has the same two mutes, on LineageOS's 4.9 kernel and on TECHO5's
// mainline one alike (#1083). Its latch is the gpio-privacy driver's (platform_cronos.go), one-way from
// software as measured there: read from the driver's state file, as the latch alone was, and followed
// through the driver's switch device, gpio-privacy-state (SW_MUTE_DEVICE), which both kernels register
// (read off a unit on 4.9, docs/hardware.md; TECHO5's port, patch 0052). Its software mute is the frames
// alone: its microphones come over SPI through an FPGA, with no channel switch of the converter's here,
// and every capture hands on silence from the next frame while softwareCut is set (hardware/mic). How
// soon its switch reports a press, and so how soon the button's release lifts the software mute, is not
// measured; feature/mute waits out toggleLag for it either way.
const swMuteDevice = 0x0e

// buttonLatch is where a software mute's hardware latch is read and followed, on one board.
type buttonLatch struct {
	read  func() (bool, error) // the latch now
	node  string               // the input device whose SW_MUTE_DEVICE follows the latch
	codec bool                 // the software mute also switches the microphone converter's channels off
	poll  bool                 // with node missing, the latch is polled (read) rather than waited for
}

var (
	// athenaButton is the 2nd gen Show 8's latch on TECHO5's mainline kernel: gpio-keys' switch.
	athenaButton = &buttonLatch{read: func() (bool, error) { return athenaLatch() }, node: "gpio-keys", codec: true}

	// cronosButton is the 2nd gen Show 5's, on either kernel: gpio-privacy's state file and switch.
	cronosButton = &buttonLatch{read: func() (bool, error) { return cronosLatch() }, node: "gpio-privacy-state", poll: true}
)

// athenaLatch reads the 2nd gen Show 8's latch. Tests stand in for it.
var athenaLatch = func() (bool, error) {
	dev, err := input.Find("gpio-keys")
	if err != nil {
		return false, fmt.Errorf("privacy: %w", err)
	}
	defer dev.Close()
	return dev.Switch(swMuteDevice)
}

// cronosLatch reads the 2nd gen Show 5's latch from gpio-privacy's state file, as platform{} does.
// Tests stand in for it.
var cronosLatch = func() (bool, error) { return reads(state, "1") }

// latchLifted is set when the button released the latch while the software mute was on, and taken
// by LiftedByButton.
var latchLifted atomic.Bool

// softLatch is a software mute over a button's latch, which only the button lets go of.
type softLatch struct{ b *buttonLatch }

// Get is muted when either mute is on.
func (m softLatch) Get() (bool, error) {
	latched, err := m.b.read()
	if err != nil {
		return softwareCut.Load(), err
	}
	return latched || softwareCut.Load(), nil
}

// Latched reads the button's latch alone, for a process that is not the daemon (the CLI), whose copy
// of the software mute means nothing.
func (m softLatch) Latched() (bool, error) { return m.b.read() }

func (softLatch) heldByTheDaemon() {}

// HardwareActs is true either way: the button moves the latch itself, and its release lifts the
// software mute (latchFollow) before the tap is heard.
func (softLatch) HardwareActs(bool) bool { return true }

func (softLatch) Lag() time.Duration { return toggleLag }

// Set puts the software mute on or takes it off. Muting always puts it on, even over a set latch, so
// that it is what was asked for that is saved and restored, not where the latch happened to be.
// Unmuting while the latch is set is the button's alone. The latch itself is never written: the
// button's light is the button's.
func (m softLatch) Set(muted bool) error {
	if muted {
		latchSoft.Lock()
		defer latchSoft.Unlock()
		latchLifted.Store(false)
		softwareCut.Store(true)
		return m.b.cut(true)
	}
	latched, err := m.b.read()
	if err != nil {
		return err
	}
	if latched {
		return ErrButtonOnly
	}
	return latchRelease(m.b)
}

func (m softLatch) Toggle() (bool, error) {
	is, err := m.Get()
	if err != nil {
		return false, err
	}
	return !is, m.Set(!is)
}

// Saved is what the mute feature keeps for the next start: the software mute alone. A latch the button
// set is the button's, and a mute that was never asked for in Home Assistant or on the screen is not
// brought back as one.
func (softLatch) Saved() bool { return softwareCut.Load() }

// SoftwareMuted is whether the software mute is on, which the screen says (the latch has its light).
func (softLatch) SoftwareMuted() bool { return softwareCut.Load() }

// LiftedByButton reports, once, that the button's release took the software mute with it.
func (softLatch) LiftedByButton() bool { return latchLifted.Swap(false) }

// cut switches the converter's channels where the software mute includes them (the 2nd gen Show 8),
// and does nothing where it is the frames alone (the 2nd gen Show 5).
func (b *buttonLatch) cut(off bool) error {
	if !b.codec {
		return nil
	}
	return codecCut(off)
}

// latchSoft is held across both halves of every move of the software mute, its flag and the
// converter's channels: Set from Home Assistant or the screen, and the button's lift (latchFollow), which
// runs on the latch watch's own goroutine. Without it the button could lower the flag, Home Assistant
// mute (flag up, channels off), and the button's second half then switch the channels back on under
// the software mute. It is taken before hardware/mic's channel lock (codecCut), never after it.
var latchSoft sync.Mutex

// latchRelease takes the software mute off: the frames first, then the converter's channels.
func latchRelease(b *buttonLatch) error {
	latchSoft.Lock()
	defer latchSoft.Unlock()
	return latchReleaseLocked(b)
}

// latchLift is the button's release: it takes the software mute off with the latch if it is on, and
// marks the lift for the screen. lifted is false when there was nothing to lift. The check and the
// release are one move, so a mute from Home Assistant lands either before it (and is lifted) or after
// it (and stays).
func latchLift(b *buttonLatch) (lifted bool, err error) {
	latchSoft.Lock()
	defer latchSoft.Unlock()
	if !softwareCut.Load() {
		return false, nil
	}
	err = latchReleaseLocked(b)
	latchLifted.Store(true)
	return true, err
}

// latchReleaseLocked is latchRelease with latchSoft held.
func latchReleaseLocked(b *buttonLatch) error {
	// The flag before the channels: a capture opening in between (hardware/mic's athenaInit) reads the
	// flag to decide the channels, and one that read it still set after the channels went on would
	// switch them off again under microphones that are meant to be live.
	softwareCut.Store(false)
	return b.cut(false)
}

// Observe follows the latch and calls fn whenever it moves, the button's release having lifted the
// software mute first. It reads the switch's events from the latch's input device, as the lens cover
// does, and opens the node again if a read fails. Where that device is missing and the latch can be
// read without it (the 2nd gen Show 5's state file), the latch is polled instead.
func (m softLatch) Observe(fn func()) (cancel func()) {
	b := m.b
	var stop atomic.Bool
	var current atomic.Pointer[input.Device]
	safe.Go("mute latch watch", func() {
		for !stop.Load() {
			dev, err := input.Find(b.node)
			if err != nil && b.poll {
				slog.Warn("privacy: the mute latch's switch is missing, so the latch is polled", "device", b.node, "err", err)
				latchFollow(b, pollLatch(b.read, stop.Load, latchPoll), fn)
				return
			}
			if err != nil {
				slog.Warn("privacy: the mute latch cannot be followed", "err", err)
				time.Sleep(5 * time.Second)
				continue
			}
			current.Store(dev)
			if stop.Load() { // canceled while it was being found: cancel saw no device to close
				_ = dev.Close()
				return
			}
			latchFollow(b, dev.Read, fn)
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

// latchPoll is how often a latch without its switch is read.
const latchPoll = 200 * time.Millisecond

// errStopped ends a poll of the latch.
var errStopped = errors.New("privacy: the mute latch watch was stopped")

// pollLatch reads the latch every so often and hands on each move as the switch's event would come,
// so latchFollow takes it the same way. A read that fails is tried again at the next look.
func pollLatch(read func() (bool, error), stopped func() bool, every time.Duration) func() (input.Event, error) {
	last, err := read()
	known := err == nil
	return func() (input.Event, error) {
		for !stopped() {
			time.Sleep(every)
			now, err := read()
			if err != nil {
				continue
			}
			if known && now == last {
				continue
			}
			was := known
			last, known = now, true
			if !was {
				continue // the first reading after failures is a position, not a move
			}
			var v int32
			if now {
				v = 1
			}
			return input.Event{Type: input.EvSw, Code: swMuteDevice, Value: v}, nil
		}
		return input.Event{}, errStopped
	}
}

// latchKeyGrace is how long a move of the latch waits before it is handed on.
var latchKeyGrace = 150 * time.Millisecond

// latchFollow reads events until read fails, acting on each move of the latch.
func latchFollow(b *buttonLatch, read func() (input.Event, error), fn func()) {
	for {
		e, err := read()
		if err != nil {
			return
		}
		if e.Type != input.EvSw || e.Code != swMuteDevice {
			continue
		}
		latched := e.Value != 0
		if !latched {
			lifted, err := latchLift(b)
			if err != nil {
				slog.Error("privacy: lifting the software mute with the button failed", "err", err)
			}
			if lifted {
				slog.Info("privacy: the mute button lifted the software mute with the latch")
			}
		}
		// The switch and the button's key can come from the same node, each debounced on its own, so
		// the key can arrive just after the switch. A little time lets a press be seen as down first,
		// and left to the tap that follows it (feature/mute's external).
		time.Sleep(latchKeyGrace)
		fn()
	}
}
