//go:build !dot && !spot && !panel

package speaker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/i2c"
)

// The Smart Display 7's amplifier, a TI TAS5805M on I2C bus 1 at 0x2d. It powers up in deep sleep and
// plays nothing until it is set up, and it loses the setup with its power. Lenovo's kernel has no driver
// for it: on Android an app of Lenovo's wrote its tables once the I2S clock ran. This does the same at
// every start of the stream, with the volume held at mute until the amplifier reports itself healthy.
//
// The tables are Lenovo's and are never in this source or a release: they come from the unit's own stock
// system_a when TECHO5 is put on it. The Smart Clock's are not a substitute: its amplifier
// drives one speaker from both outputs, 11 dB louder, with another tuning.
//
// Its enable, SoC pin 10, already reads high and is never driven.
const (
	ivyAmpBus  = 1
	ivyAmpAddr = 0x2d

	ivyAmpTableMax = 8192 // bytes; the setup is 3334, and a much longer file is not one

	// Registers of book 0, page 0.
	ivyRegPage   = 0x00
	ivyRegBook   = 0x7f
	ivyRegState  = 0x03
	ivyRegVolume = 0x4c
	ivyRegGain   = 0x54
	ivyRegReport = 0x68

	ivyDeepSleep = 0x00
	ivyHiZ       = 0x02
	ivyPlay      = 0x03
	ivyMuted     = 0xff

	// How far under its loudest the amplifier is set, in half dB: its analog gain and its digital volume
	// together, which both count down from their loudest. The factory firmware's table comes to 40 (20 dB
	// under), and ivyCurve was judged by ear on a display with it. The retail firmware's comes to 27.
	ivyAmpLevel   = 40
	ivyVolumeZero = 0x30 // the volume register's 0 dB
	ivyGainMost   = 0x1f // the gain register's 5 bits: 15.5 dB under
)

// Where things are and how long they take. Tests stand in for all of them.
var (
	ivyAmpHiZPath  = "/store/lenovo/amp_hiz.bin"
	ivyAmpInitPath = "/store/lenovo/amp_init.bin"
	ivyOpenAmp     = func() (ivyAmpRegs, error) { return i2c.Open(ivyAmpBus, ivyAmpAddr, false) }
	ivyAmpSettle   = 500 * time.Millisecond
	ivyAmpRetry    = 2 * time.Second
	ivyAmpPoll     = 10 * time.Second
)

type ivyAmpRegs interface {
	ReadReg(reg uint8) (uint8, error)
	WriteReg(reg, val uint8) error
	Close() error
}

// ivyAmpTables reads the two tables, (register, value) byte pairs in the order they are written. The
// setup is returned with its volume write turned into mute, and the volume it had. A setup that does not
// have exactly one volume write, or does not end in play, is not the one this was written for.
func ivyAmpTables() (hiz, setup []byte, volume uint8, err error) {
	read := func(path string) ([]byte, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if len(b) == 0 || len(b)%2 != 0 || len(b) > ivyAmpTableMax {
			return nil, fmt.Errorf("%s is not a setup table (%d bytes)", path, len(b))
		}
		return b, nil
	}
	if hiz, err = read(ivyAmpHiZPath); err != nil {
		return nil, nil, 0, err
	}
	if setup, err = read(ivyAmpInitPath); err != nil {
		return nil, nil, 0, err
	}
	var page, book, state uint8
	volumes := 0
	for i := 0; i < len(setup); i += 2 {
		reg, val := setup[i], setup[i+1]
		switch {
		case reg == ivyRegPage:
			page = val
		case page != 0:
		case reg == ivyRegBook:
			book = val
		case book != 0:
		case reg == ivyRegVolume:
			volume, setup[i+1] = val, ivyMuted
			volumes++
		case reg == ivyRegState:
			state = val
		}
	}
	if volumes != 1 || state != ivyPlay || page != 0 || book != 0 {
		return nil, nil, 0, fmt.Errorf("%s is not this amplifier's setup (%d volume writes, state %#x)", ivyAmpInitPath, volumes, state)
	}
	return hiz, setup, volume, nil
}

// ivyAmpLevelGain lowers the analog gain in a setup that is louder than the factory firmware's to the
// same level, so that a volume step means the same on every display. It never makes one louder, and
// leaves the volume alone.
//
// This is worked out from the two firmwares' tables and TI's datasheet. The retail table sounded clear on a
// display, but nobody compared its level. It takes both to have the same speaker and amplifier supply.
func ivyAmpLevelGain(setup []byte, volume uint8) {
	var page, book uint8
	for i := 0; i < len(setup); i += 2 {
		reg, val := setup[i], setup[i+1]
		switch {
		case reg == ivyRegPage:
			page = val
		case page != 0:
		case reg == ivyRegBook:
			book = val
		case book != 0:
		case reg == ivyRegGain:
			gain := int(val & ivyGainMost)
			over := ivyAmpLevel - (gain + int(volume) - ivyVolumeZero)
			if over <= 0 {
				continue
			}
			to := min(gain+over, ivyGainMost)
			setup[i+1] = val&^ivyGainMost | uint8(to)
			slog.Info("ivy: amplifier gain lowered to the factory firmware's level (worked out, not heard)", "dB", float64(to-gain)/2)
		}
	}
}

// ivyAmpWait sleeps, or ends early with ctx's error.
func ivyAmpWait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func ivyAmpWrite(ctx context.Context, amp ivyAmpRegs, what string, table []byte) error {
	for i := 0; i < len(table); i += 2 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := amp.WriteReg(table[i], table[i+1]); err != nil {
			return fmt.Errorf("%s write %d of %d: %w", what, i/2+1, len(table)/2, err)
		}
	}
	return nil
}

// ivyAmpHealthy is whether the amplifier plays and reports no fault.
func ivyAmpHealthy(amp ivyAmpRegs) error {
	for _, c := range []struct{ reg, want uint8 }{{ivyRegReport, ivyPlay}, {0x70, 0}, {0x71, 0}, {0x72, 0}} {
		v, err := amp.ReadReg(c.reg)
		if err != nil {
			return fmt.Errorf("reading register %#x: %w", c.reg, err)
		}
		if v != c.want {
			return fmt.Errorf("register %#x reads %#x, want %#x", c.reg, v, c.want)
		}
	}
	return nil
}

// ivyAmpSleep stops the outputs and puts the amplifier to sleep, trying every write whatever fails.
func ivyAmpSleep(amp ivyAmpRegs) {
	_ = amp.WriteReg(ivyRegPage, 0)
	_ = amp.WriteReg(ivyRegBook, 0)
	_ = amp.WriteReg(ivyRegState, ivyHiZ)
	time.Sleep(ivyAmpSettle / 10)
	_ = amp.WriteReg(ivyRegState, ivyDeepSleep)
}

// ivyAmpSilence puts an amplifier that will not be set up again to sleep. One that lost only its volume is
// still in play, and would go on at whatever volume it has now.
func ivyAmpSilence() error {
	amp, err := ivyOpenAmp()
	if err != nil {
		return err
	}
	defer amp.Close()
	ivyAmpSleep(amp)
	v, err := amp.ReadReg(ivyRegState)
	if err != nil {
		return fmt.Errorf("reading register %#x: %w", ivyRegState, err)
	}
	if v != ivyDeepSleep {
		return fmt.Errorf("register %#x reads %#x, want %#x", ivyRegState, v, ivyDeepSleep)
	}
	return nil
}

// ivyAmpSetup sets the amplifier up while the stream is running, since it needs the clock. Anything that
// fails leaves it asleep, which is silent, and never half set up.
func ivyAmpSetup(ctx context.Context) (volume uint8, err error) {
	hiz, setup, volume, err := ivyAmpTables()
	if err != nil {
		return 0, err
	}
	ivyAmpLevelGain(setup, volume)
	amp, err := ivyOpenAmp()
	if err != nil {
		return 0, err
	}
	defer amp.Close()
	defer func() {
		if err != nil {
			ivyAmpSleep(amp)
		}
	}()
	if err := ivyAmpWrite(ctx, amp, "Hi-Z", hiz); err != nil {
		return 0, err
	}
	if err := ivyAmpWait(ctx, ivyAmpSettle); err != nil {
		return 0, err
	}
	if err := ivyAmpWrite(ctx, amp, "setup", setup); err != nil {
		return 0, err
	}
	if err := ivyAmpWait(ctx, ivyAmpSettle); err != nil {
		return 0, err
	}
	if err := ivyAmpHealthy(amp); err != nil {
		return 0, err
	}
	if err := amp.WriteReg(ivyRegVolume, volume); err != nil {
		return 0, fmt.Errorf("volume: %w", err)
	}
	slog.Info("ivy: amplifier set up", "writes", (len(hiz)+len(setup))/2, "volume", fmt.Sprintf("%#x", volume))
	return volume, nil
}

// ivyAmpLost is whether the amplifier no longer has the setup it was given: back in its power-on state or
// asleep, or at another volume. A stopped clock is not that: the amplifier waits it out by itself.
func ivyAmpLost(volume uint8) (bool, error) {
	amp, err := ivyOpenAmp()
	if err != nil {
		return false, err
	}
	defer amp.Close()
	for _, c := range []struct{ reg, want uint8 }{{ivyRegState, ivyPlay}, {ivyRegVolume, volume}} {
		v, err := amp.ReadReg(c.reg)
		if err != nil {
			return false, err
		}
		if v != c.want {
			slog.Warn("ivy: the amplifier is not as it was set up", "register", fmt.Sprintf("%#x", c.reg), "reads", fmt.Sprintf("%#x", v))
			return true, nil
		}
	}
	return false, nil
}

// ivyAmpWatch returns once the amplifier has lost its setup, seen twice running, or with ctx's error.
func ivyAmpWatch(ctx context.Context, volume uint8) error {
	seen, told := 0, false
	for seen < 2 {
		if err := ivyAmpWait(ctx, ivyAmpPoll); err != nil {
			return err
		}
		lost, err := ivyAmpLost(volume)
		if err != nil && !told {
			told = true
			slog.Warn("ivy: reading the amplifier failed", "err", err)
		}
		if lost {
			seen++
		} else {
			seen = 0
		}
	}
	return nil
}

// ivyAmpBusy is held for a setup: the stream may start again while one is under way.
var ivyAmpBusy sync.Mutex

// ivyAmpStart runs beside the stream from when the card is taking it, until it ends. A setup that fails is
// tried once more. One that is lost later is done again, once for each start, so that an amplifier which
// keeps losing it is not set up over and over: it is put to sleep, and the display is silent until the
// next start. Everything else goes on.
func ivyAmpStart(ctx context.Context) {
	ivyAmpBusy.Lock()
	defer ivyAmpBusy.Unlock()
	for again := false; ; again = true {
		volume, err := ivyAmpSetup(ctx)
		if err != nil && ctx.Err() == nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("ivy: setting up the amplifier failed, trying again", "err", err)
			if ivyAmpWait(ctx, ivyAmpRetry) == nil {
				volume, err = ivyAmpSetup(ctx)
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Error("ivy: setting up the amplifier failed; the speaker stays silent until the next start", "err", err)
			return
		}
		if ivyAmpWatch(ctx, volume) != nil {
			return
		}
		if again {
			if err := ivyAmpSilence(); err != nil {
				slog.Error("ivy: the amplifier lost its setup again and could not be put to sleep", "err", err)
				return
			}
			slog.Error("ivy: the amplifier lost its setup again; the speaker stays silent until the next start")
			return
		}
		slog.Warn("ivy: the amplifier lost its setup while running; setting it up again")
	}
}

func init() {
	if layout.Ivy() {
		cardPlaying = ivyAmpStart
	}
}
