//go:build linux

package delta

import (
	"io/fs"
	"syscall"
)

// owner is a file's uid and gid, and its count of names.
func owner(fi fs.FileInfo) (uid, gid int, nlink uint64, ok bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, 0, false
	}
	return int(st.Uid), int(st.Gid), uint64(st.Nlink), true
}
