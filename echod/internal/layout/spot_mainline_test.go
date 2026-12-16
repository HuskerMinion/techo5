//go:build spot

package layout

import (
	"os"
	"path/filepath"
	"testing"
)

// pinSpotMainline sets whether this reads as the Spot on 6.18 for one test. A test host on a non-4.x
// kernel reads as mainline, so a test that depends on it says which it means.
func pinSpotMainline(t *testing.T, mainline bool) {
	t.Helper()
	restore := spotMainline
	t.Cleanup(func() { spotMainline = restore })
	spotMainline = mainline
}

// On 6.18 the Spot has no /proc/idme, so its MAC and serial come from idme's area on boot1; on 4.9
// nothing is read there. The flag is set by hand: a test host on a non-4.x kernel reads as mainline.
// The values are made up.
func TestIdmeFallbackOnMainlineSpot(t *testing.T) {
	img := filepath.Join(t.TempDir(), "boot1")
	area := idmeImage([][2]string{{"serial", "TESTSERIAL000002"}, {"mac_addr", "0a1b2c3d4e60"}})
	if err := os.WriteFile(img, area, 0o644); err != nil {
		t.Fatal(err)
	}
	defer func(p string) { idmeBootArea = p }(idmeBootArea)
	idmeBootArea = img

	pinSpotMainline(t, false)
	if v, ok := idmeFallback("mac_addr"); ok {
		t.Errorf("4.9 Spot: idmeFallback = %q, want nothing (it has /proc/idme)", v)
	}

	pinSpotMainline(t, true)
	if !SpotMainline() {
		t.Fatal("SpotMainline does not follow the flag")
	}
	for name, want := range map[string]string{"mac_addr": "0a1b2c3d4e60", "serial": "TESTSERIAL000002"} {
		if v, ok := idmeFallback(name); !ok || v != want {
			t.Errorf("6.18 Spot: idmeFallback(%q) = %q, %v; want %q", name, v, ok, want)
		}
	}
	if v, ok := idmeFallback("bt_mac_addr"); ok {
		t.Errorf("6.18 Spot: idmeFallback found bt_mac_addr = %q, which is not in the area", v)
	}

	idmeBootArea = filepath.Join(t.TempDir(), "missing")
	if v, ok := idmeFallback("mac_addr"); ok {
		t.Errorf("6.18 Spot without boot1: idmeFallback = %q, want nothing", v)
	}
}

// The release the 6.18 trial on the desk Spot reported reads as mainline, and LineageOS's 4.9 does not.
func TestSpotMainlineRelease(t *testing.T) {
	if !mainlineRelease("6.18.56-mt8163\n") {
		t.Error("6.18.56-mt8163 does not read as mainline")
	}
	if mainlineRelease("4.9.227-perf+") {
		t.Error("a 4.9 release reads as mainline")
	}
}
