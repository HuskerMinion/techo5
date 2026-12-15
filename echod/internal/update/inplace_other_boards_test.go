//go:build linux && (!dot || !cannoli)

package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every board other than cannoli and brownie keeps the A/B slot update path, downloads tarballs to
// rootfsDir, and reports the default out-of-room guide.
func TestOtherBoardsKeepABUpdates(t *testing.T) {
	if inPlaceBoard {
		t.Fatalf("non-in-place build (archSuffix=%q) has inPlaceBoard == true", archSuffix)
	}

	g := noRoomGuide()
	if !strings.Contains(g, "install-athena.md") ||
		strings.Contains(g, "cannoli") ||
		strings.Contains(g, "brownie") {
		t.Errorf("other board noRoomGuide: %q", g)
	}

	dir := t.TempDir()
	root := filepath.Join(dir, "techo5")
	if err := os.MkdirAll(filepath.Join(root, "slots", "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "slots", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".techo5-store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	oldStore, oldSlot := storeDir, slotFile
	oldDev, oldMounted, oldFree := deviceOf, mountedAt, freeAt
	t.Cleanup(func() {
		storeDir, slotFile = oldStore, oldSlot
		deviceOf, mountedAt, freeAt = oldDev, oldMounted, oldFree
	})

	storeDir = dir
	slotFile = filepath.Join(dir, "slot")
	if err := os.WriteFile(slotFile, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	deviceOf = func(string) (uint64, bool) { return 1, true }
	mountedAt = func(string) bool { return false }
	freeAt = func(string) int64 { return 1 << 20 }

	if got := tarballDir(); got != rootfsDir {
		t.Errorf("other board tarballDir %q, want %q", got, rootfsDir)
	}

	tar := filepath.Join(dir, "x.tar.gz")
	if err := os.WriteFile(tar, []byte{0x1f, 0x8b, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0x7f}, 0o644); err != nil {
		t.Fatal(err)
	}
	if plan, _, _ := installPlan(tar); plan != planOtherSlot {
		t.Errorf("other board installPlan returned %v, want planOtherSlot", plan)
	}
}
