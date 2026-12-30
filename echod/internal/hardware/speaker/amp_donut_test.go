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
	writes    []uint8
	held      bool
	fail      error
}

func (f *fakeAmp) ReadRegShared(reg uint8) (uint8, error) {
	if reg == ampPage {
		return f.page, f.fail
	}
	return f.ctl, f.fail
}

func (f *fakeAmp) WriteReg(reg, val uint8) error {
	f.writes = append(f.writes, val)
	if reg == ampPwrCtl && !f.held {
		f.ctl = val
	}
	return f.fail
}

// Both ways go through mute, and the driver's bits (0x0c as read on a unit) stay.
func TestTheDot3AmplifierSleepsAndWakesThroughMute(t *testing.T) {
	f := &fakeAmp{ctl: 0x0c}
	if err := ampSetMode(f, false); err != nil || !slices.Equal(f.writes, []uint8{0x0d, 0x0e}) {
		t.Fatalf("sleep wrote %#x, %v", f.writes, err)
	}
	f.writes = nil
	if err := ampSetMode(f, false); err != nil || len(f.writes) != 0 {
		t.Errorf("a second sleep wrote %#x, %v", f.writes, err)
	}
	if err := ampSetMode(f, true); err != nil || !slices.Equal(f.writes, []uint8{0x0d, 0x0c}) {
		t.Errorf("wake wrote %#x, %v", f.writes, err)
	}
	f.writes = nil
	if err := ampSetMode(f, true); err != nil || len(f.writes) != 0 {
		t.Errorf("a wake while active wrote %#x, %v", f.writes, err)
	}
	// Left in mute by a change that failed halfway: the wake still makes it active.
	f.ctl = 0x0d
	if err := ampSetMode(f, true); err != nil || f.ctl != 0x0c {
		t.Errorf("a wake from mute left %#02x, %v", f.ctl, err)
	}
}

func TestADot3AmplifierThatDoesNotFollowFails(t *testing.T) {
	if err := ampSetMode(&fakeAmp{ctl: 0x0e, held: true}, true); err == nil {
		t.Error("a write that didn't stay counts as made")
	}
	if err := ampSetMode(&fakeAmp{ctl: 0x0e, fail: errors.New("no bus")}, true); err == nil {
		t.Error("a bus error counts as made")
	}
	f := &fakeAmp{page: 2, ctl: 0x0e}
	if err := ampSetMode(f, true); err == nil || len(f.writes) != 0 {
		t.Errorf("off page 0: wrote %#x, %v", f.writes, err)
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
	if g == nil || g.state != (tas2770{bus: 2, addr: 0x44}) {
		t.Fatalf("gate %+v", g)
	}
	add("1-0045")
	if donutIdleGate() != nil {
		t.Error("a gate with two amplifiers to choose from")
	}
}
