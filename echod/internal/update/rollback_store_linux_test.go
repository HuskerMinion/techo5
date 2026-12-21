//go:build linux

package update

import (
	"os"
	"path/filepath"
	"testing"
)

// The slot a rollback goes back to is read where the slots really are: /store/techo5 on the Dots that
// update in place (cannoli, brownie, whose ramdisk binds the store there), /store itself on the Shows.
// Read from /store alone, the Dots' other slot was always "none", so Home Assistant's Other slot said
// empty and Roll back refused with a good slot there.
func TestOtherSlotIsReadWhereTheSlotsAre(t *testing.T) {
	for _, bound := range []bool{true, false} {
		dir := t.TempDir()
		root := dir
		if bound {
			root = filepath.Join(dir, "techo5")
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".techo5-store"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(root, "slots", "b", "etc"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "slots", "b.state"), []byte("good\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "slots", "b", "etc", "techo5-release"),
			[]byte("techo5 rootfs v1.0.111 built 2026-12-18T09:00Z\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		slot := filepath.Join(dir, "slot")
		if err := os.WriteFile(slot, []byte("a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		oldStore, oldSlot := storeDir, slotFile
		storeDir, slotFile = dir, slot
		got, ok := OtherSlot()
		storeDir, slotFile = oldStore, oldSlot
		if !ok || got.Name != "b" || got.State != "good" || got.Version != "v1.0.111" {
			t.Errorf("store bound under techo5 %v: other slot %+v, %v", bound, got, ok)
		}
	}
}
