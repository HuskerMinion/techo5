//go:build linux

package vendorwake

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestSpawnRejectsNonRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}

	_, err := Spawn(context.Background(), Config{
		Store:      t.TempDir(),
		HelperPath: DefaultHelperPath,
	})
	if err == nil || !strings.Contains(err.Error(), "requires root") {
		t.Fatalf("Spawn as non-root err = %v, want root required error", err)
	}
}

func TestSpawnDeviceIntegration(t *testing.T) {
	if os.Geteuid() != 0 || os.Getenv("VENDORWAKE_DEVICE_TEST") == "" {
		t.Skip("device sandbox test requires root and VENDORWAKE_DEVICE_TEST=1")
	}

	store := os.Getenv("VENDORWAKE_TEST_STORE")
	helperPath := os.Getenv("VENDORWAKE_TEST_HELPER")
	if store == "" || helperPath == "" {
		t.Skip("set VENDORWAKE_TEST_STORE and VENDORWAKE_TEST_HELPER to run device integration test")
	}

	h, err := Spawn(context.Background(), Config{
		Store:      store,
		HelperPath: helperPath,
	})
	if err != nil {
		t.Fatalf("Spawn failed: %v", err)
	}

	// Stream 100 ms of silence (five 20 ms frames) and close cleanly.
	silence := make([]int16, FrameSamples)
	for i := 0; i < 5; i++ {
		if err := h.Write(silence); err != nil {
			_ = h.Close()
			t.Fatalf("Write frame %d failed: %v", i, err)
		}
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
}
