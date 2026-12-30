//go:build dot && donut

package speaker

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/i2c"
)

// The Echo Dot 3's amplifier while nothing plays. The write loop keeps the stream running on silence
// (idle.go), and the kernel's TAS2770 driver keeps the amplifier on for as long as the stream runs: read
// on a 2018 Dot 3 (2026-12-30), PWR_CTL was 0x0c with the room silent, its mode bits Active. That is a
// hiss heard close by (techo5-dot#238). The card has no control that switches the amplifier off, so the
// idle gate writes its mode over I2C, behind the driver: software shutdown, which keeps its registers,
// and active again before the next sound. The echo canceller's reference is taken before the amplifier.
//
// Both ways go through the amplifier's own mute, so it is switched with nothing playing through it.
const (
	// ampPage is the page select, on every page; PWR_CTL is on page 0.
	ampPage = 0x00
	// ampPwrCtl is PWR_CTL: the mode in bits 1-0. The rest is the driver's and is kept.
	ampPwrCtl = 0x02

	ampModeMask     = 0x03
	ampModeActive   = 0x00
	ampModeMute     = 0x01
	ampModeShutdown = 0x02

	// ampModePause is how long the amplifier is given in mute on the way, and after it is made active
	// before the sound held for it is let out.
	ampModePause = 10 * time.Millisecond

	// ampSleepTries is how many sleeps in a row may fail before the amplifier is left awake for good.
	ampSleepTries = 3
)

// ampRegs is the amplifier's registers: lib/i2c's Bus, or the tests' own.
type ampRegs interface {
	ReadRegShared(reg uint8) (uint8, error)
	WriteReg(reg, val uint8) error
}

// tas2770Glob matches the amplifier its driver holds, named bus-address. It is looked up and not written
// down, because only the 2018 board's place (2-0044) was read off a unit. The Echo Input has none.
var tas2770Glob = "/sys/bus/i2c/drivers/tas2770/[0-9]*-*"

// donutIdleGate is the gate for the board's TAS2770, nil where there isn't exactly one.
func donutIdleGate() *ampGate {
	if layout.Cupcake() {
		return nil
	}
	found, _ := filepath.Glob(tas2770Glob)
	if len(found) != 1 {
		return nil
	}
	busName, addrName, _ := strings.Cut(filepath.Base(found[0]), "-")
	bus, err := strconv.Atoi(busName)
	if err != nil {
		return nil
	}
	addr, err := strconv.ParseUint(addrName, 16, 7)
	if err != nil {
		return nil
	}
	return &ampGate{state: &tas2770{change: func(play bool) (bool, error) {
		b, err := i2c.Open(bus, uint8(addr), true)
		if err != nil {
			return false, err
		}
		defer b.Close()
		return ampSetMode(b, play)
	}}}
}

// tas2770 is the idle gate's state (idleGate): software shutdown, or active again.
//
// It is not known that every Dot 3 lets the amplifier be reached this way: it was read and heard on a 2018
// one only. So a failure that wrote nothing costs nothing. The amplifier is then as the driver has it, awake,
// and the next sound isn't held for a wake that can't be made; and after ampSleepTries sleeps in a row have
// failed no more are tried, or each sound would write the failure to the log again.
type tas2770 struct {
	// change puts the amplifier in the mode asked for, and says whether it wrote anything (ampSetMode).
	change func(play bool) (wrote bool, err error)

	mu sync.Mutex
	// moved is whether the amplifier was written and has not been made active since: it may be off.
	moved bool
	// failed is how many sleeps in a row have failed.
	failed int
}

func (t *tas2770) set(play bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.failed >= ampSleepTries && !(play && t.moved) {
		return nil
	}
	wrote, err := t.change(play)
	t.moved = t.moved || wrote
	switch {
	case play && err == nil:
		t.moved = false
	case play && !t.moved:
		return nil // never put to sleep: it plays as the driver has it
	case !play && err == nil:
		t.failed = 0
	case !play:
		if t.failed++; t.failed == ampSleepTries {
			slog.Warn("speaker: the amplifier stays awake while nothing plays: it could not be put to sleep", "tries", t.failed, "err", err)
		}
	}
	return err
}

// ampSetMode shuts the amplifier down or makes it active, and leaves one already there alone. It says
// whether it wrote anything.
//
// The driver may write the amplifier at the same time, and may move it to another page between any two
// steps here. That is not prevented, only caught: the page is read again after each read of PWR_CTL, before
// each write and after it, and each write is read back. A change that finds either one off fails, and the
// gate then runs the whole wake for the next sound (ampSleep, ampWake). Off page 0 the amplifier is the
// driver's at that moment, and nothing is written.
func ampSetMode(b ampRegs, play bool) (wrote bool, err error) {
	if err := ampOnPage0(b); err != nil {
		return false, err
	}
	ctl, err := b.ReadRegShared(ampPwrCtl)
	if err != nil {
		return false, err
	}
	if err := ampOnPage0(b); err != nil {
		return false, err // ctl may be another page's
	}
	want := uint8(ampModeShutdown)
	if play {
		want = ampModeActive
	}
	if ctl&ampModeMask == want {
		return false, nil
	}
	rest := ctl &^ ampModeMask
	for _, mode := range []uint8{ampModeMute, want} {
		if err := ampOnPage0(b); err != nil {
			return wrote, err
		}
		wrote = true // also where the write fails: it may have arrived
		if err := b.WriteReg(ampPwrCtl, rest|mode); err != nil {
			return wrote, err
		}
		got, err := b.ReadRegShared(ampPwrCtl)
		if err != nil {
			return wrote, err
		}
		if err := ampOnPage0(b); err != nil {
			return wrote, err
		}
		if got != rest|mode {
			return wrote, fmt.Errorf("PWR_CTL reads %#02x after %#02x was written", got, rest|mode)
		}
		time.Sleep(ampModePause)
	}
	return wrote, nil
}

// ampOnPage0 is nil where the amplifier is on page 0, PWR_CTL's.
func ampOnPage0(b ampRegs) error {
	page, err := b.ReadRegShared(ampPage)
	if err != nil {
		return err
	}
	if page != 0 {
		return fmt.Errorf("the amplifier is on page %#02x", page)
	}
	return nil
}
