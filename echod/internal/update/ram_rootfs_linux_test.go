//go:build linux

package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ramRootfsRig(t *testing.T, booted string, baseFree int64, failFetch bool) (*oneStoreRig, string) {
	t.Helper()
	rig := newOneStoreRig(t, oneStoreOpts{
		booted: booted, active: booted, stateA: "good", stateB: "good",
		otherBytes: 12000, baseFree: baseFree, failFetch: failFetch,
	})
	if err := os.WriteFile(filepath.Join(rig.root, "slot-volumes"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	b := filepath.Join(rig.root, "slots", "b")
	set(t, &inPlaceSuffix, "-brownie")
	set(t, &mountedAt, func(p string) bool { return p == b })
	set(t, &deviceOf, func(p string) (uint64, bool) {
		if p == b {
			return 2, true
		}
		return 1, true
	})
	dir := t.TempDir()
	set(t, &ramRootfsDir, dir)
	set(t, &ramRootfsCapacity, func(string) (int64, int64, error) {
		return 200 << 20, 350 << 20, nil
	})
	return rig, dir
}

func TestRAMRootfsFallback(t *testing.T) {
	for _, booted := range []string{"a", "b"} {
		t.Run(booted, func(t *testing.T) {
			rig, dir := ramRootfsRig(t, booted, 2000, false)
			if err := installRootfs(t.Context(), rig.m, nil, nil); err != nil {
				t.Fatal(err)
			}
			if got := rig.calls(); !strings.HasPrefix(got, "install "+dir+"/techo5-rootfs-") || strings.Contains(got, "\n") {
				t.Errorf("slotctl calls = %q; want one install from RAM", got)
			}
			for _, name := range []string{"a", "b"} {
				if _, err := os.Stat(filepath.Join(rig.root, "slots", name, "rootfs.bin")); err != nil {
					t.Errorf("slot %s was emptied before slotctl: %v", name, err)
				}
			}
			assertRAMRootfsClean(t, dir)
		})
	}
}

func TestRAMRootfsClearsAnEarlierTry(t *testing.T) {
	rig, dir := ramRootfsRig(t, "a", 2000, false)
	left := filepath.Join(dir, "techo5-rootfs-123")
	if err := os.Mkdir(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "techo5-rootfs-v1.tar.gz.part"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := installRootfs(t.Context(), rig.m, nil, nil); err != nil {
		t.Fatal(err)
	}
	assertRAMRootfsClean(t, dir)
}

func TestRAMRootfsPrefersFlash(t *testing.T) {
	rig, dir := ramRootfsRig(t, "a", 100000, false)
	set(t, &ramRootfsCapacity, func(string) (int64, int64, error) {
		t.Fatal("RAM probed although the download fits on flash")
		return 0, 0, nil
	})
	if err := installRootfs(t.Context(), rig.m, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := rig.calls(); !strings.HasPrefix(got, "install "+filepath.Join(rig.root, "incoming")+"/") {
		t.Errorf("slotctl calls = %q; want flash staging", got)
	}
	assertRAMRootfsClean(t, dir)
}

func TestRAMRootfsRefusesLowMemoryBeforeFetch(t *testing.T) {
	rig, dir := ramRootfsRig(t, "a", 2000, false)
	set(t, &ramRootfsCapacity, func(string) (int64, int64, error) {
		return 200 << 20, ramRootfsReserve, nil
	})
	err := installRootfs(t.Context(), rig.m, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "RAM staging unavailable") {
		t.Fatalf("expected a memory refusal, got %v", err)
	}
	if rig.fetches.Load() != 0 || rig.calls() != "" {
		t.Error("download or slotctl ran despite the memory refusal")
	}
	assertRAMRootfsClean(t, dir)
}

func TestRAMRootfsFailureCleanup(t *testing.T) {
	rig, dir := ramRootfsRig(t, "a", 2000, true)
	if err := installRootfs(t.Context(), rig.m, nil, nil); err == nil {
		t.Fatal("expected download failure")
	}
	if got := rig.calls(); got != "" {
		t.Errorf("slotctl ran after a failed download: %q", got)
	}
	assertRAMRootfsClean(t, dir)
}

func TestRAMRootfsRechecksLayout(t *testing.T) {
	rig, dir := ramRootfsRig(t, "a", 2000, false)
	err := installRootfs(t.Context(), rig.m, func(p float32) {
		if p >= 1 {
			if err := os.WriteFile(filepath.Join(rig.root, "active"), []byte("b\n"), 0o644); err != nil {
				t.Error(err)
			}
		}
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "RAM-staged rootfs requires separate A/B slots") {
		t.Fatalf("expected layout refusal, got %v", err)
	}
	if rig.calls() != "" {
		t.Error("slotctl ran after active slot changed")
	}
	assertRAMRootfsClean(t, dir)
}

func TestRAMRootfsLayoutRefusals(t *testing.T) {
	cases := []struct {
		name   string
		change func(*testing.T, *oneStoreRig)
	}{
		{"marker missing", func(t *testing.T, rig *oneStoreRig) {
			if err := os.Remove(filepath.Join(rig.root, "slot-volumes")); err != nil {
				t.Fatal(err)
			}
		}},
		{"mount absent", func(t *testing.T, _ *oneStoreRig) {
			set(t, &mountedAt, func(string) bool { return false })
		}},
		{"one volume", func(t *testing.T, _ *oneStoreRig) {
			set(t, &deviceOf, func(string) (uint64, bool) { return 1, true })
		}},
		{"unknown device", func(t *testing.T, _ *oneStoreRig) {
			set(t, &deviceOf, func(string) (uint64, bool) { return 0, false })
		}},
		{"in-place pending", func(t *testing.T, rig *oneStoreRig) {
			if err := os.WriteFile(filepath.Join(rig.root, "inplace.pending"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"running trial", func(t *testing.T, rig *oneStoreRig) {
			if err := os.WriteFile(filepath.Join(rig.root, "slots", "a.state"), []byte("trial 1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"other board", func(t *testing.T, _ *oneStoreRig) {
			set(t, &inPlaceSuffix, "-cannoli")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rig, _ := ramRootfsRig(t, "a", 2000, false)
			c.change(t, rig)
			if ramRootfsLayoutOK() {
				t.Fatal("unsafe or unsupported layout accepted")
			}
		})
	}
}

func TestRAMRootfsRoom(t *testing.T) {
	size := int64(45 << 20)
	cases := []struct {
		name            string
		free, available int64
		ok              bool
	}{
		{"fits both", size + slotMargin, size + ramRootfsReserve, true},
		{"tmpfs short", size + slotMargin - 1, 350 << 20, false},
		{"RAM short", 200 << 20, size + ramRootfsReserve - 1, false},
		{"unknown tmpfs", -1, 350 << 20, false},
		{"unknown RAM", 200 << 20, -1, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := ramRootfsRoom(size, c.free, c.available); (err == nil) != c.ok {
				t.Errorf("room result %v; want OK=%v", err, c.ok)
			}
		})
	}
}

func assertRAMRootfsClean(t *testing.T, dir string) {
	t.Helper()
	if names, err := os.ReadDir(dir); err != nil || len(names) != 0 {
		t.Errorf("RAM staging was not removed: %v (%v)", names, err)
	}
}
