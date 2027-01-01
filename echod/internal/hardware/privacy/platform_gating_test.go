//go:build !dot && !spot && !panel

package privacy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// gatingFake is the 1st gen Shows' latch: any press lets it go, and software can set it.
type gatingFake struct {
	latched bool
	readErr error
	setErr  error
	sets    int
}

func newGatingFake(t *testing.T) *gatingFake {
	t.Helper()
	f := &gatingFake{}
	read, set := gatingLatch, gatingSet
	reset := func() {
		gate.on, gate.released, gate.under, gate.reset, gate.cover = false, false, false, false, false
		softwareCut.Store(false)
		latchLifted.Store(false)
	}
	gatingLatch = func() (bool, error) { return f.latched, f.readErr }
	gatingSet = func() error {
		f.sets++
		if f.setErr == nil {
			f.latched = true
		}
		return f.setErr
	}
	reset()
	t.Cleanup(func() { gatingLatch, gatingSet = read, set; reset() })
	return f
}

// tap is a short press as feature/mute takes it: the hardware lets a set latch go as the button goes down,
// and the daemon acts if the hardware did not.
func (f *gatingFake) tap(t *testing.T) (muted bool) {
	t.Helper()
	m := gatingMute{}
	was, err := m.Get()
	if err != nil {
		t.Fatal(err)
	}
	f.latched = false
	if !m.HardwareActs(was) {
		if _, err := m.Toggle(); err != nil {
			t.Fatal(err)
		}
	}
	is, _ := m.Get()
	return is
}

// Home Assistant's mute is the software one: it leaves the latch and its light alone, and can be undone.
func TestGatingSoftwareMuteBothWays(t *testing.T) {
	f := newGatingFake(t)
	m := gatingMute{}
	_ = m.Set(true)
	if is, _ := m.Get(); !is || !SoftwareCut() || !m.Saved() || !m.SoftwareMuted() {
		t.Fatal("muting from Home Assistant left the microphones live")
	}
	if err := m.Set(false); err != nil {
		t.Fatal(err)
	}
	if is, _ := m.Get(); is || SoftwareCut() {
		t.Fatal("unmuting from Home Assistant left the microphones cut")
	}
	if f.sets != 0 || m.LiftedByButton() || m.MicsReset() {
		t.Errorf("latch set %d times, or an unmute from Home Assistant taken for the button's", f.sets)
	}
}

// A tap with the microphones live sets the latch, and the next one lets it go.
func TestGatingTapsMuteInHardware(t *testing.T) {
	f := newGatingFake(t)
	m := gatingMute{}
	if !f.tap(t) || !f.latched || m.Saved() {
		t.Fatalf("latch %v, software mute %v: want the latch alone", f.latched, m.Saved())
	}
	if err := m.Set(false); !errors.Is(err, ErrButtonOnly) {
		t.Fatalf("unmuting the button's mute from Home Assistant: %v, want ErrButtonOnly", err)
	}
	if f.tap(t) || f.sets != 1 {
		t.Fatalf("the second tap did not unmute, or set the latch again (%d times)", f.sets)
	}
	if m.LiftedByButton() {
		t.Error("the button's own mute was reported as one from Home Assistant")
	}
	if !m.MicsReset() || m.MicsReset() {
		t.Error("the latch took the chip down: want that said once")
	}
}

// A tap over Home Assistant's mute alone unmutes, and never sets the latch.
func TestGatingTapOverTheSoftwareMuteUnmutes(t *testing.T) {
	f := newGatingFake(t)
	m := gatingMute{}
	_ = m.Set(true)
	if f.tap(t) || f.sets != 0 {
		t.Fatalf("still muted, or the latch was set (%d times)", f.sets)
	}
	if !m.LiftedByButton() || m.LiftedByButton() {
		t.Error("the lift was not reported once")
	}
	if !f.tap(t) || !f.latched {
		t.Error("the next tap did not mute")
	}
}

// A tap over both unmutes both.
func TestGatingTapOverBothUnmutes(t *testing.T) {
	f := newGatingFake(t)
	m := gatingMute{}
	f.tap(t)
	_ = m.Set(true)
	if err := m.Set(false); !errors.Is(err, ErrButtonOnly) || !SoftwareCut() {
		t.Fatalf("unmuting over the latch: %v, software mute %v; want it refused and left on", err, SoftwareCut())
	}
	if f.tap(t) {
		t.Fatal("the button let the latch go and the microphones stayed cut")
	}
	if !m.LiftedByButton() {
		t.Error("the lift was not reported")
	}
}

// A release nothing has read yet is from before a mute that Home Assistant sets now, and doesn't lift it.
func TestGatingAnOldReleaseDoesNotLiftANewMute(t *testing.T) {
	f := newGatingFake(t)
	m := gatingMute{}
	f.tap(t)
	f.latched = false
	_ = m.Set(true)
	if is, _ := m.Get(); !is {
		t.Fatal("a new mute was lifted by a release from before it")
	}
	if m.HardwareActs(true) {
		t.Error("a press over it would be taken as already done")
	}
}

// The driver sets the latch itself on a press of half a second or more. If it has by the time the tap is
// dealt with, the software mute stays under it.
func TestGatingToggleLeavesALatchTheDriverHasSet(t *testing.T) {
	f := newGatingFake(t)
	m := gatingMute{}
	_ = m.Set(true)
	f.latched = true
	if is, err := m.Toggle(); err != nil || !is || !SoftwareCut() {
		t.Fatalf("Toggle() = %v, %v, software mute %v: want both mutes on", is, err, SoftwareCut())
	}
}

// A press to mute always mutes: in software where the latch won't set.
func TestGatingALatchThatWontSetIsCutInSoftware(t *testing.T) {
	f := newGatingFake(t)
	f.setErr = errors.New("no pulse")
	if !f.tap(t) || !SoftwareCut() {
		t.Fatal("the microphones stayed live after a press to mute")
	}
	if !(gatingMute{}).MicsReset() {
		t.Error("the driver switched the microphones off to try: want them reopened after the unmute")
	}
}

// A press that went to a ring let the latch go. It goes back on, and only a software mute that was under it
// is left beside it.
func TestGatingPutBack(t *testing.T) {
	for _, soft := range []bool{false, true} {
		f := newGatingFake(t)
		m := gatingMute{}
		f.tap(t)
		if soft {
			_ = m.Set(true)
		}
		f.latched = false // the press
		if is, _ := m.Get(); is {
			t.Fatal("the release was not noticed")
		}
		_ = m.PutBack()
		if is, _ := m.Get(); !is {
			t.Fatal("live until the latch is set again")
		}
		_, _ = m.SetLatch()
		if is, _ := m.Get(); !is || SoftwareCut() != soft {
			t.Errorf("software mute %v after it, want %v", SoftwareCut(), soft)
		}
		if m.LiftedByButton() {
			t.Error("a mute that was put back was reported as lifted")
		}
	}
}

// A press to mute mutes in software where the latch can't be read.
func TestGatingAnUnreadableLatchStillMutes(t *testing.T) {
	f := newGatingFake(t)
	f.readErr = errors.New("no state")
	if is, err := (gatingMute{}).Toggle(); !is || err != nil || !SoftwareCut() {
		t.Fatalf("Toggle() = %v, %v, software mute %v", is, err, SoftwareCut())
	}
}

// A release missed while the latch couldn't be read doesn't lift a mute from after it.
func TestGatingAMissedReleaseDoesNotLiftANewMute(t *testing.T) {
	f := newGatingFake(t)
	m := gatingMute{}
	f.tap(t)
	f.latched, f.readErr = false, errors.New("no state")
	_ = m.Set(true)
	f.readErr = nil
	if is, _ := m.Get(); !is {
		t.Fatal("the new mute was lifted")
	}
}

// A latch that can't be read doesn't unmute anything, and a software mute is still said.
func TestGatingAnUnreadableLatchKeepsTheMute(t *testing.T) {
	f := newGatingFake(t)
	m := gatingMute{}
	_ = m.Set(true)
	f.readErr = errors.New("no state")
	if err := m.Set(false); err == nil || !SoftwareCut() {
		t.Fatalf("Set(false) = %v, software mute %v: want an error and the mute kept", err, SoftwareCut())
	}
	if is, err := m.Get(); !is || err != nil {
		t.Errorf("Get() = %v, %v; want muted", is, err)
	}
}

// The saved mute is in force before capture opens, once, and gives way to the latch if that is on: a mute
// made with the button must not come back with one from Home Assistant beside it.
func TestGatingSeed(t *testing.T) {
	defer func(m Mute, s string, seeded bool) { boardMute, state = m, s; latchSeeded.Store(seeded) }(boardMute, state, latchSeeded.Load())
	boardMute = nil
	for _, board := range []string{"checkers", "crown"} {
		f := newGatingFake(t)
		m := gatingMute{}
		onBoard(t, board)

		latchSeeded.Store(false)
		state = filepath.Join(t.TempDir(), "missing")
		Seed(true)
		if SoftwareCut() {
			t.Fatalf("%s without its mute driver was cut, and nothing there could lift it", board)
		}
		state = filepath.Join(t.TempDir(), "state")
		if err := os.WriteFile(state, []byte("0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		Seed(true)
		if is, _ := m.Get(); !is || !SoftwareCut() {
			t.Fatalf("%s: the saved mute was not put in force", board)
		}
		if _, err := m.SetLatch(); err != nil {
			t.Fatal(err)
		}
		if is, _ := m.Get(); !is || SoftwareCut() {
			t.Errorf("%s: want the latch alone once it is on", board)
		}
		f.latched = false
		_, _ = m.Get()
		Seed(true)
		if SoftwareCut() {
			t.Errorf("%s: a second seed undid the button's unmute", board)
		}
	}
}

// A release that something else read first (the screen, the camera's poll) is still the press's doing.
func TestGatingReleaseReadBeforeTheTap(t *testing.T) {
	f := newGatingFake(t)
	m := gatingMute{}
	f.tap(t)
	f.latched = false // the next press, as the button goes down
	_, _ = m.Get()
	if !m.HardwareActs(true) {
		t.Fatal("a release that was read before the tap is not taken as the press's")
	}
}

// A latch the driver set itself, or that was on at the start, took the microphone chip down as well.
func TestGatingLatchSetByTheDriverReopensTheMicrophones(t *testing.T) {
	f := newGatingFake(t)
	m := gatingMute{}
	f.latched = true
	_, _ = m.Get()
	if f.tap(t) {
		t.Fatal("the tap did not unmute")
	}
	if f.sets != 0 || !m.MicsReset() {
		t.Error("the microphones are not reopened after a latch the driver set")
	}
}
