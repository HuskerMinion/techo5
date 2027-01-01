//go:build linux

package input

import "golang.org/x/sys/unix"

// mknodChar makes a character device node, as mdev would.
var mknodChar = func(path string, major, minor uint32) error {
	return unix.Mknod(path, unix.S_IFCHR|0o600, int(unix.Mkdev(major, minor)))
}
