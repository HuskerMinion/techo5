//go:build linux

package serve

import (
	"errors"
	"path/filepath"
	"syscall"
)

// DRM master ioctl numbers from linux/include/uapi/drm/drm.h (same constants seatd uses in common/drm.c):
// _IO('d', 0x1e) and _IO('d', 0x1f).
const (
	drmIoctlSetMaster  = 0x641e
	drmIoctlDropMaster = 0x641f
)

func defaultSeatDeviceOps() seatDeviceOps {
	return seatDeviceOps{
		resolvePath: filepath.EvalSymlinks,
		openDevice: func(path string) (int, error) {
			return syscall.Open(path, syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
		},
		setMaster: func(fd int) error {
			_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), drmIoctlSetMaster, 0)
			if errno != 0 {
				return errno
			}
			return nil
		},
		dropMaster: func(fd int) error {
			_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), drmIoctlDropMaster, 0)
			if errno != 0 {
				return errno
			}
			return nil
		},
		closeFD: syscall.Close,
	}
}

func seatUnixRights(fd int) []byte {
	return syscall.UnixRights(fd)
}

func seatErrno(err error) int32 {
	var e syscall.Errno
	if errors.As(err, &e) {
		return int32(e)
	}
	return int32(syscall.EIO)
}
