//go:build !dot && !panel

package upload

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// On Shows and Spot, vendorwake.StoreDir matches layout.StateDir (/data/misc/techo5),
// and store readiness requires the store directory's parent to exist as a real
// directory rather than the Dot .techo5-store marker.
func TestOfferableAndRunNeedShowStoreParent(t *testing.T) {
	if vendorwake.StoreDir != layout.StateDir {
		t.Fatalf("vendorwake.StoreDir = %q, want layout.StateDir %q", vendorwake.StoreDir, layout.StateDir)
	}
	if vendorwake.StoreDir != "/data/misc/techo5" {
		t.Fatalf("vendorwake.StoreDir = %q, want /data/misc/techo5", vendorwake.StoreDir)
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
	currentBoard = func() string { return "cronos" }

	// Missing parent directory -> false.
	missingParent := filepath.Join(dir, "no-such-data", "techo5")
	vendorwake.StoreDir = missingParent
	if Offerable() {
		t.Error("offered when parent directory does not exist")
	}

	// Parent is a regular file -> false.
	fileParent := filepath.Join(dir, "file-parent")
	if err := os.WriteFile(fileParent, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	vendorwake.StoreDir = filepath.Join(fileParent, "techo5")
	if Offerable() {
		t.Error("offered when parent is a regular file")
	}

	// Parent is a real directory, store dir not yet created (no Dot marker) -> true.
	parent := filepath.Join(dir, "misc")
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(parent, "techo5")
	vendorwake.StoreDir = store
	if !Offerable() {
		t.Error("not offered when parent directory exists on Show/Spot")
	}

	// Parent is a symlink -> false.
	parentLink := filepath.Join(dir, "misc-link")
	if err := os.Symlink(parent, parentLink); err != nil {
		t.Fatal(err)
	}
	vendorwake.StoreDir = filepath.Join(parentLink, "techo5")
	if Offerable() {
		t.Error("offered when parent is a symlink")
	}

	// Store dir itself is a regular file -> false.
	if err := os.WriteFile(store, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	vendorwake.StoreDir = store
	if Offerable() {
		t.Error("offered when store path is a regular file")
	}
	if err := os.Remove(store); err != nil {
		t.Fatal(err)
	}

	// Store dir itself is a symlink -> false.
	realTarget := filepath.Join(dir, "other")
	if err := os.Mkdir(realTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realTarget, store); err != nil {
		t.Fatal(err)
	}
	if Offerable() {
		t.Error("offered when store path is a symlink")
	}
	if err := os.Remove(store); err != nil {
		t.Fatal(err)
	}

	// Store dir exists as a real directory with no .techo5-store marker -> true.
	if err := os.Mkdir(store, 0o755); err != nil {
		t.Fatal(err)
	}
	if !Offerable() {
		t.Error("not offered when store is a real directory without .techo5-store")
	}

	// Run refuses when parent does not exist and succeeds without a Dot marker when parent exists.
	withTempStagingRoot(t)
	img := buildValidSystemTar(t, "cronos", "7500123", "PS7500/123")
	ctx := context.Background()

	jobMissing := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))
	if _, err := Run(ctx, jobMissing, "cronos", missingParent, nil); !errors.Is(err, ErrStoreNotReady) {
		t.Fatalf("Run with missing parent = %v, want ErrStoreNotReady", err)
	}

	freshStore := filepath.Join(parent, "fresh-techo5")
	jobOK := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))
	if _, err := Run(ctx, jobOK, "cronos", freshStore, nil); err != nil {
		t.Fatalf("Run with existing parent and no Dot marker: %v", err)
	}
	if !vendorwake.Adopted(freshStore, "en-US") {
		t.Fatal("vendorwake.Adopted(freshStore, en-US) = false after Show adoption")
	}
}
