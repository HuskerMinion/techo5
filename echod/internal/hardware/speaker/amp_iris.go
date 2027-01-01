//go:build dot && iris

package speaker

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"
	"unsafe"

	"github.com/HuskerMinion/techo5/echod/internal/lib/i2c"
)

const (
	irisAmpBus  = 0
	irisAmpAddr = 0x2d

	ampPage       = 0x00
	ampBook       = 0x7f
	ampCtrl1      = 0x02
	ampCtrl2      = 0x03
	ampMute       = 0x06
	ampDigVol     = 0x4c
	ampPowerState = 0x68

	ampStateMask = 0x03
	ampDeepSleep = 0x00
	ampHiZ       = 0x02
	ampPlay      = 0x03

	ampHiZPause = 10 * time.Millisecond
	ampPlayWait = 500 * time.Millisecond
	ampPoll     = 10 * time.Millisecond

	// irisPlayState is what the AD82128 reports in POWER_STATE (reg 0x68)
	// when fully initialized and playing: 0x03, same as the state written to
	// DEVICE_CTRL_2. An incompletely initialized chip reports 0x01 instead.
	irisPlayState = 0x03
)

// stockInitRegs are register values the kernel sn5805 driver writes during
// probe. Without these the amp reaches a half-initialized state
// (POWER_STATE 0x01, channel fault on reg 0x70) and passes no audio.
// Values aligned to what the kernel driver actually sets (reg dump after boot).
var stockInitRegs = [][2]uint8{
	{ampCtrl1, 0x45}, // device control 1 — enables the analog path
	{0x14, 0x11},     // SAP config: I2S, 32-bit — must match TDM bclk_lrclk_ratio(64)
	{0x37, 0x09},
	{0x39, 0x26}, // matches kernel driver (stock firmware used 0x08)
	{0x60, 0x01},
	{0x61, 0x0b},
	{0x66, 0x87},
}

type ampRegs interface {
	ReadReg(reg uint8) (uint8, error)
	WriteReg(reg, val uint8) error
}

type irisAmp struct{}

func (irisAmp) set(play bool) error {
	b, err := i2c.Open(irisAmpBus, irisAmpAddr, true)
	if err != nil {
		return fmt.Errorf("iris amp open: %w", err)
	}
	defer b.Close()
	return irisSetState(b, play)
}

func irisSetState(b ampRegs, play bool) error {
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
		if err == nil && s == irisPlayState {
			return nil
		}
		if waited >= ampPlayWait {
			return fmt.Errorf("iris amp did not reach Play: POWER_STATE %#02x (%v)", s, err)
		}
		time.Sleep(ampPoll)
	}
}

func init() {
	debug.SetGCPercent(400)
	debug.SetMemoryLimit(200 << 20) // 200 MB hard cap

	raiseWritePriority = irisRaiseWritePriority

	idleGate = &ampGate{state: irisAmp{}}
	if err := irisAmpInit(); err != nil {
		slog.Warn("iris amp init failed", "err", err)
	}
	go irisSystemTune()
}

type schedParam struct {
	priority int32
}

func irisRaiseWritePriority() func() {
	runtime.LockOSThread()
	var oldParam schedParam
	oldPolicy, _, _ := syscall.RawSyscall(syscall.SYS_SCHED_GETSCHEDULER, 0, 0, 0)
	syscall.RawSyscall(syscall.SYS_SCHED_GETPARAM, 0, uintptr(unsafe.Pointer(&oldParam)), 0)
	p := schedParam{priority: 1}
	_, _, errno := syscall.RawSyscall(syscall.SYS_SCHED_SETSCHEDULER, 0, 1, uintptr(unsafe.Pointer(&p))) // 1 = SCHED_FIFO
	if errno != 0 {
		slog.Warn("iris: SCHED_FIFO failed, falling back to nice", "err", errno)
		runtime.UnlockOSThread()
		return raiseWritePriorityNice()
	}
	return func() {
		syscall.RawSyscall(syscall.SYS_SCHED_SETSCHEDULER, 0, oldPolicy, uintptr(unsafe.Pointer(&oldParam)))
		runtime.UnlockOSThread()
	}
}

// irisSystemTune applies system-level tuning to reduce audio stutter caused by
// the Amlogic toddr handler periodically stopping TDM playback.
func irisSystemTune() {
	// Keep CPU at max to minimize scheduling latency for audio DMA.
	for i := 0; i < 4; i++ {
		_ = os.WriteFile(fmt.Sprintf("/sys/devices/system/cpu/cpu%d/cpufreq/scaling_governor", i), []byte("performance"), 0)
	}
	slog.Info("iris system tuning applied")
}

func irisAmpInit() error {
	b, err := i2c.Open(irisAmpBus, irisAmpAddr, true)
	if err != nil {
		return err
	}
	defer b.Close()

	// Select page 0, book 0.
	if err := b.WriteReg(ampPage, 0x00); err != nil {
		return err
	}
	if err := b.WriteReg(ampBook, 0x00); err != nil {
		return err
	}

	// Transition through HiZ, then apply the register set the kernel driver
	// normally writes at probe time.
	if err := b.WriteReg(ampCtrl2, ampHiZ); err != nil {
		return err
	}
	time.Sleep(ampHiZPause)

	for _, rv := range stockInitRegs {
		if err := b.WriteReg(rv[0], rv[1]); err != nil {
			return fmt.Errorf("amp reg %#02x: %w", rv[0], err)
		}
	}

	if err := b.WriteReg(ampMute, 0x00); err != nil {
		return err
	}

	// Enter Play.
	if err := b.WriteReg(ampCtrl2, ampPlay); err != nil {
		return err
	}
	for waited := time.Duration(0); ; waited += ampPoll {
		s, err := b.ReadReg(ampPowerState)
		if err == nil && s == irisPlayState {
			slog.Info("iris amp ready", "addr", fmt.Sprintf("%#02x", irisAmpAddr))
			return nil
		}
		if waited >= ampPlayWait {
			return errors.New("amp did not reach Play state")
		}
		time.Sleep(ampPoll)
	}
}
