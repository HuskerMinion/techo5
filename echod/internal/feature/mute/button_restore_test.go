package mute

import (
	"errors"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
)

// latchLine is a line whose button latch reads apart from its software mute and can be set again by
// software where the board has the line for it, as the Echo Dot 4th gen's MUTE_SET.
type latchLine struct {
	fakeLine
	soft     bool
	latched  bool
	canSet   bool
	setErr   error
	setCalls int
}

func (l *latchLine) Get() (bool, error)     { return l.latched || l.soft, nil }
func (l *latchLine) Latched() (bool, error) { return l.latched, nil }
func (l *latchLine) SoftwareMuted() bool    { return l.soft }
func (l *latchLine) Set(muted bool) error {
	if !muted && l.latched {
		return privacy.ErrButtonOnly
	}
	l.soft = muted
	return nil
}
func (l *latchLine) SetLatch() (bool, error) {
	l.setCalls++
	if !l.canSet {
		return false, nil
	}
	if l.setErr != nil {
		return true, l.setErr
	}
	l.latched = true
	return true, nil
}

// A Dot muted with the button comes back muted with the button's light after a power cut, which
// takes the latch with it: before, it came back live (2026-12-21, unplugged on the desk).
func TestAButtonMuteIsPutBackInHardwareAfterAPowerCut(t *testing.T) {
	for _, tc := range []struct {
		name         string
		byButton     bool
		latched      bool
		canSet       bool
		setErr       error
		wantCalls    int
		wantLatched  bool
		wantSoftware bool
	}{
		{"button mute, latch lost: set again", true, false, true, nil, 1, true, false},
		{"button mute, latch kept (a reboot): left alone", true, true, true, nil, 0, true, false},
		{"no button mute: nothing set", false, false, true, nil, 0, false, false},
		{"board without the line: as before", true, false, false, nil, 1, false, false},
		{"the line failed: cut in software", true, false, true, errors.New("pulse failed"), 1, false, true},
	} {
		line := &latchLine{latched: tc.latched, canSet: tc.canSet, setErr: tc.setErr}
		var stored, byButton []bool
		m := &Mute{sw: &esphome.Switch{}, line: line, store: func(s bool) { stored = append(stored, s) },
			storeButton: func(b bool) { byButton = append(byButton, b) }}

		m.restoreButtonMute(tc.byButton)

		if line.setCalls != tc.wantCalls {
			t.Errorf("%s: SetLatch called %d times, want %d", tc.name, line.setCalls, tc.wantCalls)
		}
		if line.latched != tc.wantLatched {
			t.Errorf("%s: latched=%v, want %v", tc.name, line.latched, tc.wantLatched)
		}
		if line.soft != tc.wantSoftware {
			t.Errorf("%s: software mute=%v, want %v", tc.name, line.soft, tc.wantSoftware)
		}
		// The software cut that stands in for a latch that would not set is saved, still as the
		// button's: capture seeds the software mute from the saved one when it opens (privacy.Seed,
		// after Restore), which would otherwise lift it.
		if tc.wantSoftware && (len(stored) != 1 || !stored[0] || len(byButton) != 1 || !byButton[0]) {
			t.Errorf("%s: saved %v by-button %v, want [true] [true]", tc.name, stored, byButton)
		}
		if !tc.wantSoftware && (len(stored) != 0 || len(byButton) != 0) {
			t.Errorf("%s: saved %v by-button %v, want nothing saved", tc.name, stored, byButton)
		}
	}
}

// A latch that cannot be read at start is still put back, or cut in software.
type unreadableLine struct{ latchLine }

func (u *unreadableLine) Get() (bool, error)     { return u.soft, errors.New("no gpio-keys") }
func (u *unreadableLine) Latched() (bool, error) { return false, errors.New("no gpio-keys") }

func TestAnUnreadableLatchStillGetsTheButtonMuteBack(t *testing.T) {
	line := &unreadableLine{latchLine{canSet: true, setErr: errors.New("latch did not set")}}
	m := &Mute{sw: &esphome.Switch{}, line: line, store: func(bool) {}, storeButton: func(bool) {}}
	m.restoreButtonMute(true)
	if !line.soft {
		t.Fatal("a button mute with an unreadable latch came back live")
	}
}

// Who muted is saved with the mute: the button's latch, read as the mute is saved.
func TestSaveRemembersAButtonMute(t *testing.T) {
	for _, latched := range []bool{true, false} {
		line := &latchLine{latched: latched}
		var byButton []bool
		m := &Mute{sw: &esphome.Switch{}, line: line, store: func(bool) {}, storeButton: func(b bool) { byButton = append(byButton, b) }}

		m.save(latched)

		if len(byButton) != 1 || byButton[0] != latched {
			t.Errorf("latched=%v: saved by-button %v, want [%v]", latched, byButton, latched)
		}
	}
}

// A line without a readable latch saves nothing about the button.
func TestSaveWithoutALatchLeavesTheButtonAlone(t *testing.T) {
	called := false
	m := &Mute{sw: &esphome.Switch{}, line: &fakeLine{}, store: func(bool) {}, storeButton: func(bool) { called = true }}
	m.save(true)
	if called {
		t.Fatal("a line without a latch saved who muted")
	}
}

// flakyLatchLine reads its latch only until told to fail, as a read that fails while a mute is saved.
type flakyLatchLine struct {
	latchLine
	failRead bool
}

func (f *flakyLatchLine) Latched() (bool, error) {
	if f.failRead {
		return false, errors.New("read failed")
	}
	return f.latched, nil
}

// A button mute whose latch cannot be read while it is saved is still saved as the button's: the line
// read muted with no software mute under it, so the mute is the latch.
func TestAButtonMuteSavedWhileTheLatchCannotBeReadIsTheButtons(t *testing.T) {
	line := &flakyLatchLine{latchLine: latchLine{latched: true}, failRead: true}
	var byButton []bool
	m := &Mute{sw: &esphome.Switch{}, line: line, store: func(bool) {}, storeButton: func(b bool) { byButton = append(byButton, b) }}
	m.save(true)
	if len(byButton) != 1 || !byButton[0] {
		t.Fatalf("saved by-button %v, want [true]", byButton)
	}
}

// A button mute put back in software at a start where the line cannot be read says so on the switch.
func TestTheSwitchShowsAFallbackCutWhenTheLineCannotBeRead(t *testing.T) {
	line := &unreadableLine{latchLine{canSet: true, setErr: errors.New("latch did not set")}}
	m := &Mute{sw: &esphome.Switch{}, line: line, store: func(bool) {}, storeButton: func(bool) {}}
	if !m.restoreButtonMute(true) {
		t.Fatal("restoreButtonMute did not report the software cut")
	}
}
