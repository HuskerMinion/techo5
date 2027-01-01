//go:build !dot && !panel

package vendorwake

import "testing"

func TestStoreDirShowAndSpot(t *testing.T) {
	if StoreDir != "/data/misc/techo5" {
		t.Fatalf("StoreDir = %q, want /data/misc/techo5", StoreDir)
	}
	if isPanel {
		t.Fatal("isPanel = true on show/spot build, want false")
	}
}
