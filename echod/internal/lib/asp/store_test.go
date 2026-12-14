package asp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCrownTuning(t *testing.T, dir string, midDB float64) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("1.0,\n")
	for range Crown.Taps - 1 {
		b.WriteString("0.0,\n")
	}
	taps := []byte(b.String())
	for _, eq := range Crown.EQ {
		if err := os.WriteFile(filepath.Join(dir, eq.Name), taps, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mbclJSON := `{
		"Bypass": false,
		"PreFilterBypass": true,
		"inVol": 0,
		"NumBands": 4,
		"FilterBank FC": [70, 500, 7500],
		"Bands Definition": [
			{"comp_inVol": 0, "comp_ratio": 3, "comp_thresh": -20, "comp_gainMin": -20, "lim_inVol": 0, "lim_thresh": -1, "lim_release": 50},
			{"comp_inVol": 0, "comp_ratio": 3, "comp_thresh": -20, "comp_gainMin": -20, "lim_inVol": 0, "lim_thresh": -1, "lim_release": 50},
			{"comp_inVol": 0, "comp_ratio": 1, "comp_thresh": 0, "comp_gainMin": 0, "lim_inVol": 0, "lim_thresh": -1, "lim_release": 50},
			{"comp_inVol": 0, "comp_ratio": 1, "comp_thresh": 0, "comp_gainMin": 0, "lim_inVol": 0, "lim_thresh": -1, "lim_release": 50}
		],
		"Full-band limiter": {"lim_inVol": 0, "lim_thresh": -1, "lim_release": 50}
	}`
	if err := os.WriteFile(filepath.Join(dir, Crown.MBCL), []byte(mbclJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	afe := fmt.Sprintf(`{"music_volTab": [-96, %g, 0]}`, midDB)
	if err := os.WriteFile(filepath.Join(dir, "AFE.cfg"), []byte(afe), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadFirstPrefersStoreOverVendor(t *testing.T) {
	base := t.TempDir()
	storeDir := filepath.Join(base, "store")
	vendorDir := filepath.Join(base, "vendor")
	writeCrownTuning(t, storeDir, -18)
	writeCrownTuning(t, vendorDir, -24)

	got, err := LoadFirst([]string{storeDir, vendorDir}, nil)
	if err != nil {
		t.Fatalf("LoadFirst failed: %v", err)
	}
	if got.Dir() != storeDir {
		t.Errorf("loaded from %q, want store %q", got.Dir(), storeDir)
	}
	if got.Name() != Crown.Name {
		t.Errorf("set = %q, want %q", got.Name(), Crown.Name)
	}
	vt := got.VolumeTable()
	if len(vt) != 3 || vt[1] != -18 {
		t.Errorf("VolumeTable() = %v, want store table [-96 -18 0]", vt)
	}
}

func TestLoadFirstFallsBackToVendorWhenStoreMissing(t *testing.T) {
	base := t.TempDir()
	storeDir := filepath.Join(base, "missing-store")
	vendorDir := filepath.Join(base, "vendor")
	writeCrownTuning(t, vendorDir, -24)

	got, err := LoadFirst([]string{storeDir, vendorDir}, nil)
	if err != nil {
		t.Fatalf("LoadFirst fallback failed: %v", err)
	}
	if got.Dir() != vendorDir {
		t.Errorf("loaded from %q, want fallback %q", got.Dir(), vendorDir)
	}
	vt := got.VolumeTable()
	if len(vt) != 3 || vt[1] != -24 {
		t.Errorf("VolumeTable() = %v, want vendor table [-96 -24 0]", vt)
	}
}

func TestLoadFirstFallsBackWhenStoreIncomplete(t *testing.T) {
	base := t.TempDir()
	storeDir := filepath.Join(base, "partial-store")
	vendorDir := filepath.Join(base, "vendor")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Only one marker file, missing the rest of the set and MBCL.
	if err := os.WriteFile(filepath.Join(storeDir, "EQ_30.cfg"), []byte("1.0,\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeCrownTuning(t, vendorDir, -22)

	got, err := LoadFirst([]string{storeDir, vendorDir}, nil)
	if err != nil {
		t.Fatalf("LoadFirst fallback from incomplete store failed: %v", err)
	}
	if got.Dir() != vendorDir {
		t.Errorf("loaded from %q, want fallback %q", got.Dir(), vendorDir)
	}
}

func TestLoadFirstWithExplicitSet(t *testing.T) {
	base := t.TempDir()
	storeDir := filepath.Join(base, "store")
	vendorDir := filepath.Join(base, "vendor")
	writeCrownTuning(t, vendorDir, -20)

	set := Crown
	got, err := LoadFirst([]string{storeDir, vendorDir}, &set)
	if err != nil {
		t.Fatalf("LoadFirst with explicit set failed: %v", err)
	}
	if got.Dir() != vendorDir {
		t.Errorf("loaded from %q, want %q", got.Dir(), vendorDir)
	}
}

func TestLoadFirstErrorsWhenUnavailable(t *testing.T) {
	base := t.TempDir()
	if _, err := LoadFirst([]string{filepath.Join(base, "a"), filepath.Join(base, "b")}, nil); err == nil {
		t.Error("expected error when no directory holds a tuning")
	}
	if _, err := LoadFirst(nil, nil); err == nil {
		t.Error("expected error when dirs is empty")
	}
}
