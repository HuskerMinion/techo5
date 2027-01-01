//go:build linux && !panel && !(cannoli && !brownie)

package maintenance

import (
	"math"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// trimEnabled is true on Linux eMMC builds: every Echo Show, Spot, Dot 2/3, Echo 2nd gen, Echo
// Input, Skylight and ThinkSmart View (and Dot 4 if it carries an eMMC; runTrim also checks for
// one at runtime).
const trimEnabled = true

// ioctlFITRIM is Linux's FITRIM ioctl: _IOWR('X', 121, struct fstrim_range) from uapi/linux/fs.h.
// golang.org/x/sys/unix does not define FITRIM or FstrimRange, and the value is identical on
// arm, arm64 and amd64 because fstrim_range holds three uint64 fields with no padding.
const ioctlFITRIM = 0xc0185879

// fstrimRange matches Linux's struct fstrim_range (uapi/linux/fs.h). The kernel writes the number
// of bytes actually discarded back into Len.
type fstrimRange struct {
	Start  uint64
	Len    uint64
	Minlen uint64
}

// trimDir opens path read-only and asks the kernel to discard all free blocks on its filesystem.
func trimDir(path string) (uint64, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, err
	}
	defer unix.Close(fd)

	r := fstrimRange{Start: 0, Len: math.MaxUint64, Minlen: 0}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlFITRIM, uintptr(unsafe.Pointer(&r))); errno != 0 {
		return 0, errno
	}
	return r.Len, nil
}
