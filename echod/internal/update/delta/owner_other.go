//go:build !linux

package delta

import "io/fs"

// owner is unknown off Linux: nothing is linked, and owners are not checked (the release tools only
// make and check packs there).
func owner(fs.FileInfo) (uid, gid int, nlink uint64, ok bool) { return 0, 0, 0, false }
