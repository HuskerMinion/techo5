package extract

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A staged copy of the engine is held to its own build.prop, with the extractor's say on the file's kind,
// device and update target checked against it.
func TestCheckStagedBoard(t *testing.T) {
	stage := func(prop string) string {
		dir := t.TempDir()
		if prop != "" {
			if err := os.WriteFile(filepath.Join(dir, "build.prop"), []byte(prop), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	biscuit := "ro.product.device=biscuit\nro.build.display.id=X\n"
	ok := SourceInfo{Kind: SourcePayloadZip, Device: "biscuit", OTADevice: "biscuit"}
	if info, err := CheckStagedBoard(stage(biscuit), ok, "biscuit"); err != nil || info.Device != "biscuit" || info.Build != "X" {
		t.Fatalf("a good copy: %+v %v", info, err)
	}
	// The update target is matched by the board's names, not letter for letter.
	puffin := ok
	puffin.OTADevice = "biscuit_puffin"
	if _, err := CheckStagedBoard(stage(biscuit), puffin, "biscuit"); err != nil {
		t.Fatalf("an update for the board's other name: %v", err)
	}
	// ro.build.product stands in for ro.product.device, as on the device's own read.
	if _, err := CheckStagedBoard(stage("ro.build.product=biscuit\n"), ok, "biscuit"); err != nil {
		t.Fatalf("ro.build.product: %v", err)
	}
	backup := SourceInfo{Kind: SourceTWRPTar, Device: "biscuit"}
	if _, err := CheckStagedBoard(stage(biscuit), backup, "biscuit"); err != nil {
		t.Fatalf("a backup (no update target): %v", err)
	}

	for name, tc := range map[string]struct {
		prop    string
		claimed SourceInfo
	}{
		"no build.prop":                  {"", ok},
		"a build.prop naming no device":  {"ro.build.display.id=X\n", ok},
		"another model's build.prop":     {"ro.product.device=cronos\n", ok},
		"a device the build.prop denies": {biscuit, SourceInfo{Kind: SourcePayloadZip, Device: "biscuit_puffin", OTADevice: "biscuit"}},
		"an update for another model":    {biscuit, SourceInfo{Kind: SourcePayloadZip, Device: "biscuit", OTADevice: "cronos"}},
		"an update naming no target":     {biscuit, SourceInfo{Kind: SourceBlockOTA, Device: "biscuit"}},
		"a file update naming no target": {biscuit, SourceInfo{Kind: SourceFileZip, Device: "biscuit"}},
		"no kind":                        {biscuit, SourceInfo{Device: "biscuit"}},
		"an unknown kind":                {biscuit, SourceInfo{Kind: "zip-of-tars", Device: "biscuit"}},
		"an incremental update":          {biscuit, SourceInfo{Kind: SourcePayloadZip, Device: "biscuit", OTADevice: "biscuit", Incremental: true}},
		"a board TECHO5 does not know":   {"ro.product.device=nosuch\n", SourceInfo{Kind: SourceTWRPTar, Device: "nosuch"}},
	} {
		if _, err := CheckStagedBoard(stage(tc.prop), tc.claimed, "biscuit"); err == nil {
			t.Errorf("%s taken", name)
		}
	}
	if _, err := CheckStagedBoard(stage(biscuit), SourceInfo{Kind: SourcePayloadZip, Device: "biscuit", OTADevice: "biscuit", Incremental: true}, "biscuit"); !errors.Is(err, ErrIncremental) {
		t.Errorf("incremental: %v", err)
	}
	// A build.prop that is a symlink is not followed.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "real.prop"), []byte(biscuit), 0o644)
	os.Symlink("real.prop", filepath.Join(dir, "build.prop"))
	if _, err := CheckStagedBoard(dir, backup, "biscuit"); err == nil {
		t.Error("a symlinked build.prop taken")
	}
}
