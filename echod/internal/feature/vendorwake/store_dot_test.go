//go:build dot

package vendorwake

import "testing"

func TestStoreDirDot(t *testing.T) {
	if StoreDir != "/store/techo5" {
		t.Fatalf("StoreDir = %q, want /store/techo5", StoreDir)
	}
	if isPanel {
		t.Fatal("isPanel = true on dot build, want false")
	}
}
