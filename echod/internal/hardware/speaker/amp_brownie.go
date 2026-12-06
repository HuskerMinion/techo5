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
	// gain, a read of the faults), so one of those falling in here costs this change, which then says
	// so, and not the driver's.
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
		return nil
	}
	rest := ctrl &^ ampStateMask
	if err := b.WriteReg(ampCtrl2, rest|ampHiZ); err != nil {
		return err
	}
	time.Sleep(ampHiZPause)
	if err := b.WriteReg(ampCtrl2, rest|want); err != nil {
		return err
	}
	if !play {
		return nil
	}
	for waited := time.Duration(0); ; waited += ampPoll {
		s, err := b.ReadReg(ampPowerState)
		if err == nil && s == ampPlay {
			return nil
		}
		if waited >= ampPlayWait {
			return fmt.Errorf("the amplifier did not come back to Play: POWER_STATE reads %#02x (%v)", s, err)
		}
		time.Sleep(ampPoll)
	}
}
