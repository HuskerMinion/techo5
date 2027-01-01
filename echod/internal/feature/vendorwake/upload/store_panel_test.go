//go:build panel

package upload

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
)

// The Panel never offers vendor wake adoption and refuses Run.
func TestPanelNeverOffersOrRunsUpload(t *testing.T) {
	if vendorwake.StoreDir != "" {
		t.Fatalf("vendorwake.StoreDir = %q, want empty on panel", vendorwake.StoreDir)
	}

	dir := t.TempDir()
	hPath := filepath.Join(dir, "pryon_stream")
	ePath := filepath.Join(dir, "vendorwake-exec")
	for _, p := range []string{hPath, ePath} {
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	store := filepath.Join(dir, "store")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, ".techo5-store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	oldHelper, oldExec, oldBoard, oldStore := helperPath, execPath, currentBoard, vendorwake.StoreDir
	t.Cleanup(func() {
		helperPath, execPath, currentBoard, vendorwake.StoreDir = oldHelper, oldExec, oldBoard, oldStore
	})
	helperPath, execPath = hPath, ePath
	currentBoard = func() string { return "cronos" }
	vendorwake.StoreDir = store

	if Offerable() {
		t.Fatal("Offerable() = true on panel build, want false")
	}

	withTempStagingRoot(t)
	img := buildValidSystemTar(t, "cronos", "7500123", "PS7500/123")
	ctx := context.Background()
	job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))
	if _, err := Run(ctx, job, "cronos", store, nil); !errors.Is(err, ErrStoreNotReady) {
		t.Fatalf("Run on panel = %v, want ErrStoreNotReady", err)
	}
}
