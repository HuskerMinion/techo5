//go:build dot && cannoli && brownie

package privacy

import (
	"fmt"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The Echo Dot 4th gen's mute latch (Silego SLG46R43476/SLG46R43993) sets on a 50 ms high pulse on
// MUTE_SET, MT8512 GPIO 4. TECHO5's 6.18 device tree leaves the line to software (no gpio-privacy
// driver), and it is reached through the GPIO character device: the kernel has no sysfs GPIO.
const (
	muteSetChip      = "/dev/gpiochip0"
	muteSetLine      = 4
	muteSetPulse     = 50 * time.Millisecond
	gpioV2Output     = 1 << 3
	gpioV2AttrValues = 2 // GPIO_V2_LINE_ATTR_ID_OUTPUT_VALUES
	gpioV2MaxAttr    = 10
)

// The kernel's struct gpio_v2_line_request and its parts (include/uapi/linux/gpio.h).
type gpioV2Attr struct {
	ID, _ uint32
	Value uint64
}

type gpioV2ConfigAttr struct {
	Attr gpioV2Attr
	Mask uint64
}

type gpioV2Config struct {
	Flags    uint64
	NumAttrs uint32
	_        [5]uint32
	Attrs    [gpioV2MaxAttr]gpioV2ConfigAttr
}

type gpioV2Request struct {
	Offsets  [64]uint32
	Consumer [32]byte
	Config   gpioV2Config
	NumLines uint32
	EventBuf uint32
	_        [5]uint32
	Fd       int32
}

type gpioV2LineValues struct{ Bits, Mask uint64 }

func gpioIOWR(nr, size uintptr) uintptr { return 3<<30 | size<<16 | 0xB4<<8 | nr }

var (
	gpioV2GetLine   = gpioIOWR(0x07, unsafe.Sizeof(gpioV2Request{}))
	gpioV2SetValues = gpioIOWR(0x0F, unsafe.Sizeof(gpioV2LineValues{}))
)

func init() { latchSet = pulseMuteSet }

// pulseMuteSet takes MUTE_SET low, raises it for muteSetPulse and lets it go low again.
func pulseMuteSet() error {
	chip, err := os.OpenFile(muteSetChip, os.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("privacy: mute set line: %w", err)
	}
	defer chip.Close()

	var req gpioV2Request
	req.Offsets[0] = muteSetLine
	copy(req.Consumer[:], "techo5-mute-set")
	req.Config.Flags = gpioV2Output
	req.Config.NumAttrs = 1
	req.Config.Attrs[0] = gpioV2ConfigAttr{Attr: gpioV2Attr{ID: gpioV2AttrValues, Value: 0}, Mask: 1}
	req.NumLines = 1
	if err := ioctl(chip.Fd(), gpioV2GetLine, unsafe.Pointer(&req)); err != nil {
		return fmt.Errorf("privacy: mute set line: request: %w", err)
	}
	line := uintptr(req.Fd)
	defer unix.Close(int(req.Fd))

	if err := setLine(line, 1); err != nil {
		return err
	}
	time.Sleep(muteSetPulse)
	if err := setLine(line, 0); err != nil {
		// Never let the line go high: one more try before it is released.
		_ = setLine(line, 0)
		return err
	}
	return nil
}

func setLine(fd uintptr, v uint64) error {
	vals := gpioV2LineValues{Bits: v, Mask: 1}
	if err := ioctl(fd, gpioV2SetValues, unsafe.Pointer(&vals)); err != nil {
		return fmt.Errorf("privacy: mute set line: set %d: %w", v, err)
	}
	return nil
}

func ioctl(fd, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}
