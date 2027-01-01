//go:build dot && lidar

package zigbee

import (
	"bytes"
	"fmt"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The radio's two control lines are driven through the GPIO character device, which the kernel leaves to
// userspace. SWCLK is read by the radio's bootloader at reset: low keeps it in the bootloader, high starts
// the application on its flash (Amazon's EmberZNet 6.5.3 NCP, EZSP 7, as read on a unit). Both are held
// high for as long as the program runs, so that a reset of the radio's own brings the application back.

const (
	gpioOutput     = 1 << 3 // GPIO_V2_LINE_FLAG_OUTPUT
	gpioAttrValues = 2      // GPIO_V2_LINE_ATTR_ID_OUTPUT_VALUES

	linesBoth  = 0b11
	linesReset = 0b01 // SWCLK high, RESET_N low

	resetPulse = 200 * time.Millisecond
	bootTime   = time.Second
)

type gpioAttr struct {
	id, _ uint32
	value uint64
	mask  uint64
}

type gpioRequest struct {
	offsets  [64]uint32
	consumer [32]byte
	flags    uint64
	numAttrs uint32
	_        [5]uint32
	attrs    [10]gpioAttr
	numLines uint32
	events   uint32
	_        [5]uint32
	fd       int32
}

type gpioValues struct{ bits, mask uint64 }

type gpioInfo struct {
	name [32]byte
	_    [32]byte
	off  uint32
	_    [1]uint32
	_    uint64
	_    [10][2]uint64
	_    [4]uint32
}

// gpioRequestCode is _IOWR(0xB4, nr, size).
func gpioRequestCode(nr, size uintptr) uintptr { return 3<<30 | size<<16 | 0xB4<<8 | nr }

func gpioCall(fd int, nr, size uintptr, p unsafe.Pointer) error {
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), gpioRequestCode(nr, size), uintptr(p)); e != 0 {
		return e
	}
	return nil
}

var radioLines struct {
	sync.Mutex
	held bool
	fd   int // the line request: closing it would give the lines up
}

// resetRadio resets the radio into its application, or with application false into its bootloader.
// wakeRadio has taken the lines.
func resetRadio(application bool) error {
	radioLines.Lock()
	defer radioLines.Unlock()
	if !radioLines.held {
		return fmt.Errorf("the radio's lines are not held")
	}
	return pulse(radioLines.fd, application)
}

func pulse(fd int, application bool) error {
	set := func(bits uint64) error {
		v := gpioValues{bits: bits, mask: linesBoth}
		return gpioCall(fd, 0x0F, unsafe.Sizeof(v), unsafe.Pointer(&v))
	}
	run, hold := uint64(linesBoth), uint64(linesReset)
	if !application {
		run, hold = 0b10, 0b00 // SWCLK low
	}
	if err := set(hold); err != nil {
		return err
	}
	time.Sleep(resetPulse)
	if err := set(run); err != nil {
		return err
	}
	time.Sleep(bootTime)
	return nil
}

// wakeRadio takes the control lines and resets the radio into its application, once in the program's life.
func wakeRadio() error {
	radioLines.Lock()
	defer radioLines.Unlock()
	if radioLines.held {
		return nil
	}
	chip, err := os.OpenFile(efr32GPIOChip, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer chip.Close()

	req := gpioRequest{flags: gpioOutput, numLines: 2, numAttrs: 1}
	req.offsets[0], req.offsets[1] = efr32SWCLKLine, efr32ResetLine
	req.attrs[0] = gpioAttr{id: gpioAttrValues, value: linesBoth, mask: linesBoth}
	copy(req.consumer[:], "echod-radio")
	// The names are checked before anything is driven: another kernel's numbering must not be.
	for i, want := range []string{"EFR32_SWCLK", "EFR32_RESET_N"} {
		info := gpioInfo{off: req.offsets[i]}
		if err := gpioCall(int(chip.Fd()), 0x05, unsafe.Sizeof(info), unsafe.Pointer(&info)); err != nil {
			return err
		}
		if got := string(bytes.TrimRight(info.name[:], "\x00")); got != want {
			return fmt.Errorf("gpio line %d is %q, not %s", info.off, got, want)
		}
	}
	if err := gpioCall(int(chip.Fd()), 0x07, unsafe.Sizeof(req), unsafe.Pointer(&req)); err != nil {
		return err
	}
	if err := pulse(int(req.fd), true); err != nil {
		_ = unix.Close(int(req.fd))
		return err
	}
	radioLines.held, radioLines.fd = true, int(req.fd)
	return nil
}
