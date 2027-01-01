//go:build linux

// Package ubiblock puts a read-only block device over a UBI volume, or takes it away, as mtd-utils'
// ubiblock does: the Echo Dot 5th gen's boot script mounts Fire OS's system_a (SquashFS on UBI)
// through one to adopt the unit's own speaker tuning, and busybox has no tool for it. The kernel
// creates /dev/ubiblockD_N for /dev/ubiD_N.
//
// It also rewrites a whole volume from a file, as mtd-utils' ubiupdatevol does, since TECHO5 carries
// no other UBI tool: techo5-dot's tools/cannoli-boot-default.py writes slot A's U-Boot with it from
// TECHO5, which is the way back to Fire OS by default on a unit whose Volume-Up does not work.
//
//	ubiblock create /dev/ubi0_9
//	ubiblock remove /dev/ubi0_9
//	ubiblock update /dev/ubi0_0 uboot_a.img
//
// The Echo Dot 5th gen's echod carries it (cmd/internal/multicall), run through the hard link
// /usr/local/bin/ubiblock; cmd/ubiblock builds it on its own for a unit without TECHO5's echod.
// The usage line is what tools/cannoli-boot-default.py and update_boot_cannoli.py read to tell
// whether a unit's ubiblock has update: keep "update" in it.
package ubiblock

import (
	"fmt"
	"io"
	"os"
	"syscall"
	"unsafe"
)

// The volume ioctls of include/uapi/mtd/ubi-user.h: UBI_IOCVOLCRBLK is _IOW('O', 7, struct
// ubi_blkcreate_req), a struct of 128 padding bytes, UBI_IOCVOLRMBLK is _IO('O', 8), and UBI_IOCVOLUP
// is _IOW('O', 0, __s64), the volume's new length, after which exactly that many bytes are written.
const (
	iocVolCreateBlock = 1<<30 | 128<<16 | 'O'<<8 | 7
	iocVolRemoveBlock = 'O'<<8 | 8
	iocVolUpdate      = 1<<30 | 8<<16 | 'O'<<8 // UBI_IOCVOLUP, _IOW('O', 0, int64)
)

// Usage is the line printed for a command line it does not take.
const Usage = "usage: ubiblock create|remove /dev/ubiD_N, or ubiblock update /dev/ubiD_N <image>"

// Main runs one command (args without the program name) and returns the exit status: 0 done, 1
// failed, 2 not a command line it takes. Messages go to stderr.
func Main(args []string, stderr io.Writer) int {
	block := len(args) == 2 && (args[0] == "create" || args[0] == "remove")
	if !block && !(len(args) == 3 && args[0] == "update") {
		fmt.Fprintln(stderr, Usage)
		return 2
	}
	if args[0] == "update" {
		if err := update(args[1], args[2]); err != nil {
			fmt.Fprintln(stderr, "ubiblock: update:", err)
			return 1
		}
		return 0
	}
	f, err := os.OpenFile(args[1], os.O_RDONLY, 0)
	if err != nil {
		fmt.Fprintln(stderr, "ubiblock:", err)
		return 1
	}
	defer f.Close()

	var req [128]byte
	var errno syscall.Errno
	if args[0] == "create" {
		// The pointer is converted in the call itself, as unsafe.Pointer's rules ask, so req stays reachable.
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), iocVolCreateBlock, uintptr(unsafe.Pointer(&req)))
	} else {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(iocVolRemoveBlock), 0)
	}
	switch {
	case errno == 0:
	case errno == syscall.EEXIST && args[0] == "create":
		// Already there, from a boot that stopped before it took it away: use it.
	default:
		fmt.Fprintf(stderr, "ubiblock: %s %s: %v\n", args[0], args[1], errno)
		return 1
	}
	return 0
}

// update replaces the volume's contents with the image, read whole first so that nothing short of the
// write itself can stop it halfway: UBI marks the volume corrupted from the ioctl until the last byte.
func update(volume, image string) error {
	data, err := os.ReadFile(image)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(volume, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	length := int64(len(data))
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), iocVolUpdate, uintptr(unsafe.Pointer(&length))); errno != 0 {
		return fmt.Errorf("%s: %v", volume, errno)
	}
	for len(data) > 0 {
		n, err := f.Write(data)
		if err != nil {
			return fmt.Errorf("%s: %v", volume, err)
		}
		data = data[n:]
	}
	return f.Close()
}
