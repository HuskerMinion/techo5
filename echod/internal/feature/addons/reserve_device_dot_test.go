//go:build dot

package addons

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

func TestStorageReserveFromTheDevicesUpdate(t *testing.T) {
	oldFree, oldReserve := freeMB, deviceStorageReserve
	t.Cleanup(func() { freeMB, deviceStorageReserve = oldFree, oldReserve })

	m := &Manager{root: t.TempDir()}
	// 2 MB state + 2 MB program + 1 MB overhead + 1 MB extra file = 6 MB.
	v := catalog.Version{
		DiskMB:   2,
		Binaries: map[string]update.Binary{"arm": {Size: 2 << 20}},
		Files:    map[string][]catalog.File{"arm": {{Name: "runtime.tar.gz", Binary: update.Binary{Size: 1 << 20}}}},
	}
	var free int64 = 60
	freeMB = func(string) (int64, error) { return free, nil }

	estimate, available := int64(0), false
	deviceStorageReserve = func(path string) (int64, bool) {
		if path != m.root {
			t.Errorf("estimate asked for %q, want %q", path, m.root)
		}
		return estimate, available
	}

	// No estimate: the 80 MB reserve stays, and a 6 MB add-on does not fit in 60 MB.
	err := m.room("small", v, "arm")
	if err == nil || !strings.Contains(err.Error(), "86 MB") {
		t.Fatalf("without an estimate: %v, want refusal at 86 MB", err)
	}

	estimate, available = 52, true
	if err := m.room("small", v, "arm"); err != nil {
		t.Fatalf("6 MB add-on refused with 60 MB free and 52 MB kept for updates: %v", err)
	}
	free = 58
	if err := m.room("small", v, "arm"); err != nil {
		t.Fatalf("refused at the exact need (58 MB): %v", err)
	}
	free = 57
	err = m.room("small", v, "arm")
	for _, want := range []string{"58 MB", "52 MB of which TECHO5 keeps free for updates", "57 MB is free"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v does not contain %q", err, want)
		}
	}

	estimate = 0
	if got := storageReserve(m.root); got != 80 {
		t.Errorf("empty estimate: reserve %d, want 80", got)
	}
}

// Installing and updating an add-on both use the device's reserve.
func TestInstallAndUpdateUseTheDevicesReserve(t *testing.T) {
	oldReserve := deviceStorageReserve
	oldFree := freeMB
	t.Cleanup(func() { deviceStorageReserve, freeMB = oldReserve, oldFree })

	r, v1 := filesRig(t, map[string]string{"runtime.tar.gz": "runtime"})
	free := int64(1000)
	freeMB = func(string) (int64, error) { return free, nil }
	deviceStorageReserve = func(string) (int64, bool) { return 52, true }

	installNeed, _ := neededMB(v1, r.m.device().Arch)
	free = installNeed + 51
	err := r.m.Install(context.Background(), "techo5-plex", "0.1.0", r.shown("techo5-plex", "0.1.0"), true)
	if err == nil || !strings.Contains(err.Error(), "52 MB of which TECHO5 keeps free for updates") {
		t.Fatalf("install below the reserve: %v", err)
	}
	free = installNeed + 52
	if err := r.m.Install(context.Background(), "techo5-plex", "0.1.0", r.shown("techo5-plex", "0.1.0"), true); err != nil {
		t.Fatalf("install with the reserve: %v", err)
	}
	r.waitState("techo5-plex", StateRunning)

	v2 := r.version("techo5-plex", "0.2.0", nil)
	v2 = r.withFiles("techo5-plex", v2, map[string]string{"runtime.tar.gz": "runtime"})
	r.serve(catalog.Catalog{Format: 2, Serial: 2, Addons: []catalog.Addon{entry("techo5-plex", v1, v2)}})
	if err := r.m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	free = 51
	err = r.m.Update(context.Background(), "techo5-plex", r.offered("techo5-plex"), true, false)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d MB of which TECHO5 keeps free for updates", 52)) {
		t.Fatalf("update below the reserve: %v", err)
	}
}
