//go:build linux && dot && cannoli && !brownie && !churro && !laser

package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Echo Dot 5th gen (cannoli, -tags dot,cannoli) keeps its own in-place update path and guide
// references, never pointing at the Dot 4's guide.
func TestCannoliInPlaceDefaults(t *testing.T) {
	if !inPlaceBoard {
		t.Fatalf("cannoli build has inPlaceBoard == false (archSuffix=%q)", archSuffix)
	}

	g := noRoomGuide()
	if !strings.Contains(g, "docs/install-cannoli.md in techo5-dot") ||
		!strings.Contains(g, "TECHO5 only: no Fire OS, and the slots on its volumes") ||
		strings.Contains(g, "brownie") ||
		strings.Contains(g, "athena") {
		t.Errorf("cannoli noRoomGuide: %q", g)
	}

	err := inPlaceRoom(70*mb, 87*mb, 40*mb, 140*mb)
	if err == nil ||
		!strings.Contains(err.Error(), "docs/install-cannoli.md in techo5-dot") ||
		strings.Contains(err.Error(), "brownie") {
		t.Errorf("cannoli oversized tree error: %v", err)
	}

	oldFlag := inPlaceFlag
	inPlaceFlag = filepath.Join(t.TempDir(), "absent")
	t.Cleanup(func() { inPlaceFlag = oldFlag })
	err = installInPlace(t.Context(), "/nonexistent", 1, nil)
	if err == nil ||
		!strings.Contains(err.Error(), "boot_b") ||
		!strings.Contains(err.Error(), "docs/install-cannoli.md") ||
		!strings.Contains(err.Error(), "Updates with Fire OS kept") ||
		!strings.Contains(err.Error(), "TECHO5 only: no Fire OS, and the slots on its volumes") ||
		strings.Contains(err.Error(), "brownie") {
		t.Errorf("cannoli missing ramdisk flag error: %v", err)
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
		t.Errorf("cannoli tarballDir %q, want %q", got, want)
	}
}
