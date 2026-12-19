//go:build !dot && !spot && !panel

package privacy

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Echo Show 5 exposes its mute through the gpio-privacy platform driver rather than a bare
// GPIO: `state` reads the latch (1 while the microphones are cut) and a write to `enable` pulses
// the enable line for the device tree's toggle duration (1000 ms), which engages it. The red mute
// indicator is part of the same circuit and follows the latch on its own.
//
// The latch is one-way from software. Measured 2026-09-14: a write of "1" cuts the microphones;
// a second "1", or a "0", leaves them cut, and only the physical button releases them. That is
// the privacy design of the hardware rather than a gap in the driver, so Set(false) reports it
// instead of pretending. TECHO5 leaves the latch to the button there and puts its own software mute
// beside it, as on the 2nd gen Show 8 (softLatch, platform_athena.go): platform{} is the 1st gen
// Show 5's and the 1st gen Show 8's mute, and the 2nd gen Show 8's on Amazon's kernel.
//
// The 1st gen (checkers) has the same latch behind Amazon's amazon-gating driver, with the same
// state and enable files and the red light following the latch, but its button does not set the
// latch: it only sends the key, and releases a latch that is set. Measured on a unit 2026-09-19
// (techo5-checkers docs/hardware.md). So there a press with the microphones live is the
// daemon's to act on, and a press while muted is only news.
//
// The Show 8 (crown) carries the same amazon-gating driver, with the same state and enable files
// and no gpio-privacy at all; read off a unit 2026-09-22, where the latch sat at 0 and enable was
// write-only, as on checkers. Whether its button also only releases has not been measured — that
// needs a finger on the unit while a capture is open — so it is assumed to match the driver it
// shares. If it turns out to set the latch itself, gating() is the one place to correct.
//
// The 2nd gen Show 8 (athena) is the 2nd gen Show 5's arrangement under Amazon's own kernel: the
// gpio-privacy driver at the same path, with gpio-privacy-state and gpio-privacy-button input devices
// and an enable line pulsed for 1000 ms. Read off the unit 2026-10-14: the state line goes low when
// muted, which the driver reports as the latch set, and the red light follows it in hardware. That
// the driver's state and enable files read and pulse there as they do on cronos is not yet checked.
var (
	dir    = latchDir()
	state  = dir + "/state"
	enable = dir + "/enable"
)

// gating is whether the mute is Amazon's amazon-gating driver rather than gpio-privacy.
func gating() bool { return layout.Checkers() || layout.Crown() }

func latchDir() string {
	if gating() {
		return "/sys/devices/platform/amazon-gating"
	}
	return "/sys/devices/platform/gpio-privacy"
}

const (
	// toggleLag is how long the latch takes to report the flip once enable has been pulsed,
	// with margin over the 1000 ms pulse.
	toggleLag = 1400 * time.Millisecond
)

// platform is the mute as the gpio-privacy driver exposes it.
type platform struct{}

func (platform) Get() (bool, error) { return reads(state, "1") }

// On the 2nd gen the button feeds the same latch, so by the time the key event arrives the state has
// already changed, and acting on the press would toggle it straight back. An amazon-gating button
// only releases: it has acted when the microphones were cut, and not when they were live.
func (platform) HardwareActs(wasMuted bool) bool { return !gating() || wasMuted }

func (platform) Lag() time.Duration { return toggleLag }

// Set engages the latch when asked to mute and waits for it to report the change. Unmuting is
// the button's alone; asking for it is an error, not a no-op, so whatever asked can say so.
func (p platform) Set(muted bool) error {
	is, err := p.Get()
	if err != nil {
		return err
	}
	if is == muted {
		return nil
	}
	if !muted {
		return ErrButtonOnly
	}
	if err := write(enable, "1"); err != nil {
		return fmt.Errorf("privacy: pulsing enable: %w", err)
	}
	deadline := time.Now().Add(toggleLag)
	for time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		if now, err := p.Get(); err == nil && now == muted {
			return nil
		}
	}
	return errors.New("privacy: the mute latch did not change")
}

func (p platform) Toggle() (bool, error) {
	is, err := p.Get()
	if err != nil {
		return false, err
	}
	return !is, p.Set(!is)
}

// noLED stands in for the mute button's light: on this device it is driven by the privacy circuit
// itself and has no brightness control, so it always reads bright while muted.
type noLED struct{}

func (noLED) SetBright(bool) error  { return nil }
func (noLED) Bright() (bool, error) { return true, nil }

// boardMute, where a board of this build sets it, is its mute, ahead of every latch below: software{}
// for a board with neither a mute button nor a switch. Nil on every Show.
var boardMute Mute

func platformMute() (Mute, error) {
	if boardMute != nil {
		return boardMute, nil
	}
	if layout.Skylight() {
		// No microphone, so no latch and nothing to mute.
		return nil, fmt.Errorf("privacy: this device has no microphone to mute")
	}
	if layout.AthenaMainline() {
		return softLatch{athenaButton}, nil
	}
	if !present(state) {
		return nil, fmt.Errorf("privacy: %s is missing", state)
	}
	if layout.Cronos() {
		// The 2nd gen Show 5, on LineageOS's 4.9 kernel and on TECHO5's mainline one alike: the
		// gpio-privacy latch is the button's, and Home Assistant's and the screen's mute is software.
		return softLatch{cronosButton}, nil
	}
	return platform{}, nil
}

func platformLight() (LED, error) { return noLED{}, nil }

func write(path, value string) error { return os.WriteFile(path, []byte(value), 0o644) }

func reads(path, value string) (bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(b)) == value, nil
}

// Nothing to seed where the hardware holds the microphones: the saved state reaches the latch through
// the mute feature. A board whose mute is the software one (boardMute) is seeded as the Spot is, so a
// mute saved from last time is in force before capture opens. See privacy.Seed.
//
// The 2nd gen Show 8 on TECHO5's mainline kernel and the 2nd gen Show 5 are seeded too, once: their
// software mute (softLatch) is this flag (and on the Show 8 the converter's channel enables, which the
// microphones open with off while the flag is set, hardware/mic), so a mute saved from Home Assistant
// holds from the first frame. Only the first time, because capture seeds again whenever it is
// restarted, and by then the flag is softLatch's to keep: a button that has just lifted the mute would
// otherwise be undone by a restart that read the setting before it was saved.
func seedSoftwareCut(muted bool) {
	if _, soft := boardMute.(software); soft {
		softwareCut.Store(muted)
		return
	}
	if (layout.AthenaMainline() || layout.Cronos()) && latchSeeded.CompareAndSwap(false, true) {
		softwareCut.Store(muted)
	}
}

// latchSeeded is whether a software mute beside a latch has been seeded.
var latchSeeded atomic.Bool
