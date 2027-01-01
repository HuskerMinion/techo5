//go:build !linux

package delta

import "io/fs"

type ident struct {
	uid, gid int
	nlink    uint64
	dev, ino uint64
}

// identOf and owner are unknown off Linux: nothing is linked, and owners are not checked (the release
// tools only make and check packs there).
func identOf(fs.FileInfo) (ident, bool) { return ident{}, false }

func owner(fs.FileInfo) (uid, gid int, nlink uint64, ok bool) { return 0, 0, 0, false }
