//go:build !linux

package serve

import (
	"errors"
	"path/filepath"
	"syscall"
)

func defaultSeatDeviceOps() seatDeviceOps {
	unsupported := errors.New("seatd DRM handoff is only supported on Linux")
	return seatDeviceOps{
		resolvePath: filepath.EvalSymlinks,
		openDevice:  func(string) (int, error) { return -1, unsupported },
		setMaster:   func(int) error { return unsupported },
		dropMaster:  func(int) error { return unsupported },
		closeFD:     func(int) error { return nil },
	}
}

func seatUnixRights(int) []byte { return nil }

func seatErrno(err error) int32 {
	var e syscall.Errno
	if errors.As(err, &e) {
		return int32(e)
	}
	return int32(syscall.ENOSYS)
}
