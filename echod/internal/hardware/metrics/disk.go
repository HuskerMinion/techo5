package metrics

import "syscall"

// Free is the space left on the filesystem holding dir, in bytes. Not a Reader method: there is no
// file to point at a fixture, and a statfs of a temporary directory is a real answer already.
func Free(dir string) (int64, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		return 0, err
	}
	return int64(fs.Bavail) * int64(fs.Bsize), nil
}

// Disk is the size of the filesystem holding dir and what of it is left for use, in bytes, and whether
// it is mounted read-only: a system image that is never written reads as full and is not running out.
func Disk(dir string) (free, total int64, readOnly bool, err error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		return 0, 0, false, err
	}
	return int64(fs.Bavail) * int64(fs.Bsize), int64(fs.Blocks) * int64(fs.Bsize), uint64(fs.Flags)&stRdonly != 0, nil
}

// stRdonly is ST_RDONLY in a statfs's flags, the same bit on Linux, Android and macOS.
const stRdonly = 1
