//go:build !dot && !spot && !panel

package mic

import (
	"fmt"
	"log/slog"
	"os"
	"sync"
	"syscall"
	"unsafe"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Smart Display 8 has four microphone holes, two on its top edge and two on its right one (seen
// from the front, standing landscape with the speaker on the left), and one DMIC line on the codec:
// SoC GPIO 117 (the OEM app's RotateMicControl) picks the pair on it, low the top one, high the side
// one (measured 2026-12-25: scratching by each pair's holes read -9 to -13 dBFS with that pair picked
// and only the room's -60 with the other). The side pair is the one farthest from the speaker, and
// the one Lenovo's Android leaves picked. Nothing in the kernel claims the pin and its pull-down picks
// the top pair, so the side pair is picked as the microphones are first opened (openDevice), by the
// daemon and not by every techo5 command. A line given back keeps the level it was driven to (the pin
// stays an output).
const (
	amberMicChip = "/dev/gpiochip0" // the TLMM, the SoC's own pins
	amberMicLine = 117
)

var amberPicked sync.Once

// pickAmberPair picks the Smart Display 8's side microphones, once; anywhere else it does nothing.
func pickAmberPair() {
	if !layout.Amber() {
		return
	}
	amberPicked.Do(func() {
		if err := driveLine(amberMicChip, amberMicLine, true); err != nil {
			slog.Warn("mic: could not pick the side microphones", "err", err)
		}
	})
}

// gpio_v2_line_request (linux/gpio.h), 592 bytes.
type gpioV2Request struct {
	offsets  [64]uint32
	consumer [32]byte
	flags    uint64 // config.flags
	numAttrs uint32
	_        [5]uint32
	attrs    [10]struct {
		id   uint32
		_    uint32
		val  uint64
		mask uint64
	}
	numLines uint32
	_        uint32 // event_buffer_size
	_        [5]uint32
	fd       int32
}

const (
	gpioV2GetLine       = 0xC250B407 // _IOWR(0xB4, 0x07, struct gpio_v2_line_request)
	gpioV2FlagOutput    = 1 << 3
	gpioV2AttrOutValues = 2
)

// driveLine drives one line of chip to on, and gives it back.
func driveLine(chip string, line int, on bool) error {
	f, err := os.OpenFile(chip, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	var r gpioV2Request
	r.offsets[0] = uint32(line)
	r.numLines = 1
	copy(r.consumer[:], "techo5-mic")
	r.flags = gpioV2FlagOutput
	r.numAttrs = 1
	r.attrs[0].id = gpioV2AttrOutValues
	if on {
		r.attrs[0].val = 1
	}
	r.attrs[0].mask = 1
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), gpioV2GetLine, uintptr(unsafe.Pointer(&r))); e != 0 {
		return fmt.Errorf("%s line %d: %w", chip, line, e)
	}
	return syscall.Close(int(r.fd))
}
