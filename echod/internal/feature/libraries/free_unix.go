//go:build unix

package libraries

import (
	"errors"
	"math"

	"golang.org/x/sys/unix"
)

// freeBytes returns the free bytes available to non-root callers on the filesystem holding dir.
func freeBytes(dir string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	bsize := int64(st.Bsize)
	bavail := uint64(st.Bavail)
	if bsize <= 0 {
		return 0, errors.New("libraries: invalid filesystem block size")
	}
	if bavail > uint64(math.MaxInt64)/uint64(bsize) {
		return math.MaxInt64, nil
	}
	return int64(bavail) * bsize, nil
}
