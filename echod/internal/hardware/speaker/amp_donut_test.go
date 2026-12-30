//go:build dot && donut

package speaker

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// fakeAmp is the TAS2770's page and PWR_CTL, with every write in order. held is a register that doesn't
// take a write.
type fakeAmp struct {
	page, ctl uint8
	// other is what register 0x02 holds on another page.
	other  uint8
	writes []uint8
	held   bool
	fail   error

	// steps counts reads and writes; at moveAt, where set, the driver moves the amplifier to page 2.
	steps, moveAt int
}

// step is one access of the bus, before which the driver may have moved the page.
func (f *fakeAmp) step() {
	if f.steps++; f.steps == f.moveAt {
		f.page = 2
	}
}

func (f *fakeAmp) ReadRegShared(reg uint8) (uint8, error) {
	f.step()
	if reg == ampPage {
		return f.page, f.fail
	}
	if f.page != 0 {
		return f.other, f.fail
	}
	return f.ctl, f.fail
}

func (f *fakeAmp) WriteReg(reg, val uint8) error {
	f.step()
	f.writes = append(f.writes, val)
	if reg == ampPwrCtl && f.page != 0 {
		f.other = val // taken, and read back the same, on the wrong page
	} else if reg == ampPwrCtl && !f.held {
		f.ctl = val
	}
	return f.fail
}

// Both ways go through mute, and the driver's bits (0x0c as read on a unit) stay.
func TestTheDot3AmplifierSleepsAndWakesThroughMute(t *testing.T) {
	f := &fakeAmp{ctl: 0x0c}
	if _, err := ampSetMode(f, false); err != nil || !slices.Equal(f.writes, []uint8{0x0d, 0x0e}) {
		t.Fatalf("sleep wrote %#x, %v", f.writes, err)
	}
	f.writes = nil
	if _, err := ampSetMode(f, false); err != nil || len(f.writes) != 0 {
		t.Errorf("a second sleep wrote %#x, %v", f.writes, err)
	}
	if _, err := ampSetMode(f, true); err != nil || !slices.Equal(f.writes, []uint8{0x0d, 0x0c}) {
		t.Errorf("wake wrote %#x, %v", f.writes, err)
	}
	f.writes = nil
	if _, err := ampSetMode(f, true); err != nil || len(f.writes) != 0 {
		t.Errorf("a wake while active wrote %#x, %v", f.writes, err)
	}
	// Left in mute by a change that failed halfway: the wake still makes it active.
	f.ctl = 0x0d
	if _, err := ampSetMode(f, true); err != nil || f.ctl != 0x0c {
		t.Errorf("a wake from mute left %#02x, %v", f.ctl, err)
	}
}

func TestADot3AmplifierThatDoesNotFollowFails(t *testing.T) {
	if _, err := ampSetMode(&fakeAmp{ctl: 0x0e, held: true}, true); err == nil {
		t.Error("a write that didn't stay counts as made")
	}
	if _, err := ampSetMode(&fakeAmp{ctl: 0x0e, fail: errors.New("no bus")}, true); err == nil {
		t.Error("a bus error counts as made")
	}
	f := &fakeAmp{page: 2, ctl: 0x0e}
	if _, err := ampSetMode(f, true); err == nil || len(f.writes) != 0 {
		t.Errorf("off page 0: wrote %#x, %v", f.writes, err)
	}
}

// The driver moving the page before any one step is never taken for a change made: the change fails, or
// the amplifier did reach the mode asked for before the page moved.
func TestADot3AmplifierMovedOffItsPageFails(t *testing.T) {
	for _, play := range []bool{true, false} {
		want, from := uint8(0x0e), uint8(0x0c)
		if play {
			want, from = from, want
		}
		count := &fakeAmp{ctl: from}
		if _, err := ampSetMode(count, play); err != nil {
			t.Fatal(err)
		}
		for at := 1; at <= count.steps; at++ {
			// The other page holds the very value asked for, so only its page tells.
			f := &fakeAmp{ctl: from, other: want, moveAt: at}
			wrote, err := ampSetMode(f, play)
			if err == nil {
				t.Errorf("play %v, moved before step %d: counts as made, PWR_CTL %#02x", play, at, f.ctl)
			}
			if wrote != (len(f.writes) > 0) {
				t.Errorf("play %v, moved before step %d: wrote %v, writes %#x", play, at, wrote, f.writes)
			}
		}
	}
}

// An amplifier that can't be reached costs the sounds nothing, and is soon left alone.
func TestADot3AmplifierOutOfReachIsLeftAwake(t *testing.T) {
	calls := 0
	a := &tas2770{change: func(bool) (bool, error) { calls++; return false, errors.New("no bus") }}
	for range 10 {
		_ = a.set(false)
		if err := a.set(true); err != nil {
			t.Fatalf("a sound is held for an amplifier never put to sleep: %v", err)
		}
	}
	if calls > 2*ampSleepTries {
		t.Errorf("%d tries", calls)
	}
	if err := a.set(false); err != nil {
		t.Errorf("still fails after giving up: %v", err)
	}
}

// One that was written may be off: its wake is tried until it is made, also after the sleeps are given up.
func TestADot3AmplifierHalfAsleepIsWoken(t *testing.T) {
	bad := errors.New("the driver moved it")
	err := bad
	calls := 0
	a := &tas2770{change: func(bool) (bool, error) { calls++; return true, err }}
	for range ampSleepTries {
		if a.set(false) == nil {
			t.Fatal("a sleep that failed counts as made")
		}
	}
	for range 5 {
		if a.set(true) == nil {
			t.Fatal("a wake that failed counts as made")
		}
	}
	err = nil
	if e := a.set(true); e != nil {
		t.Fatal(e)
	}
	before := calls
	if a.set(false) != nil || a.set(true) != nil || calls != before {
		t.Error("tried again after it was given up and awake")
	}
}

// A sleep that works starts the count again.
func TestADot3AmplifierForgivesAFailedSleep(t *testing.T) {
	var err error
	calls := 0
	a := &tas2770{change: func(bool) (bool, error) { calls++; return err == nil, err }}
	for range 5 {
		err = errors.New("busy")
		for range ampSleepTries - 1 {
			_ = a.set(false)
		}
		err = nil
		before := calls
		if a.set(false) != nil || calls != before+1 {
			t.Fatal("given up too soon")
		}
	}
}

func TestTheDot3GateFindsItsAmplifier(t *testing.T) {
	was := tas2770Glob
	t.Cleanup(func() { tas2770Glob = was })
	dir := t.TempDir()
	tas2770Glob = filepath.Join(dir, "[0-9]*-*")
	if donutIdleGate() != nil {
		t.Error("a gate with no amplifier (the Echo Input)")
	}
	add := func(name string) {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	add("2-0044")
	g := donutIdleGate()
	if g == nil || g.state == nil {
		t.Fatalf("gate %+v", g)
	}
	add("1-0045")
	if donutIdleGate() != nil {
		t.Error("a gate with two amplifiers to choose from")
	}
}
