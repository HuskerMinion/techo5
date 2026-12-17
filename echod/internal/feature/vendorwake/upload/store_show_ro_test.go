//go:build !dot && !panel

package upload

import (
	"testing"

	"golang.org/x/sys/unix"
)

// A store on a read-only mount is not ready, whether it exists or would be made there: a Show whose
// /data came up read-only is not offered an upload that could only fail at the end ([review], 149c61dd3).
func TestStoreOnAReadOnlyMountIsNotReady(t *testing.T) {
	var fs unix.Statfs_t
	if err := unix.Statfs("/sys", &fs); err != nil || fs.Flags&unix.ST_RDONLY == 0 {
		t.Skip("needs /sys mounted read-only")
	}
	for _, p := range []string{"/sys/kernel", "/sys/techo5-nonexistent"} {
		if storeReady(p) {
			t.Errorf("storeReady(%q) = true on a read-only mount", p)
		}
	}
}

// A writable temporary store, existing or not yet made, is ready.
func TestStoreOnAWritableMountIsReady(t *testing.T) {
	dir := t.TempDir()
	if !storeReady(dir) {
		t.Errorf("storeReady(%q) = false for a writable directory", dir)
	}
	if !storeReady(dir + "/vendor-wake-store") {
		t.Errorf("storeReady of a not-yet-made child of a writable directory = false")
	}
}
