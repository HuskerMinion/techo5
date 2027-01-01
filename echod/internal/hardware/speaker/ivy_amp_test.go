//go:build !dot && !spot && !panel

package speaker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// fakeIvyAmp keeps book 0 page 0's registers, as the amplifier does, and everything written.
type fakeIvyAmp struct {
	page, book uint8
	regs       map[uint8]uint8
	log        [][2]uint8
	loudest    uint8 // the lowest volume value seen while playing: lower is louder
	failAt     int   // the write that fails, from 1; 0: none
	fault      uint8
	n, opened  int
	onWrite    func(n int)
	setups     int                  // how often it was put in play
	onRead     func(n int, r uint8) // before a state read, the n-th
	reads      int
}

func (f *fakeIvyAmp) WriteReg(r, v uint8) error {
	f.n++
	if f.onWrite != nil {
		f.onWrite(f.n)
	}
	if f.n == f.failAt {
		return errors.New("no answer")
	}
	if r == ivyRegState && v == ivyPlay && f.page == 0 && f.book == 0 {
		f.setups++
	}
	f.log = append(f.log, [2]uint8{r, v})
	switch {
	case r == ivyRegPage:
		f.page = v
	case f.page != 0:
	case r == ivyRegBook:
		f.book = v
	case f.book != 0:
	default:
		f.regs[r] = v
	}
	if f.regs[ivyRegState] == ivyPlay && f.regs[ivyRegVolume] < f.loudest {
		f.loudest = f.regs[ivyRegVolume]
	}
	return nil
}

func (f *fakeIvyAmp) ReadReg(r uint8) (uint8, error) {
	if r == ivyRegState && f.onRead != nil {
		f.reads++
		f.onRead(f.reads, r)
	}
	switch r {
	case ivyRegReport:
		return f.regs[ivyRegState], nil
	case 0x71:
		return f.fault, nil
	}
	return f.regs[r], nil
}
func (f *fakeIvyAmp) Close() error { return nil }

// A made-up setup with the shape of the real one: another page and book use the same register numbers.
var (
	ivyTestHiZ  = []byte{0, 0, 0x7f, 0, 3, 2}
	ivyTestInit = []byte{0, 0, 0x7f, 0x8c, 0, 0x2a, 0x4c, 9, 3, 1, 0, 0, 0x7f, 0, 0x54, 0x12, 0x4c, 0x46, 3, 3, 0, 0, 0x7f, 0, 0x78, 0x80}
)

func ivyAmpBench(t *testing.T, hiz, setup []byte) *fakeIvyAmp {
	t.Helper()
	h, i, o, s, r, w := ivyAmpHiZPath, ivyAmpInitPath, ivyOpenAmp, ivyAmpSettle, ivyAmpRetry, ivyAmpPoll
	t.Cleanup(func() {
		ivyAmpHiZPath, ivyAmpInitPath, ivyOpenAmp, ivyAmpSettle, ivyAmpRetry, ivyAmpPoll = h, i, o, s, r, w
	})
	d := t.TempDir()
	ivyAmpHiZPath, ivyAmpInitPath, ivyAmpSettle, ivyAmpRetry, ivyAmpPoll = filepath.Join(d, "h"), filepath.Join(d, "i"), 0, 0, 0
	for p, b := range map[string][]byte{ivyAmpHiZPath: hiz, ivyAmpInitPath: setup} {
		if b != nil {
			if err := os.WriteFile(p, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	f := &fakeIvyAmp{regs: map[uint8]uint8{ivyRegState: 0x10, ivyRegVolume: 0x30}, loudest: 0xff}
	ivyOpenAmp = func() (ivyAmpRegs, error) { f.opened++; return f, nil }
	return f
}

func ivyAsleep(t *testing.T, f *fakeIvyAmp) {
	t.Helper()
	if f.regs[ivyRegState] != ivyDeepSleep || f.page != 0 || f.book != 0 {
		t.Errorf("left in state %#x (book %#x page %#x), want deep sleep", f.regs[ivyRegState], f.book, f.page)
	}
	if f.loudest != ivyMuted {
		t.Errorf("played at volume %#x before it failed", f.loudest)
	}
}

func TestIvyAmpSetup(t *testing.T) {
	f := ivyAmpBench(t, ivyTestHiZ, ivyTestInit)
	f.onWrite = func(int) { // muted until the volume is written last
		if f.loudest != ivyMuted {
			t.Error("a write came after the volume was raised")
		}
	}
	if _, err := ivyAmpSetup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.regs[ivyRegState] != ivyPlay || f.regs[ivyRegVolume] != 0x46 || f.regs[0x54] != 0x12 {
		t.Errorf("registers %#x", f.regs)
	}
	want := append(append([]byte{}, ivyTestHiZ...), ivyTestInit...)
	want[len(ivyTestHiZ)+17] = ivyMuted
	want = append(want, ivyRegVolume, 0x46)
	for i, w := range f.log {
		if w[0] != want[2*i] || w[1] != want[2*i+1] {
			t.Fatalf("write %d is %#x, want % x", i, w, want[2*i:2*i+2])
		}
	}
	if 2*len(f.log) != len(want) {
		t.Errorf("%d writes, want %d", len(f.log), len(want)/2)
	}
}

// Whichever write fails, the amplifier ends asleep and has never played.
func TestIvyAmpStopsAtAFailedWrite(t *testing.T) {
	for at := 1; at <= (len(ivyTestHiZ)+len(ivyTestInit))/2+1; at++ {
		f := ivyAmpBench(t, ivyTestHiZ, ivyTestInit)
		f.failAt = at
		if _, err := ivyAmpSetup(context.Background()); err == nil {
			t.Fatalf("write %d failed and nothing was said", at)
		}
		ivyAsleep(t, f)
	}
}

func TestIvyAmpStopsAtAFault(t *testing.T) {
	f := ivyAmpBench(t, ivyTestHiZ, ivyTestInit)
	f.fault = 4
	ivyAmpStart(context.Background())
	ivyAsleep(t, f)
	if f.opened != 2 {
		t.Errorf("tried %d times, want 2", f.opened)
	}
}

func TestIvyAmpStopsWithTheStream(t *testing.T) {
	f := ivyAmpBench(t, ivyTestHiZ, ivyTestInit)
	ctx, cancel := context.WithCancel(context.Background())
	f.onWrite = func(n int) {
		if n == 8 {
			cancel()
		}
	}
	ivyAmpStart(ctx)
	ivyAsleep(t, f)
	if f.opened != 1 {
		t.Errorf("tried %d times, want 1", f.opened)
	}
}

// Without the unit's own tables, or with files that are not them, the amplifier is not touched.
func TestIvyAmpNeedsItsTables(t *testing.T) {
	twice := append([]byte{0x4c, 0x30}, ivyTestInit...)
	for name, c := range map[string][2][]byte{
		"none": {nil, nil}, "no setup": {ivyTestHiZ, nil}, "odd": {ivyTestHiZ, ivyTestInit[1:]}, "empty": {ivyTestHiZ, {}},
		"no volume": {ivyTestHiZ, {0, 0, 3, 3}}, "never plays": {ivyTestHiZ, {0, 0, 0x4c, 0x46}}, "two volumes": {ivyTestHiZ, twice},
		"too long": {ivyTestHiZ, make([]byte, ivyAmpTableMax+2)},
	} {
		f := ivyAmpBench(t, c[0], c[1])
		if _, err := ivyAmpSetup(context.Background()); err == nil {
			t.Errorf("%s: no error", name)
		}
		if f.opened != 0 {
			t.Errorf("%s: the amplifier was opened", name)
		}
	}
}

func (f *fakeIvyAmp) powerOn() {
	f.regs = map[uint8]uint8{ivyRegState: 0x10, ivyRegVolume: 0x30}
}

// An amplifier that is back at its power-on state is set up again, once; one that loses it again is left.
func TestIvyAmpLosesItsSetup(t *testing.T) {
	f := ivyAmpBench(t, ivyTestHiZ, ivyTestInit)
	f.onRead = func(n int, _ uint8) {
		if n == 5 || n == 12 {
			f.powerOn()
		}
	}
	ivyAmpStart(context.Background()) // returns: it does not go on for ever
	if f.setups != 2 {
		t.Errorf("set up %d times, want 2", f.setups)
	}
	if f.regs[ivyRegState] != ivyDeepSleep {
		t.Errorf("left in state %#x, want deep sleep", f.regs[ivyRegState])
	}
}

// An amplifier whose volume alone keeps changing is still in play, so giving up on it has to stop it.
func TestIvyAmpWhoseVolumeKeepsChangingIsPutToSleep(t *testing.T) {
	f := ivyAmpBench(t, ivyTestHiZ, ivyTestInit)
	f.onRead = func(n int, _ uint8) {
		if n == 5 || n == 12 {
			f.regs[ivyRegVolume] = 0x20
		}
	}
	ivyAmpStart(context.Background())
	if f.setups != 2 {
		t.Errorf("set up %d times, want 2", f.setups)
	}
	if f.regs[ivyRegState] != ivyDeepSleep || f.page != 0 || f.book != 0 {
		t.Errorf("left in state %#x (book %#x page %#x), want deep sleep", f.regs[ivyRegState], f.book, f.page)
	}
}

// One that will not go to sleep is not said to be silent.
func TestIvyAmpThatStaysAwakeIsNotCalledSilent(t *testing.T) {
	f := ivyAmpBench(t, ivyTestHiZ, ivyTestInit)
	f.regs[ivyRegState] = ivyPlay
	f.failAt = 4 // the write of deep sleep
	if err := ivyAmpSilence(); err == nil {
		t.Error("an amplifier left awake gave no error")
	}
	if err := ivyAmpSilence(); err != nil {
		t.Errorf("one that went to sleep gave %v", err)
	}
}

// One bad reading is not a lost setup, and a healthy amplifier is only read.
func TestIvyAmpWatchLeavesAHealthyOneAlone(t *testing.T) {
	f := ivyAmpBench(t, ivyTestHiZ, ivyTestInit)
	ctx, cancel := context.WithCancel(context.Background())
	f.onRead = func(n int, _ uint8) {
		switch n {
		case 3:
			f.regs[ivyRegState] = 0
		case 4:
			f.regs[ivyRegState] = ivyPlay
		case 50:
			cancel()
		}
	}
	ivyAmpStart(ctx)
	if want := (len(ivyTestHiZ)+len(ivyTestInit))/2 + 1; f.setups != 1 || f.n != want {
		t.Errorf("%d setups, %d writes, want 1 and %d", f.setups, f.n, want)
	}
}

// A setup louder than the factory firmware's comes down to its level by the analog gain alone, and one that
// is not is left as it is. The numbers are made up but for the level.
func TestIvyAmpLevel(t *testing.T) {
	for name, c := range map[string]struct{ gain, volume, want uint8 }{
		"at the level":            {0x12, 0x46, 0x12},
		"louder":                  {0x02, 0x40, 0x18},
		"quieter":                 {0x14, 0x50, 0x14},
		"other bits are kept":     {0xe2, 0x40, 0xf8},
		"no further than it goes": {0x00, 0x30, 0x1f},
	} {
		// The same register number on another page and in another book is something else.
		in := []byte{0, 1, 0x54, 1, 0, 0, 0x7f, 0x8c, 0x54, 1, 0x7f, 0, 0x54, c.gain, 0x4c, ivyMuted, 3, 3}
		got := append([]byte{}, in...)
		ivyAmpLevelGain(got, c.volume)
		in[13] = c.want
		if string(got) != string(in) {
			t.Errorf("%s: % x, want % x", name, got, in)
		}
	}
}
