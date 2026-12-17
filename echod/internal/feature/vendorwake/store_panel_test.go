//go:build panel

package vendorwake

import "testing"

func TestStoreDirPanel(t *testing.T) {
	if StoreDir != "" {
		t.Fatalf("StoreDir = %q, want empty on panel", StoreDir)
	}
	if !isPanel {
		t.Fatal("isPanel = false on panel build, want true")
	}
	if Offerable() {
		t.Fatal("Offerable() = true on panel build, want false")
	}
}
