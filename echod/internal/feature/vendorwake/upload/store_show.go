//go:build !dot && !panel

package upload

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const isPanel = false

// storeReady is whether dir's parent is a real directory (not a symlink) on
// writable storage (such as /data/misc for /data/misc/techo5), and dir itself,
// if it already exists, is a real directory. Shows and Spot mount /store
// read-only and keep their store on /data without the Dot .techo5-store marker.
// Writable means both: the directory that would be written (dir, or its parent
// while dir does not exist yet) can be written and searched, and its filesystem
// is not mounted read-only, so a /data that came up read-only is not offered an
// upload that could only fail after the extraction.
func storeReady(dir string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return false
	}
	clean := filepath.Clean(dir)
	if clean == "." || clean == string(filepath.Separator) {
		return false
	}
	parent := filepath.Dir(clean)
	pst, err := os.Lstat(parent)
	if err != nil || !pst.IsDir() {
		return false
	}
	target := clean
	st, err := os.Lstat(clean)
	switch {
	case errors.Is(err, os.ErrNotExist):
		target = parent
	case err != nil || !st.IsDir():
		return false
	}
	return writable(target)
}

// writable is whether dir can be written and searched, on a filesystem not
// mounted read-only.
func writable(dir string) bool {
	if unix.Access(dir, unix.W_OK|unix.X_OK) != nil {
		return false
	}
	var fs unix.Statfs_t
	if unix.Statfs(dir, &fs) != nil {
		return false
	}
	return fs.Flags&unix.ST_RDONLY == 0
}
