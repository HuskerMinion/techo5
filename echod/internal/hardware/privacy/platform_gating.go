//go:build !dot && !spot && !panel

package privacy

import (
	"log/slog"
	"sync"
	"time"
)

// The 1st gen Show 5 (checkers) and the 1st gen Show 8 (crown) have the two mutes of the 2nd gen Show 5
// (platform_athena.go): the button's latch, with the red light, and Home Assistant's and the screen's
// software mute beside it. What differs is the button. Amazon's gating driver lets a set latch go on any
// press, but sets it only on a press of half a second or more, so a tap with the latch open is the daemon's:
//
//   - With the microphones live it sets the latch, as before.
//   - Over a software mute alone it lifts that mute: somebody who presses the button of a muted Show wants it
//     to listen.
//
// A press that lets the latch go lifts a software mute under it, as on the 2nd gen. The driver reports the
// key but not the latch, so a release is noticed by whatever reads the latch next, which every press does.
type gatingMute struct{}

// gate is what the reads of the latch add up to. mu also covers every move of the software mute here.
var gate struct {
	mu       sync.Mutex
	on       bool // the latch, as last read
	released bool // the button let the latch go, and nothing has muted since
	under    bool // that release lifted a software mute too
	reset    bool // the latch has been on, or was tried, since MicsReset last said so
	cover    bool // the software mute only stands in until the latch is on (seed, PutBack)
}

// gatingLatch reads the latch, and gatingSet sets it. Tests stand in for them.
var (
	gatingLatch = func() (bool, error) { return reads(state, "1") }
	gatingSet   = func() error { return platform{}.Set(true) }
)

// look reads the latch and takes its moves into account. Held with gate.mu.
func (gatingMute) look() (latched bool, err error) {
	latched, err = gatingLatch()
	if err != nil {
		return false, err
	}
	switch {
	case latched:
		gate.on, gate.released, gate.reset = true, false, true
		if gate.cover {
			gate.cover = false
			softwareCut.Store(false)
		}
	case gate.on:
		gate.on, gate.released, gate.under = false, true, softwareCut.Swap(false)
		if gate.under {
			latchLifted.Store(true)
			slog.Info("privacy: the mute button lifted the software mute with the latch")
		}
	}
	return latched, nil
}

// cut puts the software mute on. Held with gate.mu.
func (gatingMute) cut() {
	gate.released, gate.cover = false, false
	latchLifted.Store(false)
	softwareCut.Store(true)
}

// seed puts the saved mute in force before capture opens. Which of the two mutes it was is not known here,
// so it gives way to the latch, and the mute feature then puts a saved software mute on for itself.
func (gatingMute) seed(muted bool) {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	gate.cover = muted
	softwareCut.Store(muted)
}

// Get is muted when either mute is on, so a latch that can't be read only matters without a software mute.
func (m gatingMute) Get() (bool, error) {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	latched, err := m.look()
	if softwareCut.Load() {
		return true, nil
	}
	return latched, err
}

// Latched reads the button's latch alone.
func (m gatingMute) Latched() (bool, error) {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	return m.look()
}

// Set is Home Assistant's and the screen's: the software mute. The latch is the button's to let go.
func (m gatingMute) Set(muted bool) error {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	latched, err := m.look() // first, so that a release from before this mute doesn't lift it
	if muted {
		if err != nil {
			gate.on = false
		}
		m.cut()
		return nil
	}
	if err != nil {
		return err
	}
	if latched {
		return ErrButtonOnly
	}
	gate.cover = false
	softwareCut.Store(false)
	return nil
}

// PutBack mutes again after a press that was meant for something else let the latch go, until SetLatch has
// the latch on. A software mute that was under it stays.
func (m gatingMute) PutBack() error {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	under := gate.under
	m.cut()
	gate.cover = !under
	return nil
}

// SetLatch sets the button's latch from software. Every one of these Shows can. The driver switches the
// microphones off before it tries, so they need reopening even if the latch doesn't set.
func (m gatingMute) SetLatch() (bool, error) {
	gate.mu.Lock()
	gate.reset = true
	gate.mu.Unlock()
	if err := gatingSet(); err != nil {
		return true, err
	}
	_, err := m.Latched()
	return true, err
}

// Toggle is a press the driver left to the daemon (HardwareActs). A latch that won't set, or can't be read,
// leaves the microphones cut in software, so a press to mute always mutes.
func (m gatingMute) Toggle() (bool, error) {
	is, err := m.Get()
	if !is {
		if err == nil {
			_, err = m.SetLatch()
		}
		if err != nil {
			slog.Error("privacy: the mute latch did not set; cutting the microphones in software", "err", err)
			return true, m.Set(true)
		}
		return true, nil
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if latched, err := m.look(); err != nil || latched {
		return true, err // the driver has set it, on a press of half a second or more
	}
	if softwareCut.Swap(false) {
		latchLifted.Store(true)
		slog.Info("privacy: the mute button lifted the software mute")
	}
	return false, nil
}

// HardwareActs is whether the press let the latch go. Over a software mute alone it did nothing.
func (gatingMute) HardwareActs(wasMuted bool) bool {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	return wasMuted && (gate.on || gate.released)
}

// MicsReset is whether the latch has been on, or was tried, since the last time this said so: it takes the
// microphone chip down, and the software mute doesn't.
func (gatingMute) MicsReset() bool {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	was := gate.reset
	gate.reset = false
	return was
}

func (gatingMute) Lag() time.Duration   { return toggleLag }
func (gatingMute) Saved() bool          { return softwareCut.Load() }
func (gatingMute) SoftwareMuted() bool  { return softwareCut.Load() }
func (gatingMute) LiftedByButton() bool { return latchLifted.Swap(false) }
func (gatingMute) heldByTheDaemon()     {}
