//go:build dot

package upload

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
)

// On Dots, the store is /store/techo5 and must be a real directory holding the
// .techo5-store marker (as boot.sh and the Dot adopt script require) before
// Offerable or Run accepts it.
func TestOfferableAndRunNeedDotStoreMarker(t *testing.T) {
	if vendorwake.StoreDir != "/store/techo5" {
		t.Fatalf("vendorwake.StoreDir = %q, want /store/techo5", vendorwake.StoreDir)
	}

	dir := t.TempDir()
	hPath := filepath.Join(dir, "pryon_stream")
	ePath := filepath.Join(dir, "vendorwake-exec")
	for _, p := range []string{hPath, ePath} {
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldHelper, oldExec, oldBoard, oldStore := helperPath, execPath, currentBoard, vendorwake.StoreDir
	t.Cleanup(func() {
		helperPath, execPath, currentBoard, vendorwake.StoreDir = oldHelper, oldExec, oldBoard, oldStore
	})
	helperPath, execPath = hPath, ePath
	currentBoard = func() string { return "biscuit" }
	real := filepath.Join(dir, "store", "techo5")

	vendorwake.StoreDir = real
	if Offerable() {
		t.Error("offered with no store directory at all")
	}
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if Offerable() {
		t.Error("offered with a store directory but no .techo5-store marker (store not mounted)")
	}
	if err := os.Mkdir(filepath.Join(real, ".techo5-store"), 0o755); err != nil {
		t.Fatal(err)
	}
	if Offerable() {
		t.Error("offered with a directory where the marker should be")
	}
	if err := os.Remove(filepath.Join(real, ".techo5-store")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "marker"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "marker"), filepath.Join(real, ".techo5-store")); err != nil {
		t.Fatal(err)
	}
	if Offerable() {
		t.Error("offered with the marker a symlink")
	}
	if err := os.Remove(filepath.Join(real, ".techo5-store")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, ".techo5-store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !Offerable() {
		t.Error("not offered with the store and its marker there")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	vendorwake.StoreDir = link
	if Offerable() {
		t.Error("offered with the store directory a symlink")
	}

	// Run also refuses a Dot store without the .techo5-store marker.
	withTempStagingRoot(t)
	unmarked := t.TempDir()
	img := buildValidSystemTar(t, "biscuit", "7500123", "PS7500/123")
	ctx := context.Background()
	job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))
	if _, err := Run(ctx, job, "biscuit", unmarked, nil); !errors.Is(err, ErrStoreNotReady) {
		t.Fatalf("Run without Dot marker = %v, want ErrStoreNotReady", err)
	}
}
