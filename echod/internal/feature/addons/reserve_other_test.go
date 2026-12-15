//go:build !dot

package addons

import (
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

func TestStorageReserveOtherBuild(t *testing.T) {
	if storageReserveMB != 160 {
		t.Fatalf("storageReserveMB = %d, want 160", storageReserveMB)
	}
	oldFree := freeMB
	t.Cleanup(func() { freeMB = oldFree })

	m := &Manager{root: t.TempDir()}
	v := catalog.Version{DiskMB: 10, Binaries: map[string]update.Binary{"arm": {Size: 1 << 20}}}

	// 10 MB state + 1 MB binary + 1 MB overhead + 160 MB reserve = 172 MB.
	freeMB = func(string) (int64, error) { return 171, nil }
	err := m.room("mid-eq", v, "arm")
	if err == nil {
		t.Fatal("accepted with 171 MB free, want refusal at 172 MB")
	}
	for _, want := range []string{"172 MB", "160 MB of which TECHO5 keeps free for updates", "171 MB is free"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}

	freeMB = func(string) (int64, error) { return 172, nil }
	if err := m.room("mid-eq", v, "arm"); err != nil {
		t.Fatalf("refused at exact need (172 MB): %v", err)
	}
}
