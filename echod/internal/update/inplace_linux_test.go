//go:build linux

package update

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mb = 1 << 20

func TestChooseSlotPlan(t *testing.T) {
	cases := []struct {
		name      string
		inPlace   bool
		avail, un int64
		want      slotPlan
	}{
		{"cannoli, other slot fits", true, 200 * mb, 90 * mb, planOtherSlot},
		{"cannoli, one slot's room only (70 MB free, 87 MB slot)", true, 70 * mb, 90 * mb, planInPlace},
		{"cannoli, exactly what is needed", true, need(90 * mb), 90 * mb, planOtherSlot},
		{"cannoli, one byte short", true, need(90*mb) - 1, 90 * mb, planInPlace},
		{"other boards never go in place", false, 1, 90 * mb, planOtherSlot},
		{"size unknown: A/B as ever", true, 1, 0, planOtherSlot},
	}
	for _, c := range cases {
		if got := chooseSlotPlan(c.inPlace, c.avail, c.un); got != c.want {
			t.Errorf("%s: plan %d, want %d", c.name, got, c.want)
		}
	}
}

func TestInPlaceRoom(t *testing.T) {
	old := inPlaceSuffix
	t.Cleanup(func() { inPlaceSuffix = old })

	// The first unit: 70 MB free, a slot of 87 MB, a tarball of about 40 MB, a tree of 90 MB.
	if err := inPlaceRoom(70*mb, 87*mb, 40*mb, 90*mb); err != nil {
		t.Errorf("the first unit's numbers were refused: %v", err)
	}
	// No room for the tarball itself.
	if err := inPlaceRoom(45*mb, 87*mb, 40*mb, 90*mb); err == nil {
		t.Error("a tarball that leaves no room was accepted")
	}
	// A tree that cannot fit even in the emptied slot names the device's own guide.
	inPlaceSuffix = "-cannoli"
	err := inPlaceRoom(70*mb, 87*mb, 40*mb, 140*mb)
	if err == nil || !strings.Contains(err.Error(), "docs/install-cannoli.md") || strings.Contains(err.Error(), "install-brownie.md") {
		t.Errorf("cannoli oversized tree gave %v", err)
	}
	inPlaceSuffix = "-brownie"
	err = inPlaceRoom(70*mb, 87*mb, 40*mb, 140*mb)
	if err == nil || !strings.Contains(err.Error(), "docs/install-brownie.md") || !strings.Contains(err.Error(), "\"TECHO5 only\"") || strings.Contains(err.Error(), "install-cannoli.md") {
		t.Errorf("brownie oversized tree gave %v", err)
	}
}

func TestGzipUnpackedSize(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(make([]byte, 12345))
	zw.Close()
	p := filepath.Join(t.TempDir(), "x.tar.gz")
	os.WriteFile(p, buf.Bytes(), 0o644)
	if got := gzipUnpackedSize(p); got != 12345 {
		t.Errorf("size %d, want 12345", got)
	}
	os.WriteFile(p, []byte("not gzip at all, not at all"), 0o644)
	if got := gzipUnpackedSize(p); got != 0 {
		t.Errorf("a non-gzip file gave %d", got)
	}
}

func TestNoRoomGuidePerBoard(t *testing.T) {
	oldBoard, oldSuffix := inPlaceBoard, inPlaceSuffix
	t.Cleanup(func() { inPlaceBoard, inPlaceSuffix = oldBoard, oldSuffix })

	inPlaceBoard, inPlaceSuffix = true, "-cannoli"
	if g := noRoomGuide(); !strings.Contains(g, "install-cannoli.md") || strings.Contains(g, "brownie") || strings.Contains(g, "athena") {
		t.Errorf("cannoli's guide: %q", g)
	}
	inPlaceBoard, inPlaceSuffix = true, "-brownie"
	if g := noRoomGuide(); !strings.Contains(g, "install-brownie.md") || !strings.Contains(g, "\"TECHO5 only\"") || strings.Contains(g, "cannoli") || strings.Contains(g, "athena") {
		t.Errorf("brownie's guide: %q", g)
	}
	inPlaceBoard = false
	if g := noRoomGuide(); !strings.Contains(g, "install-athena.md") || strings.Contains(g, "cannoli") || strings.Contains(g, "brownie") {
		t.Errorf("the others' guide: %q", g)
	}
}

// Without the ramdisk's flag nothing is staged and the slot is left alone, naming this board's guide.
func TestInPlaceNeedsTheRamdisk(t *testing.T) {
	oldFlag, oldSuffix := inPlaceFlag, inPlaceSuffix
	inPlaceFlag = filepath.Join(t.TempDir(), "absent")
	t.Cleanup(func() { inPlaceFlag, inPlaceSuffix = oldFlag, oldSuffix })

	inPlaceSuffix = "-cannoli"
	err := installInPlace(t.Context(), "/nonexistent", 1, nil)
	if err == nil || !strings.Contains(err.Error(), "boot_b") ||
		!strings.Contains(err.Error(), "docs/install-cannoli.md") ||
		!strings.Contains(err.Error(), "Updates with Fire OS kept") ||
		strings.Contains(err.Error(), "install-brownie.md") {
		t.Errorf("cannoli got %v", err)
	}

	inPlaceSuffix = "-brownie"
	err = installInPlace(t.Context(), "/nonexistent", 1, nil)
	if err == nil || !strings.Contains(err.Error(), "boot_b") ||
		!strings.Contains(err.Error(), "docs/install-brownie.md") ||
		!strings.Contains(err.Error(), "Updates with Fire OS kept (in place)") ||
		!strings.Contains(err.Error(), "\"TECHO5 only\"") ||
		strings.Contains(err.Error(), "install-cannoli.md") {
		t.Errorf("brownie got %v", err)
	}
}

func TestSweepStaleInPlace(t *testing.T) {
	dir := t.TempDir()
	old := storeDir
	storeDir = dir
	t.Cleanup(func() { storeDir = old })
	tar := filepath.Join(dir, "inplace.tar.gz")
	os.WriteFile(tar, []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "inplace.pending"), []byte("slot=a\n"), 0o644)
	sweepStaleInPlace()
	if _, err := os.Stat(tar); err != nil {
		t.Error("a tarball with a marker was removed")
	}
	os.Remove(filepath.Join(dir, "inplace.pending"))
	sweepStaleInPlace()
	if _, err := os.Stat(tar); err == nil {
		t.Error("a tarball without a marker stayed")
	}
}

// The tarball is downloaded inside the store on the in-place board, so that staging is a rename.
func TestTarballDirIsInsideTheStore(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "techo5"), 0o755)
	os.WriteFile(filepath.Join(dir, "techo5", ".techo5-store"), nil, 0o644)
	oldStore, oldBoard := storeDir, inPlaceBoard
	storeDir = dir
	t.Cleanup(func() { storeDir, inPlaceBoard = oldStore, oldBoard })
	inPlaceBoard = true
	if got, want := tarballDir(), filepath.Join(dir, "techo5", "incoming"); got != want {
		t.Errorf("tarballDir %q, want %q", got, want)
	}
	inPlaceBoard = false
	if got := tarballDir(); got != rootfsDir {
		t.Errorf("another board: %q, want %q", got, rootfsDir)
	}
}

// A slot on a volume of its own (another device) is never replaced in place.
func TestOneVolume(t *testing.T) {
	old := deviceOf
	t.Cleanup(func() { deviceOf = old })
	dev := map[string]uint64{"/s": 1, "/s/slots/a": 1, "/s/slots/b": 1}
	deviceOf = func(p string) (uint64, bool) { d, ok := dev[p]; return d, ok }
	if !oneVolume("/s", "/s/slots/a", "/s/slots/b") {
		t.Error("one filesystem refused")
	}
	oldM := mountedAt
	t.Cleanup(func() { mountedAt = oldM })
	mountedAt = func(d string) bool { return d == "/s/slots/b" }
	if oneVolume("/s", "/s/slots/a", "/s/slots/b") {
		t.Error("a slot dir that is a mount point was taken as one volume")
	}
	mountedAt = func(string) bool { return false }
	dev["/s/slots/b"] = 2
	if oneVolume("/s", "/s/slots/a", "/s/slots/b") {
		t.Error("a slot volume of its own was taken as one filesystem")
	}
	delete(dev, "/s/slots/b")
	if oneVolume("/s", "/s/slots/a", "/s/slots/b") {
		t.Error("an unknown device was taken as the same")
	}
}

func TestInstallPlanKeepsABOnSlotVolumes(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "techo5")
	os.MkdirAll(filepath.Join(root, "slots", "a"), 0o755)
	os.MkdirAll(filepath.Join(root, "slots", "b"), 0o755)
	os.WriteFile(filepath.Join(root, ".techo5-store"), nil, 0o644)
	oldS, oldB, oldD := storeDir, inPlaceBoard, deviceOf
	oldF, oldFree := slotFile, freeAt
	freeAt = func(string) int64 { return 1 << 20 }
	slotFile = filepath.Join(dir, "slot")
	os.WriteFile(slotFile, []byte("a\n"), 0o644)
	storeDir, inPlaceBoard = dir, true
	t.Cleanup(func() { storeDir, inPlaceBoard, deviceOf, slotFile, freeAt = oldS, oldB, oldD, oldF, oldFree })
	// A gzip file that says it unpacks to 4 GiB less one: far more than any room, so the plan would be in place.
	tar := filepath.Join(dir, "x.tar.gz")
	os.WriteFile(tar, []byte{0x1f, 0x8b, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0x7f}, 0o644)
	deviceOf = func(p string) (uint64, bool) {
		if strings.HasSuffix(p, "slots/b") {
			return 9, true
		}
		return 1, true
	}
	if plan, _, _ := installPlan(tar); plan != planOtherSlot {
		t.Errorf("slot volumes: plan %v, want the A/B install", plan)
	}
	deviceOf = func(string) (uint64, bool) { return 1, true }
	if plan, _, _ := installPlan(tar); plan != planInPlace {
		t.Errorf("one filesystem: plan %v, want in place", plan)
	}
}

// dirSize is the apparent size, not allocated blocks.
func TestDirSizeIsApparent(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), make([]byte, 5000), 0o644)
	os.WriteFile(filepath.Join(dir, "b"), []byte("xy"), 0o644)
	if got := dirSize(dir); got != 5002 {
		t.Errorf("dirSize %d, want 5002", got)
	}
}
