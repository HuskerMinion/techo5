package speaker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

func writeTestCrownDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("1.0,\n")
	for range asp.Crown.Taps - 1 {
		b.WriteString("0.0,\n")
	}
	taps := []byte(b.String())
	for _, eq := range asp.Crown.EQ {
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
	if err := os.WriteFile(filepath.Join(dir, asp.Crown.MBCL), []byte(mbclJSON), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTuningDirsDefaultOrder(t *testing.T) {
	if len(tuningDirs) != 2 {
		t.Fatalf("len(tuningDirs) = %d, want 2", len(tuningDirs))
	}
	if tuningDirs[0] != asp.StoreVendorDir || tuningDirs[1] != asp.VendorDir {
		t.Fatalf("tuningDirs = %v, want [%s %s]", tuningDirs, asp.StoreVendorDir, asp.VendorDir)
	}
}

func TestLoadDriverTuningPrefersStoreAndFallsBackToVendor(t *testing.T) {
	wasDirs := tuningDirs
	wasSet := tuningSet
	t.Cleanup(func() {
		tuningDirs = wasDirs
		tuningSet = wasSet
	})
	tuningSet = nil

	base := t.TempDir()
	storeDir := filepath.Join(base, "store")
	vendorDir := filepath.Join(base, "vendor")
	writeTestCrownDir(t, storeDir)
	writeTestCrownDir(t, vendorDir)
	tuningDirs = []string{storeDir, vendorDir}

	got, err := loadDriverTuning()
	if err != nil {
		t.Fatalf("loadDriverTuning with store copy failed: %v", err)
	}
	if got.Dir() != storeDir {
		t.Errorf("loaded from %q, want store %q", got.Dir(), storeDir)
	}

	if err := os.RemoveAll(storeDir); err != nil {
		t.Fatal(err)
	}
	got, err = loadDriverTuning()
	if err != nil {
		t.Fatalf("loadDriverTuning fallback failed: %v", err)
	}
	if got.Dir() != vendorDir {
		t.Errorf("loaded from %q, want vendor fallback %q", got.Dir(), vendorDir)
	}

	if err := os.RemoveAll(vendorDir); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDriverTuning(); err == nil {
		t.Error("expected error when both store and vendor directories are missing")
	}
}
