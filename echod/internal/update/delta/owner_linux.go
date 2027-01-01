//go:build linux

package delta

import (
	"io/fs"
	"syscall"
)

// ident is what the planner needs of a file beyond its FileInfo: its owner, its count of names, and
// the inode those names share.
type ident struct {
	uid, gid int
	nlink    uint64
	dev, ino uint64
}

func identOf(fi fs.FileInfo) (ident, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return ident{}, false
	}
	return ident{int(st.Uid), int(st.Gid), uint64(st.Nlink), uint64(st.Dev), uint64(st.Ino)}, true
}

// owner is a file's uid and gid, and its count of names.
func owner(fi fs.FileInfo) (uid, gid int, nlink uint64, ok bool) {
	id, ok := identOf(fi)
	return id.uid, id.gid, id.nlink, ok
}
