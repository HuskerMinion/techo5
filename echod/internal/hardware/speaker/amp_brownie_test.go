//go:build dot && cannoli && brownie

package speaker

import (
	"reflect"
	"testing"
)

// fakeAmp is the amplifier's registers as the tests see them: the page and the book it is on, and on
// page 0 of book 0 what was written to DEVICE_CTRL_2, in order, with POWER_STATE following the state
// asked for unless stuck. The book is read and written on page 0 alone, and a write to the state's
// register on another page goes nowhere, as on the chip.
type fakeAmp struct {
	page, book uint8
	regs       map[uint8]uint8
	writes     []uint8
	stuck      bool
}

func (f *fakeAmp) ReadReg(reg uint8) (uint8, error) {
	switch {
	case reg == ampPage:
		return f.page, nil
	case f.page != 0:
		return 0, nil
	case reg == ampBook:
		return f.book, nil
	case f.book != 0:
		return 0, nil
	}
	return f.regs[reg], nil
}

func (f *fakeAmp) WriteReg(reg, val uint8) error {
	switch {
	case reg == ampPage:
		f.page = val
	case f.page != 0:
	case reg == ampBook:
		f.book = val
	case f.book != 0:
	default:
		f.regs[reg] = val
		if reg == ampCtrl2 {
			f.writes = append(f.writes, val)
			if !f.stuck {
				f.regs[ampPowerState] = val & ampStateMask
			}
		}
	}
	return nil
}

// Both ways go through Hi-Z, the register's other bits are kept, and an amplifier already where it is
// asked to be is not touched.
func TestAmpSetState(t *testing.T) {
	a := &fakeAmp{regs: map[uint8]uint8{ampCtrl2: 0x08 | ampPlay, ampPowerState: ampPlay}}
	if err := ampSetState(a, true); err != nil || len(a.writes) != 0 {
		t.Errorf("a playing amplifier asked to play: err %v, writes %#v", err, a.writes)
	}
	if err := ampSetState(a, false); err != nil {
		t.Fatal(err)
	}
	if want := []uint8{0x08 | ampHiZ, 0x08 | ampDeepSleep}; !reflect.DeepEqual(a.writes, want) {
		t.Errorf("to sleep: wrote %#v, want %#v", a.writes, want)
	}
	a.writes = nil
	if err := ampSetState(a, false); err != nil || len(a.writes) != 0 {
		t.Errorf("a sleeping amplifier asked to sleep: err %v, writes %#v", err, a.writes)
	}
	if err := ampSetState(a, true); err != nil {
		t.Fatal(err)
	}
	if want := []uint8{0x08 | ampHiZ, 0x08 | ampPlay}; !reflect.DeepEqual(a.writes, want) {
		t.Errorf("to play: wrote %#v, want %#v", a.writes, want)
	}
}

// The driver leaves the amplifier on the volume's page: the state is written on its own, and the
// driver's page is put back, also after a wake that failed. An amplifier that never reports Play is an
// error, so the gate tries the wake again (ampWake).
func TestAmpSetStateOnTheDriversPage(t *testing.T) {
	a := &fakeAmp{page: 0x2a, book: 0x8c, regs: map[uint8]uint8{ampCtrl2: ampPlay, ampPowerState: ampPlay}}
	if err := ampSetState(a, false); err != nil {
		t.Fatal(err)
	}
	if want := []uint8{ampHiZ, ampDeepSleep}; !reflect.DeepEqual(a.writes, want) {
		t.Errorf("to sleep: wrote %#v, want %#v", a.writes, want)
	}
	if a.page != 0x2a || a.book != 0x8c {
		t.Errorf("left on book %#02x page %#02x", a.book, a.page)
	}
	a.stuck = true
	if err := ampSetState(a, true); err == nil {
		t.Error("an amplifier that stayed asleep counted as playing")
	}
	if a.page != 0x2a || a.book != 0x8c {
		t.Errorf("after a wake that failed: left on book %#02x page %#02x", a.book, a.page)
	}
}

// The board's gate is the state alone: nothing for the mixer either way.
func TestBrownieIdleGate(t *testing.T) {
	if idleGate == nil || idleGate.state == nil {
		t.Fatal("no idle gate")
	}
	if seq := idleGate.sleep(); len(seq) != 0 {
		t.Errorf("sleep writes the mixer: %+v", seq)
	}
	if on, unmute := idleGate.wake(true); len(on) != 0 || len(unmute) != 0 {
		t.Errorf("wake writes the mixer: on %+v, unmute %+v", on, unmute)
	}
}
