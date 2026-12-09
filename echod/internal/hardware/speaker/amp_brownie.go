//go:build dot && cannoli && brownie

package speaker

import (
	"errors"
	"fmt"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/i2c"
)

// The Echo Dot 4th gen's amplifier while nothing plays. The write loop keeps the stream running on
// silence (idle.go), and Amazon's TAS5805M driver holds the amplifier in Play for as long as the stream
// runs: read on one unit (2026-12-05), DEVICE_CTRL_2 and POWER_STATE both 3 with the room silent. The
// card has no control that sleeps it (its TAS5805m controls are the volume, a reset, the fault status
// and a forced unmute), so the idle gate writes the amplifier's own state over I2C, behind the driver:
// Deep Sleep, where the datasheet (SLASEH5D, Electrical Characteristics, PVDD 13.5 V) has the supply
// at 120 µA against 16.5 to 32.5 mA in Play with no signal, and Play again before the next sound. The
// stream the echo canceller reads back on UL9 (mic/device_brownie.go) is taken before the amplifier,
// so the reference is there either way.
//
// The state is changed through Hi-Z both ways, as the datasheet's sequence does (7.4.5 Device State
// Control). The driver writes the same register when a stream starts, so a stream opened again wakes
// the amplifier by itself, and the gate counts it awake at the same moment (Player.amp).
//
// Tried by hand on that unit, a line spoken through the speaker and recorded on its own microphones
// (2026-12-05): awake the microphones had it at -42 dBFS over a room at -71; in Deep Sleep they stayed
// at the room's level while the reference played, and the driver did not wake the amplifier; back in
// Play (POWER_STATE said so at the first read) the line was at -42 again, so the volume and the rest of
// what the driver set survive the sleep. No fault either way.
const (
	ampBus  = 0
	ampAddr = 0x2c

	ampPage = 0x00
	ampBook = 0x7f
	// ampCtrl2 is DEVICE_CTRL_2: CTRL_STATE in bits 1-0, MUTE in bit 3, DIS_DSP in bit 4.
	ampCtrl2 = 0x03
	// ampPowerState is POWER_STATE, read only: the state the amplifier is in, numbered as CTRL_STATE.
	ampPowerState = 0x68

	ampStateMask = 0x03
	ampDeepSleep = 0x00
	ampHiZ       = 0x02
	ampPlay      = 0x03

	// ampHiZPause is how long the amplifier sits in Hi-Z on the way: the datasheet asks for 5 ms in
	// Hi-Z before Play at start-up and 6 ms after it before the supplies go at shutdown.
	ampHiZPause = 10 * time.Millisecond
	// ampPlayWait is how long POWER_STATE is given to read Play after it was asked for; ampPoll is
	// how often it is read.
	ampPlayWait = 200 * time.Millisecond
	ampPoll     = 2 * time.Millisecond
)

// ampRegs is the amplifier's registers: lib/i2c's Bus, or the tests' own.
type ampRegs interface {
	ReadReg(reg uint8) (uint8, error)
	WriteReg(reg, val uint8) error
}

// tas5805m is the idle gate's state (idleGate): Deep Sleep, or Play again.
type tas5805m struct{}

func (tas5805m) set(play bool) error {
	b, err := i2c.Open(ampBus, ampAddr, true)
	if err != nil {
		return err
	}
	defer b.Close()
	return ampSetState(b, play)
}

// ampSetState moves the amplifier to Deep Sleep or to Play, and for Play waits until it says it is
// there, so the sound held for it (idleAmp.step) is let out into an amplifier that plays. One already
// in the state asked for is left alone: a wake at start finds it playing, and going through Hi-Z would
// be a gap for nothing.
func ampSetState(b ampRegs, play bool) error {
	// The state is on page 0 of book 0, and the driver leaves the amplifier on the page of its last
	// write: the volume's after a start (book 0x8c, page 0x2a, read on one unit). So that page is noted,
	// and put back after. The driver names its page before each write of its own (a start, the Speaker
	// gain, a read of the faults, an unmute), but nothing stops one falling between this page select
	// and this write: either side's write can then land on the wrong page, and the bus says nothing.
	// That is not prevented here, only caught afterward (ampWritten): the page and the book are read
	// back after every write of the state and DEVICE_CTRL_2 with them, and a change that finds them
	// moved fails, so the gate counts the sleep or the wake as not made (ampSleep, ampWake). A page the
	// driver moved is its own then, and is not put back over it. A driver write that comes and goes
	// between two reads back, leaving page 0 and the state as they were, is not seen at all.
	page, err := b.ReadReg(ampPage)
	if err != nil {
		return err
	}
	if page != 0 {
		if err := b.WriteReg(ampPage, 0); err != nil {
			return err
		}
	}
	book, err := b.ReadReg(ampBook)
	if err != nil {
		return err
	}
	if book != 0 {
		if err := b.WriteReg(ampBook, 0); err != nil {
			return err
		}
	}
	err = ampWriteState(b, play)
	if errors.Is(err, errAmpMoved) {
		return err
	}
	if book != 0 {
		err = errors.Join(err, b.WriteReg(ampBook, book))
	}
	if page != 0 {
		err = errors.Join(err, b.WriteReg(ampPage, page))
	}
	return err
}

// ampWriteState is ampSetState with the amplifier on the state's page.
func ampWriteState(b ampRegs, play bool) error {
	ctrl, err := b.ReadReg(ampCtrl2)
	if err != nil {
		return err
	}
	want := uint8(ampDeepSleep)
	if play {
		want = ampPlay
	}
	if ctrl&ampStateMask == want {
		// Only the state's page says so: the same bits read on a page the driver moved to are not it.
		return ampOnStatePage(b)
	}
	rest := ctrl &^ ampStateMask
	if err := ampWrite(b, rest|ampHiZ); err != nil {
		return err
	}
	time.Sleep(ampHiZPause)
	if err := ampWrite(b, rest|want); err != nil {
		return err
	}
	if !play {
		return nil
	}
	for waited := time.Duration(0); ; waited += ampPoll {
		s, err := b.ReadReg(ampPowerState)
		if err == nil && s == ampPlay {
			// POWER_STATE is page 0's too: a Play read on another page is not the amplifier's.
			return ampOnStatePage(b)
		}
		if waited >= ampPlayWait {
			if moved := ampOnStatePage(b); moved != nil {
				return moved
			}
			return fmt.Errorf("the amplifier did not come back to Play: POWER_STATE reads %#02x (%v)", s, err)
		}
		time.Sleep(ampPoll)
	}
}

// errAmpMoved is the amplifier found off page 0 of book 0 after a write of its state: the driver wrote
// in between, and the state's write may have gone to the driver's page, or the driver's to page 0.
var errAmpMoved = errors.New("the driver moved the amplifier's page while its state was written")

// ampWrite writes val to DEVICE_CTRL_2 and reads it back (ampWritten).
func ampWrite(b ampRegs, val uint8) error {
	if err := b.WriteReg(ampCtrl2, val); err != nil {
		return err
	}
	return ampWritten(b, val)
}

// ampWritten is whether a write of val to DEVICE_CTRL_2 stayed where it was meant to: the amplifier
// still on page 0 of book 0, and the register reading val. Either one off is a driver write that fell
// in between (ampSetState).
func ampWritten(b ampRegs, val uint8) error {
	if err := ampOnStatePage(b); err != nil {
		return err
	}
	got, err := b.ReadReg(ampCtrl2)
	if err != nil {
		return err
	}
	if got != val {
		return fmt.Errorf("DEVICE_CTRL_2 reads %#02x after %#02x was written: the driver wrote it in between", got, val)
	}
	return nil
}

// ampOnStatePage is nil where the amplifier is on page 0 of book 0, errAmpMoved where it is not. The
// book is read on page 0 alone, where its register is.
func ampOnStatePage(b ampRegs) error {
	page, err := b.ReadReg(ampPage)
	if err != nil {
		return err
	}
	if page != 0 {
		return fmt.Errorf("%w: on page %#02x", errAmpMoved, page)
	}
	book, err := b.ReadReg(ampBook)
	if err != nil {
		return err
	}
	if book != 0 {
		return fmt.Errorf("%w: on book %#02x", errAmpMoved, book)
	}
	return nil
}
