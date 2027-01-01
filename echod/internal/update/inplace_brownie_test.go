//go:build linux && dot && cannoli && brownie && !laser

package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Echo Dot 4th gen (brownie, -tags dot,cannoli,brownie) takes the in-place update path when
// Fire OS is kept and its userdata store holds one slot only, and every user-facing error that names
// a guide must point at the Dot 4's own guide rather than the Dot 5's or the Show 8's.
func TestBrownieInPlaceDefaults(t *testing.T) {
	if !inPlaceBoard {
		t.Fatalf("brownie build has inPlaceBoard == false (archSuffix=%q)", archSuffix)
	}

	g := noRoomGuide()
	if !strings.Contains(g, "docs/install-brownie.md in techo5-dot") ||
		!strings.Contains(g, "\"TECHO5 only\"") ||
		strings.Contains(g, "cannoli") ||
		strings.Contains(g, "athena") {
		t.Errorf("brownie noRoomGuide: %q", g)
	}

	// A typical Dot 4 with Fire OS kept: userdata (~180 MB) holds one slot (~87 MB) and ~65 MB free.
	if err := inPlaceRoom(65*mb, 87*mb, 40*mb, 90*mb); err != nil {
		t.Errorf("brownie room check refused a tree that fits: %v", err)
	}
	if err := inPlaceRoom(45*mb, 87*mb, 40*mb, 90*mb); err == nil {
		t.Error("brownie room check accepted a tarball that leaves less than slotMargin free")
	}
	err := inPlaceRoom(65*mb, 87*mb, 40*mb, 140*mb)
	if err == nil ||
		!strings.Contains(err.Error(), "docs/install-brownie.md in techo5-dot") ||
		!strings.Contains(err.Error(), "\"TECHO5 only\"") ||
		strings.Contains(err.Error(), "cannoli") {
		t.Errorf("brownie oversized tree error: %v", err)
	}

	oldFlag := inPlaceFlag
	inPlaceFlag = filepath.Join(t.TempDir(), "absent")
	t.Cleanup(func() { inPlaceFlag = oldFlag })
	err = installInPlace(t.Context(), "/nonexistent", 1, nil)
	if err == nil ||
		!strings.Contains(err.Error(), "boot_b") ||
		!strings.Contains(err.Error(), "docs/install-brownie.md") ||
		!strings.Contains(err.Error(), "Updates with Fire OS kept (in place)") ||
		!strings.Contains(err.Error(), "\"TECHO5 only\"") ||
		strings.Contains(err.Error(), "cannoli") {
		t.Errorf("brownie missing ramdisk flag error: %v", err)
	}

	dir := t.TempDir()
	root := filepath.Join(dir, "techo5")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".techo5-store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	oldStore := storeDir
	storeDir = dir
	t.Cleanup(func() { storeDir = oldStore })

	if got, want := tarballDir(), filepath.Join(root, "incoming"); got != want {
		t.Errorf("brownie tarballDir %q, want %q", got, want)
	}

	tar := filepath.Join(root, "inplace.tar.gz")
	if err := os.WriteFile(tar, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "inplace.pending"), []byte("slot=a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sweepStaleInPlace()
	if _, err := os.Stat(tar); err != nil {
		t.Error("sweepStaleInPlace removed a staged tarball with a pending marker")
	}
	os.Remove(filepath.Join(root, "inplace.pending"))
	sweepStaleInPlace()
	if _, err := os.Stat(tar); err == nil {
		t.Error("sweepStaleInPlace left a stale tarball with no marker behind")
	}
}

// On a Dot 4 with Fire OS kept, both slots are plain directories on userdata (one volume), so tight
// free space picks in-place. On a Dot 4 running TECHO5 only, slot b is mounted from system_a, so
// updates stay A/B whichever slot is booted.
func TestBrownieInstallPlanFireOSKeptVsTECHO5Only(t *testing.T) {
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
	freeAt = func(string) int64 { return 1 << 20 }
	mountedAt = func(string) bool { return false }

	// A gzip header and trailer reporting an unpacked size far larger than freeAt.
	tar := filepath.Join(dir, "x.tar.gz")
	if err := os.WriteFile(tar, []byte{0x1f, 0x8b, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0x7f}, 0o644); err != nil {
		t.Fatal(err)
	}

	// Fire OS kept: store and both slots share userdata's device, neither slot is a mount point.
	deviceOf = func(string) (uint64, bool) { return 1, true }
	for _, booted := range []string{"a", "b"} {
		if err := os.WriteFile(slotFile, []byte(booted+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if plan, _, _ := installPlan(tar); plan != planInPlace {
			t.Errorf("Fire OS kept (booted=%s): plan %v, want planInPlace", booted, plan)
		}
	}

	// TECHO5 only: slot b is mounted from system_a (another device), while slot a stays on userdata.
	deviceOf = func(p string) (uint64, bool) {
		if strings.HasSuffix(p, "slots/b") {
			return 9, true
		}
		return 1, true
	}
	for _, booted := range []string{"a", "b"} {
		if err := os.WriteFile(slotFile, []byte(booted+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if plan, _, _ := installPlan(tar); plan != planOtherSlot {
			t.Errorf("TECHO5 only by device (booted=%s): plan %v, want planOtherSlot", booted, plan)
		}
	}

	// A slot directory that is a mount point also keeps A/B even if device numbers match.
	deviceOf = func(string) (uint64, bool) { return 1, true }
	mountedAt = func(d string) bool { return strings.HasSuffix(d, "slots/b") }
	for _, booted := range []string{"a", "b"} {
		if err := os.WriteFile(slotFile, []byte(booted+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if plan, _, _ := installPlan(tar); plan != planOtherSlot {
			t.Errorf("TECHO5 only by mount point (booted=%s): plan %v, want planOtherSlot", booted, plan)
		}
	}
}
