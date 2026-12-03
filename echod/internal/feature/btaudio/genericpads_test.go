//go:build linux && !dot && !panel

package btaudio

import (
	"os"
	"path/filepath"
	"testing"
)

func fakeHID(t *testing.T, release, param string) string {
	t.Helper()
	dir := t.TempDir()
	oldRel, oldParam, oldBus := osRelease, ignoreSpecialDrivers, hidBus
	osRelease, ignoreSpecialDrivers, hidBus = filepath.Join(dir, "osrelease"), filepath.Join(dir, "ignore"), filepath.Join(dir, "hid")
	t.Cleanup(func() { osRelease, ignoreSpecialDrivers, hidBus = oldRel, oldParam, oldBus })
	os.MkdirAll(filepath.Join(hidBus, "devices", "0005:054C:05C4.0001"), 0o755)
	os.MkdirAll(filepath.Join(hidBus, "devices", "0005:046D:B342.0002", "driver"), 0o755)
	os.WriteFile(filepath.Join(hidBus, "drivers_probe"), nil, 0o644) // sysfs has it already
	os.WriteFile(osRelease, []byte(release+"\n"), 0o644)
	os.WriteFile(ignoreSpecialDrivers, []byte(param+"\n"), 0o600)
	return ignoreSpecialDrivers
}

// A 4.9 kernel lets hid-generic take a pad its special-driver list reserves (an 8BitDo in A mode);
// a newer kernel, which has no such list, keeps its special drivers.
func TestGenericPadsOnlyOnThe49Kernels(t *testing.T) {
	p := fakeHID(t, "4.9.337-g8d928c5176cc", "0")
	genericPads()
	if b, _ := os.ReadFile(p); string(b) != "1" {
		t.Errorf("on 4.9 the parameter is %q, want 1", b)
	}
	if b, _ := os.ReadFile(filepath.Join(hidBus, "drivers_probe")); string(b) != "0005:054C:05C4.0001" {
		t.Errorf("probed %q again, want only the pad left without a driver", b)
	}
	p = fakeHID(t, "6.18.56-techo5", "0")
	genericPads()
	if b, _ := os.ReadFile(p); string(b) != "0\n" {
		t.Errorf("on 6.18 the parameter became %q, want it left at 0", b)
	}
}
