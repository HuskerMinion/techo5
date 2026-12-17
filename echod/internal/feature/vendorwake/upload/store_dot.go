//go:build dot

package upload

import (
	"os"
	"path/filepath"
)

const isPanel = false

// storeMarker is the file a TECHO5 Dot store holds at its top (boot.sh, the Dot
// adopt script).
const storeMarker = ".techo5-store"

// storeReady is whether dir is a real directory holding the store marker as a
// regular file, neither of them a symlink.
func storeReady(dir string) bool {
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	m, err := os.Lstat(filepath.Join(dir, storeMarker))
	return err == nil && m.Mode().IsRegular()
}
