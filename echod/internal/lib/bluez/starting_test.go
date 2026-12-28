package bluez

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func startingAt(t *testing.T, here bool) string {
	t.Helper()
	h, m := startingHere, startingMarker
	t.Cleanup(func() { startingHere, startingMarker, startingSince = h, m, time.Time{} })
	startingHere = func() bool { return here }
	startingMarker = filepath.Join(t.TempDir(), "busy")
	startingSince = time.Time{}
	if err := os.WriteFile(startingMarker, []byte("boot\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return startingMarker
}

func TestNothingOpensTheAdapterWhileTheBootHasIt(t *testing.T) {
	marker := startingAt(t, true)
	if _, err := Open(context.Background()); !errors.Is(err, ErrStarting) {
		t.Errorf("Open: %v", err)
	}
	if _, err := OpenCentral(nil, nil); !errors.Is(err, ErrStarting) {
		t.Errorf("OpenCentral: %v", err)
	}
	if _, err := OpenPeripheral("/x", "", nil, AdvertSpec{}); !errors.Is(err, ErrStarting) {
		t.Errorf("OpenPeripheral: %v", err)
	}
	if err := ClearPairable(context.Background()); !errors.Is(err, ErrStarting) {
		t.Errorf("ClearPairable: %v", err)
	}
	if !Starting() {
		t.Error("Starting: false while the boot has it")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if Starting() {
		t.Error("Starting: true with the marker gone")
	}
	if err := starting(time.Now()); err != nil {
		t.Errorf("with the marker gone: %v", err)
	}
}

func TestAMarkerLeftBehindDoesNotKeepBluetoothOff(t *testing.T) {
	marker := startingAt(t, true)
	// The clock is set during the boot, so the file can look years old.
	if err := os.Chtimes(marker, time.Unix(0, 0), time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if starting(now) == nil || starting(now.Add(startingFor-time.Second)) == nil {
		t.Error("let through while the boot can still be at work")
	}
	if err := starting(now.Add(startingFor)); err != nil {
		t.Errorf("still held off after %v: %v", startingFor, err)
	}
}

func TestTheMarkerHoldsUpNothingOnOtherBoards(t *testing.T) {
	startingAt(t, false)
	if Starting() {
		t.Error("Starting: true on a board that sets Bluetooth up before the daemon")
	}
	if err := starting(time.Now()); err != nil {
		t.Error(err)
	}
}
