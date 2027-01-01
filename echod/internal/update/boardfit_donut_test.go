//go:build linux && dot && donut

package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeRootfs writes a root filesystem tarball with these entries, all empty files.
func writeRootfs(t *testing.T, names ...string) string {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for _, n := range names {
		if err := w.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "rootfs.tar.gz")
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// The Dot 3's 2019 refresh takes only a root filesystem that names it; the 2018 one takes any of its build.
func TestTheCrumpetWantsARootfsMadeForItToo(t *testing.T) {
	set(t, &inPlaceBoard, inPlaceBoard)
	set(t, &inPlaceSuffix, inPlaceSuffix)
	set(t, &deltaBoard, deltaBoard)
	set(t, &memFloor, memFloor)
	set(t, &fsRatio, fsRatio)
	set(t, &markedBoard, "")

	before := []string{"./etc/inittab", "./etc/techo5/boot.sh", "./usr/local/bin/echod"}
	old := writeRootfs(t, before...)
	other := writeRootfs(t, append(before, "./etc/techo5/boards/crumpet2", "./etc/techo5/boards")...)
	both := writeRootfs(t, append(before, "./etc/techo5/boards/crumpet")...)
	plain := writeRootfs(t, "etc/techo5/boards/crumpet")

	set(t, &creditShare, creditShare)
	inPlaceForCrumpet(false)
	if err := tarballServes(old, "v1.0.113"); err != nil {
		t.Errorf("the 2018 Dot 3 refuses its own build's root filesystem: %v", err)
	}

	inPlaceForCrumpet(true)
	for _, p := range []string{both, plain} {
		if err := tarballServes(p, "v1.0.114"); err != nil {
			t.Errorf("one that names the crumpet is refused: %v", err)
		}
	}
	for _, p := range []string{old, other} {
		err := tarballServes(p, "v1.0.113")
		if err == nil || !strings.Contains(err.Error(), "v1.0.113 does not support this device (crumpet)") {
			t.Errorf("one that does not name the crumpet: %v", err)
		}
	}

	b, err := os.ReadFile(both)
	if err != nil {
		t.Fatal(err)
	}
	cut := filepath.Join(t.TempDir(), "cut.tar.gz")
	if err := os.WriteFile(cut, b[:len(b)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{cut, filepath.Join(t.TempDir(), "none.tar.gz")} {
		if tarballServes(p, "v1.0.113") == nil {
			t.Errorf("%s cannot be read and was taken", filepath.Base(p))
		}
	}
}

// A root filesystem that is not for this device is dropped before slotctl hears of it, and the previous
// release stays in the other slot; told by a delta's index, not even the tarball is fetched.
func TestARootfsForAnotherBoardIsNotInstalled(t *testing.T) {
	for name, byDelta := range map[string]bool{"tarball": false, "delta": true} {
		t.Run(name, func(t *testing.T) {
			rig := newDeltaRig(t, "v1.9.0")
			set(t, &deltaBoard, byDelta)
			set(t, &markedBoard, "crumpet")
			fetched := false
			err := installRootfs(t.Context(), rig.m, func(float32) { fetched = true }, nil)
			if err == nil || !strings.Contains(err.Error(), "does not support this device (crumpet)") {
				t.Fatalf("installed: %v", err)
			}
			if fetched == byDelta {
				t.Errorf("fetched the files: %v", fetched)
			}
			if c := rig.calls(); c != "" {
				t.Errorf("slotctl was called: %q", c)
			}
			if left, _ := filepath.Glob(filepath.Join(tarballDir(), "techo5-rootfs-*")); len(left) > 0 {
				t.Errorf("the tarball was kept: %v", left)
			}
			if b, _ := os.ReadFile(filepath.Join(rig.root, "slots", "b", "etc", "techo5-release")); strings.TrimSpace(string(b)) != release40 {
				t.Errorf("slot b holds %q, want the previous release", b)
			}
		})
	}
}
