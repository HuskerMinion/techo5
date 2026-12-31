//go:build linux

package update

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/update/kernel"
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

// A file with several names (echod and its btbridge and ubiblock hard links in a Dot's slot) counts
// once: counting each name would credit an emptied slot with room it does not free.
func TestDirSizeCountsAHardLinkedFileOnce(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "usr", "local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "echod"), make([]byte, 7000), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"btbridge", "ubiblock"} {
		if err := os.Link(filepath.Join(bin, "echod"), filepath.Join(bin, n)); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "b"), []byte("xy"), 0o644)
	if got := dirSize(dir); got != 7002 {
		t.Errorf("dirSize %d, want 7002 (echod once, not once per name)", got)
	}
}

type oneStoreRig struct {
	dir      string
	root     string
	otherDir string
	tarSize  int64
	m        Manifest
	calls    func() string
	fetches  *atomic.Int32 // requests the fake release server answered
}

type oneStoreOpts struct {
	booted     string
	active     string // "" means omit the active file
	stateA     string
	stateB     string
	otherBytes int
	baseFree   int64
	failFetch  bool
}

func newOneStoreRig(t *testing.T, o oneStoreOpts) *oneStoreRig {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "techo5")
	if err := os.MkdirAll(filepath.Join(root, "slots", "a", "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "slots", "b", "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".techo5-store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if o.active != "" {
		if err := os.WriteFile(filepath.Join(root, "active"), []byte(o.active+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if o.stateA != "" {
		if err := os.WriteFile(filepath.Join(root, "slots", "a.state"), []byte(o.stateA+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if o.stateB != "" {
		if err := os.WriteFile(filepath.Join(root, "slots", "b.state"), []byte(o.stateB+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "slots", "a", "etc", "techo5-release"),
		[]byte("techo5 rootfs v1.6.41 built 2026-11-15T10:00Z, daemon techo5 v1.6.41\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "slots", "b", "etc", "techo5-release"),
		[]byte(release40+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if o.otherBytes > 0 {
		pad := make([]byte, o.otherBytes)
		if err := os.WriteFile(filepath.Join(root, "slots", "a", "rootfs.bin"), pad, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "slots", "b", "rootfs.bin"), pad, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sf := filepath.Join(dir, "slot")
	if err := os.WriteFile(sf, []byte(o.booted+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mounts := filepath.Join(dir, "mounts")
	if err := os.WriteFile(mounts, []byte("ubi0:userdata /store ubifs rw 0 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	callLog := filepath.Join(dir, "calls")
	tool := filepath.Join(dir, "slotctl")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\necho \"$@\" >> \""+callLog+"\"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Deterministic incompressible payload so gzipped size (~4120 B) and unpacked size (4096 B) are known.
	raw := make([]byte, 4096)
	var x uint32 = 1
	for i := range raw {
		x = x*1664525 + 1013904223
		raw[i] = byte(x >> 24)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	tarBytes := gz.Bytes()
	sum := sha256.Sum256(tarBytes)

	fetches := new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		if o.failFetch {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(tarBytes)
	}))
	t.Cleanup(srv.Close)

	set(t, &storeDir, dir)
	set(t, &rootfsDir, filepath.Join(dir, "rootfs"))
	set(t, &slotFile, sf)
	set(t, &slotctl, tool)
	set(t, &procMounts, mounts)
	set(t, &inPlaceBoard, true)
	set(t, &slotMargin, int64(1024))
	set(t, &kernel.Default.Dir, filepath.Join(dir, "kernel"))
	set(t, &mountedAt, func(string) bool { return false })

	slotA := filepath.Join(root, "slots", "a")
	slotB := filepath.Join(root, "slots", "b")
	startA := dirSize(slotA)
	startB := dirSize(slotB)
	baseFree := o.baseFree
	set(t, &freeAt, func(string) int64 {
		freed := (startA - dirSize(slotA)) + (startB - dirSize(slotB))
		return baseFree + freed
	})

	otherDir := slotB
	if o.booted == "b" {
		otherDir = slotA
	}
	return &oneStoreRig{
		dir:      dir,
		root:     root,
		otherDir: otherDir,
		tarSize:  int64(len(tarBytes)),
		m: Manifest{
			Version: "1.9.0",
			Rootfs: map[string]Binary{
				rootfsArch(): {
					URL:    srv.URL + "/techo5-rootfs.tar.gz",
					SHA256: hex.EncodeToString(sum[:]),
					Size:   int64(len(tarBytes)),
				},
			},
		},
		calls: func() string {
			b, _ := os.ReadFile(callLog)
			return strings.TrimSpace(string(b))
		},
		fetches: fetches,
	}
}

// On a one-store board (cannoli, brownie), when the download does not fit with both slots present
// but fits once the spare slot is emptied, the spare slot is emptied first and then the install runs.
func TestMakeRoomEmptiesOtherSlotThenInstalls(t *testing.T) {
	rig := newOneStoreRig(t, oneStoreOpts{
		booted:     "a",
		active:     "a",
		stateA:     "good",
		stateB:     "good",
		otherBytes: 12000,
		baseFree:   2000,
	})

	var logBuf bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(oldLogger) })

	if err := installRootfs(t.Context(), rig.m, nil, nil); err != nil {
		t.Fatalf("installRootfs failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "b")); !os.IsNotExist(err) {
		t.Errorf("other slot dir still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "b.state")); !os.IsNotExist(err) {
		t.Errorf("other slot state file still present: %v", err)
	}
	if got := otherSlotIn(rig.root, "a").State; got != "none" {
		t.Errorf("other slot state = %q, want none", got)
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "a", "rootfs.bin")); err != nil {
		t.Errorf("running slot was touched: %v", err)
	}
	if got := rig.calls(); !strings.HasPrefix(got, "install ") || strings.Count(got, "\n") != 0 {
		t.Errorf("slotctl calls = %q, want one install", got)
	}

	logs := logBuf.String()
	if strings.Count(logs, "to make room for the download") != 1 ||
		!strings.Contains(logs, "level=INFO") ||
		!strings.Contains(logs, "slot=b") ||
		!strings.Contains(logs, "release=v1.6.40") {
		t.Errorf("unexpected log output:\n%s", logs)
	}
}

// If the download fails after emptying the other slot, active stays on the running good slot and
// the emptied slot has no state file ("none"), so the device boots its running slot cleanly.
func TestMakeRoomFailedDownloadLeavesRunningSlotBootable(t *testing.T) {
	rig := newOneStoreRig(t, oneStoreOpts{
		booted:     "a",
		active:     "a",
		stateA:     "good",
		stateB:     "good",
		otherBytes: 12000,
		baseFree:   2000,
		failFetch:  true,
	})

	if err := installRootfs(t.Context(), rig.m, nil, nil); err == nil {
		t.Fatal("expected download error")
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "b")); !os.IsNotExist(err) {
		t.Errorf("other slot dir still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "b.state")); !os.IsNotExist(err) {
		t.Errorf("other slot state still present: %v", err)
	}
	active, err := os.ReadFile(filepath.Join(rig.root, "active"))
	if err != nil || strings.TrimSpace(string(active)) != "a" {
		t.Errorf("active = %q (%v), want a", string(active), err)
	}
	if st, err := slotState(rig.root, "a"); err != nil || st != "good" {
		t.Errorf("running slot state = %q (%v), want good", st, err)
	}
	if rig.calls() != "" {
		t.Errorf("slotctl ran on failed download: %q", rig.calls())
	}
}

// If emptying the other slot still would not leave need + slotMargin, keep today's error and touch nothing.
func TestMakeRoomStillNoRoomKeepsErrorAndTouchesNothing(t *testing.T) {
	t.Run("far short", func(t *testing.T) {
		rig := newOneStoreRig(t, oneStoreOpts{
			booted:     "a",
			active:     "a",
			stateA:     "good",
			stateB:     "good",
			otherBytes: 1000,
			baseFree:   2000,
		})
		err := installRootfs(t.Context(), rig.m, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "bytes free on") || !strings.Contains(err.Error(), "need") {
			t.Fatalf("got %v, want room error", err)
		}
		if _, err := os.Stat(filepath.Join(rig.root, "slots", "b", "rootfs.bin")); err != nil {
			t.Errorf("other slot was modified: %v", err)
		}
		if st, _ := slotState(rig.root, "b"); st != "good" {
			t.Errorf("other slot state = %q, want good", st)
		}
		if rig.calls() != "" {
			t.Errorf("slotctl ran: %q", rig.calls())
		}
	})

	t.Run("one byte short of margin", func(t *testing.T) {
		rig := newOneStoreRig(t, oneStoreOpts{
			booted:     "a",
			active:     "a",
			stateA:     "good",
			stateB:     "good",
			otherBytes: 4000,
			baseFree:   1000,
		})
		otherSz := dirSize(rig.otherDir)
		shortFree := rig.tarSize + slotMargin - otherSz - 1
		set(t, &freeAt, func(string) int64 { return shortFree })

		err := installRootfs(t.Context(), rig.m, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "bytes free on") {
			t.Fatalf("got %v, want room error", err)
		}
		if _, err := os.Stat(filepath.Join(rig.root, "slots", "b", "rootfs.bin")); err != nil {
			t.Errorf("other slot was modified: %v", err)
		}
		if rig.calls() != "" {
			t.Errorf("slotctl ran: %q", rig.calls())
		}
	})
}

// Never empty a slot that is active, booted, on trial, unidentifiable, on another volume, or on another board.
func TestMakeRoomRefusesUnsafeOtherSlot(t *testing.T) {
	cases := []struct {
		name  string
		opts  oneStoreOpts
		tweak func(t *testing.T, rig *oneStoreRig)
	}{
		{
			name: "other slot is active (booted a, active b)",
			opts: oneStoreOpts{booted: "a", active: "b", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000},
		},
		{
			name: "other slot is active (booted b, active a)",
			opts: oneStoreOpts{booted: "b", active: "a", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000},
		},
		{
			name: "active file missing",
			opts: oneStoreOpts{booted: "a", active: "", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000},
		},
		{
			name: "active slot unknown",
			opts: oneStoreOpts{booted: "a", active: "c", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000},
		},
		{
			name: "other slot on trial",
			opts: oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "trial 2", otherBytes: 12000, baseFree: 2000},
		},
		{
			name: "other slot on trial with zero tries",
			opts: oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "trial 0", otherBytes: 12000, baseFree: 2000},
		},
		{
			name: "other slot installing",
			opts: oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "installing", otherBytes: 12000, baseFree: 2000},
		},
		{
			name: "booted slot not good",
			opts: oneStoreOpts{booted: "a", active: "a", stateA: "trial 1", stateB: "good", otherBytes: 12000, baseFree: 2000},
		},
		{
			name: "booted slot cannot be identified",
			opts: oneStoreOpts{booted: "", active: "a", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000},
		},
		{
			name: "other slot on another filesystem",
			opts: oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000},
			tweak: func(t *testing.T, _ *oneStoreRig) {
				set(t, &deviceOf, func(p string) (uint64, bool) {
					if strings.HasSuffix(p, "slots/b") {
						return 9, true
					}
					return 1, true
				})
			},
		},
		{
			name: "inplace pending exists",
			opts: oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000},
			tweak: func(t *testing.T, rig *oneStoreRig) {
				if err := os.WriteFile(filepath.Join(rig.root, "inplace.pending"), []byte("slot=a\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "slot-volumes layout",
			opts: oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000},
			tweak: func(t *testing.T, rig *oneStoreRig) {
				if err := os.WriteFile(filepath.Join(rig.root, "slot-volumes"), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "inplace pending is a loop of links",
			opts: oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000},
			tweak: func(t *testing.T, rig *oneStoreRig) {
				p := filepath.Join(rig.root, "inplace.pending")
				if err := os.Symlink(p, p); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(rig.root, "inplace.tar.gz"), []byte("staged"), 0o644); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if _, err := os.Stat(filepath.Join(rig.root, "inplace.tar.gz")); err != nil {
						t.Errorf("staged tarball was swept although its marker may be there: %v", err)
					}
				})
			},
		},
		{
			name: "slot-volumes is a loop of links",
			opts: oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000},
			tweak: func(t *testing.T, rig *oneStoreRig) {
				p := filepath.Join(rig.root, "slot-volumes")
				if err := os.Symlink(p, p); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "other board unchanged",
			opts: oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000},
			tweak: func(t *testing.T, _ *oneStoreRig) {
				set(t, &inPlaceBoard, false)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newOneStoreRig(t, tc.opts)
			if tc.tweak != nil {
				tc.tweak(t, rig)
			}
			err := installRootfs(t.Context(), rig.m, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "bytes free on") || !strings.Contains(err.Error(), "need") {
				t.Fatalf("got %v, want today's room error", err)
			}
			for _, s := range []string{"a", "b"} {
				if _, err := os.Stat(filepath.Join(rig.root, "slots", s, "rootfs.bin")); err != nil {
					t.Errorf("slot %s was modified: %v", s, err)
				}
			}
			if rig.calls() != "" {
				t.Errorf("slotctl ran: %q", rig.calls())
			}
		})
	}

	t.Run("other slot is a symlink", func(t *testing.T) {
		rig := newOneStoreRig(t, oneStoreOpts{
			booted:     "a",
			active:     "a",
			stateA:     "good",
			stateB:     "good",
			otherBytes: 12000,
			baseFree:   2000,
		})
		outside := t.TempDir()
		sentinel := filepath.Join(outside, "keep")
		if err := os.WriteFile(sentinel, make([]byte, 12000), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(rig.otherDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, rig.otherDir); err != nil {
			t.Fatal(err)
		}
		set(t, &freeAt, func(string) int64 { return 2000 })

		err := installRootfs(t.Context(), rig.m, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "bytes free on") {
			t.Fatalf("got %v, want room error", err)
		}
		if _, err := os.Stat(sentinel); err != nil {
			t.Errorf("symlink target was touched: %v", err)
		}
		if _, err := os.Lstat(rig.otherDir); err != nil {
			t.Errorf("symlink slot entry was removed: %v", err)
		}
	})
}

// Refuse if anything is mounted at or under the other slot, and fail closed if procMounts cannot be
// read or parsed.
func TestMakeRoomRefusesMountsAndUnreadableMountTable(t *testing.T) {
	esc := func(p string) string {
		return strings.ReplaceAll(p, " ", `\040`)
	}
	cases := []struct {
		name  string
		write func(rig *oneStoreRig) (path string, content []byte, create bool)
	}{
		{
			name: "mount at the slot",
			write: func(rig *oneStoreRig) (string, []byte, bool) {
				return filepath.Join(rig.dir, "mounts"),
					[]byte("ubi0:system_b " + esc(rig.otherDir) + " ubifs rw 0 0\n"), true
			},
		},
		{
			name: "mount under the slot",
			write: func(rig *oneStoreRig) (string, []byte, bool) {
				return filepath.Join(rig.dir, "mounts"),
					[]byte("proc " + esc(rig.otherDir) + "/proc proc rw 0 0\n"), true
			},
		},
		{
			name: "escaped space mount under the slot",
			write: func(rig *oneStoreRig) (string, []byte, bool) {
				return filepath.Join(rig.dir, "mounts"),
					[]byte("tmpfs " + esc(rig.otherDir) + `/sub\040dir tmpfs rw 0 0` + "\n"), true
			},
		},
		{
			name: "missing mount table fails closed",
			write: func(rig *oneStoreRig) (string, []byte, bool) {
				return filepath.Join(rig.dir, "no-such-mounts"), nil, false
			},
		},
		{
			name: "empty mount table fails closed",
			write: func(rig *oneStoreRig) (string, []byte, bool) {
				return filepath.Join(rig.dir, "mounts"), nil, true
			},
		},
		{
			name: "malformed mount table fails closed",
			write: func(rig *oneStoreRig) (string, []byte, bool) {
				return filepath.Join(rig.dir, "mounts"), []byte("brokenline\n"), true
			},
		},
		{
			name: "NUL escape in mount table fails closed",
			write: func(rig *oneStoreRig) (string, []byte, bool) {
				return filepath.Join(rig.dir, "mounts"), []byte(`tmpfs /foo\000bar tmpfs rw 0 0` + "\n"), true
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newOneStoreRig(t, oneStoreOpts{
				booted:     "a",
				active:     "a",
				stateA:     "good",
				stateB:     "good",
				otherBytes: 12000,
				baseFree:   2000,
			})
			mp, content, create := tc.write(rig)
			if create {
				if err := os.WriteFile(mp, content, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			set(t, &procMounts, mp)

			err := installRootfs(t.Context(), rig.m, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "bytes free on") {
				t.Fatalf("got %v, want room error", err)
			}
			if _, err := os.Stat(filepath.Join(rig.root, "slots", "b", "rootfs.bin")); err != nil {
				t.Errorf("other slot was modified: %v", err)
			}
			if st, _ := slotState(rig.root, "b"); st != "good" {
				t.Errorf("other slot state = %q, want good", st)
			}
			if rig.calls() != "" {
				t.Errorf("slotctl ran: %q", rig.calls())
			}
		})
	}

	// A mount on a sibling path sharing the slot's prefix (slots/b-other) must not block emptying slots/b.
	t.Run("sibling prefix mount does not block", func(t *testing.T) {
		rig := newOneStoreRig(t, oneStoreOpts{
			booted:     "a",
			active:     "a",
			stateA:     "good",
			stateB:     "good",
			otherBytes: 12000,
			baseFree:   2000,
		})
		mp := filepath.Join(rig.dir, "mounts")
		line := "ubi0:userdata /store ubifs rw 0 0\ntmpfs " + esc(rig.otherDir) + "-other tmpfs rw 0 0\n"
		if err := os.WriteFile(mp, []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
		set(t, &procMounts, mp)

		if err := installRootfs(t.Context(), rig.m, nil, nil); err != nil {
			t.Fatalf("installRootfs failed: %v", err)
		}
		if _, err := os.Stat(rig.otherDir); !os.IsNotExist(err) {
			t.Errorf("other slot was not emptied: %v", err)
		}
	})
}

// When the store already has room for the download, nothing is emptied beforehand.
func TestMakeRoomBoardWithRoomTouchesNothing(t *testing.T) {
	rig := newOneStoreRig(t, oneStoreOpts{
		booted:     "a",
		active:     "a",
		stateA:     "good",
		stateB:     "good",
		otherBytes: 12000,
		baseFree:   20000,
	})

	if err := installRootfs(t.Context(), rig.m, nil, nil); err != nil {
		t.Fatalf("installRootfs failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "b", "rootfs.bin")); err != nil {
		t.Errorf("other slot was emptied even though store had room: %v", err)
	}
	if st, _ := slotState(rig.root, "b"); st != "good" {
		t.Errorf("other slot state = %q, want good", st)
	}
	if got := rig.calls(); !strings.HasPrefix(got, "install ") {
		t.Errorf("slotctl calls = %q, want install", got)
	}
}

// Symmetric check: booted on slot b with a bad slot a empties slot a and installs.
func TestMakeRoomFromSlotBWithBadSlotA(t *testing.T) {
	rig := newOneStoreRig(t, oneStoreOpts{
		booted:     "b",
		active:     "b",
		stateA:     "bad",
		stateB:     "good",
		otherBytes: 12000,
		baseFree:   2000,
	})

	if err := installRootfs(t.Context(), rig.m, nil, nil); err != nil {
		t.Fatalf("installRootfs failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "a")); !os.IsNotExist(err) {
		t.Errorf("slot a still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "a.state")); !os.IsNotExist(err) {
		t.Errorf("slot a state still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "b", "rootfs.bin")); err != nil {
		t.Errorf("running slot b was touched: %v", err)
	}
	if got := rig.calls(); !strings.HasPrefix(got, "install ") {
		t.Errorf("slotctl calls = %q, want install", got)
	}
}

// removeOneFS removes symlinks inside the slot without ever following them outside the tree.
func TestRemoveOneFSNeverFollowsSymlink(t *testing.T) {
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep")
	if err := os.WriteFile(keep, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	slot := filepath.Join(t.TempDir(), "slot")
	if err := os.MkdirAll(filepath.Join(slot, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(slot, "sub", "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(slot, "sub", "link")); err != nil {
		t.Fatal(err)
	}
	if err := removeOneFS(slot); err != nil {
		t.Fatalf("removeOneFS: %v", err)
	}
	if _, err := os.Stat(slot); !os.IsNotExist(err) {
		t.Errorf("slot still exists: %v", err)
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "precious" {
		t.Errorf("outside file changed: %q (%v)", string(got), err)
	}
}

// What UBIFS gives back can be less than the emptied slot's size: the download starts only if the
// free space measured afterwards covers it and the margin.
func TestMakeRoomRechecksMeasuredFreeWithMargin(t *testing.T) {
	rig := newOneStoreRig(t, oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000})
	// Free space reads 2000 before and only tarSize+100 after the slot is emptied, short of the margin.
	set(t, &freeAt, func(string) int64 {
		if _, err := os.Lstat(rig.otherDir); err != nil {
			return rig.tarSize + 100
		}
		return 2000
	})
	err := installRootfs(t.Context(), rig.m, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "after emptying the other slot") {
		t.Fatalf("got %v, want the after-emptying room error", err)
	}
	if n := rig.fetches.Load(); n != 0 {
		t.Errorf("the download started: %d requests", n)
	}
	if rig.calls() != "" {
		t.Errorf("slotctl ran: %q", rig.calls())
	}
}

// An update already canceled leaves the spare slot where it is.
func TestMakeRoomCanceledKeepsOtherSlot(t *testing.T) {
	rig := newOneStoreRig(t, oneStoreOpts{booted: "a", active: "a", stateA: "good", stateB: "good", otherBytes: 12000, baseFree: 2000})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := installRootfs(ctx, rig.m, nil, nil); err == nil {
		t.Fatal("a canceled update succeeded")
	}
	if _, err := os.Stat(filepath.Join(rig.otherDir, "rootfs.bin")); err != nil {
		t.Errorf("the spare slot was emptied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rig.root, "slots", "b.state")); err != nil {
		t.Errorf("the spare slot's state was removed: %v", err)
	}
	if n := rig.fetches.Load(); n != 0 {
		t.Errorf("a canceled update fetched: %d requests", n)
	}
}

// The refusal for an old boot_b names the tool that takes this board: update-boot.py takes only some.
func TestANewBootBPerBoard(t *testing.T) {
	set(t, &inPlaceSuffix, inPlaceSuffix)
	set(t, &withClock, false)
	for _, test := range []struct {
		suffix string
		clock  bool
		want   string
	}{
		{"-cannoli", false, "update-boot.py"},
		{"-brownie", false, "update-boot.py"},
		{"-brownie", true, "install-ganache.py"},
		{"-laser", false, "install-laser.py"},
		{"-crumpet", false, "install-crumpet.py"},
		{"-doebrite", false, "install-doebrite.py"},
		{"-churro", false, "open an issue"},
	} {
		inPlaceSuffix, withClock = test.suffix, test.clock
		got := needsNewBootB().Error()
		if !strings.Contains(got, test.want) || (test.want != "update-boot.py" && strings.Contains(got, "update-boot")) {
			t.Errorf("%s, clock %v: %q, want %s", test.suffix, test.clock, got, test.want)
		}
		if offers := strings.Contains(got, "volumes of their own"); offers != (test.suffix == "-cannoli" || test.suffix == "-brownie") {
			t.Errorf("%s: offers volumes %v: %q", test.suffix, offers, got)
		}
		t.Log(got)
	}
}
