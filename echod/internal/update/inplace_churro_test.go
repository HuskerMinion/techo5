//go:build linux && dot && cannoli && churro

package update

import (
	"path/filepath"
	"strings"
	"testing"
)

// The Echo Pop takes the in-place path, as the other one-store Dots do, and no message names another
// board's guide: they name the Pop's own (docs/install-churro.md).
func TestChurroInPlaceDefaults(t *testing.T) {
	if !inPlaceBoard {
		t.Fatalf("inPlaceBoard is false (archSuffix=%q)", archSuffix)
	}
	g := noRoomGuide()
	if !strings.Contains(g, "install-churro") || strings.Contains(g, "install-cannoli") ||
		strings.Contains(g, "install-brownie") || strings.Contains(g, "athena") {
		t.Errorf("noRoomGuide: %q", g)
	}

	// Without the ramdisk's flag (not done for this board yet) the update stops with the Pop's words.
	oldFlag := inPlaceFlag
	inPlaceFlag = filepath.Join(t.TempDir(), "absent")
	t.Cleanup(func() { inPlaceFlag = oldFlag })
	err := installInPlace(t.Context(), "/nonexistent", 1, nil)
	if err == nil || !strings.Contains(err.Error(), "boot_b") || !strings.Contains(err.Error(), "install-churro") ||
		strings.Contains(err.Error(), "cannoli") || strings.Contains(err.Error(), "brownie") {
		t.Errorf("missing ramdisk flag error: %v", err)
	}
}
