//go:build unix && !panel

package setup

import (
	"errors"
	"math"

	"golang.org/x/sys/unix"
)

// freeDataBytes returns the free bytes available on /data for the Libraries Storage view.
func freeDataBytes() (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs("/data", &st); err != nil {
		return 0, err
	}
	bsize := int64(st.Bsize)
	bavail := uint64(st.Bavail)
	if bsize <= 0 {
		return 0, errors.New("setup: invalid filesystem block size")
	}
	if bavail > uint64(math.MaxInt64)/uint64(bsize) {
		return math.MaxInt64, nil
	}
	return int64(bavail) * bsize, nil
}
