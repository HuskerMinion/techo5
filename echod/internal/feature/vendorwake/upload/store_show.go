//go:build !dot && !panel

package upload

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const isPanel = false

// storeReady is whether dir's parent is a real directory (not a symlink) on
// writable storage (such as /data/misc for /data/misc/techo5), and dir itself,
// if it already exists, is a real directory. Shows and Spot mount /store
// read-only and keep their store on /data without the Dot .techo5-store marker.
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
	st, err := os.Lstat(clean)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return st.IsDir()
}
