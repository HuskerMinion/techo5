//go:build dot

package addons

import (
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

func TestStorageReserveDotBuild(t *testing.T) {
	if storageReserveMB != 80 {
		t.Fatalf("storageReserveMB = %d, want 80", storageReserveMB)
	}
	oldFree := freeMB
	t.Cleanup(func() { freeMB = oldFree })

	m := &Manager{root: t.TempDir()}
	v := catalog.Version{DiskMB: 10, Binaries: map[string]update.Binary{"arm": {Size: 1 << 20}}}

	// 10 MB state + 1 MB binary + 1 MB overhead + 80 MB reserve = 92 MB.
	// A TECHO5-only Echo Dot 5th gen with 118 MB free on /data (#1020) fits cleanly.
	freeMB = func(string) (int64, error) { return 118, nil }
	if err := m.room("mid-eq", v, "arm"); err != nil {
		t.Fatalf("refused with 118 MB free on Dot 5: %v", err)
	}

	freeMB = func(string) (int64, error) { return 92, nil }
	if err := m.room("mid-eq", v, "arm"); err != nil {
		t.Fatalf("refused at exact need (92 MB): %v", err)
	}

	freeMB = func(string) (int64, error) { return 91, nil }
	err := m.room("mid-eq", v, "arm")
	if err == nil {
		t.Fatal("accepted with 91 MB free, want refusal at 92 MB")
	}
	for _, want := range []string{"92 MB", "80 MB of which TECHO5 keeps free for updates", "91 MB is free"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}

	// A Fire-OS-kept Echo Dot 5th gen with ~70 MB free is refused so the ~60 MB in-place update
	// stays possible.
	freeMB = func(string) (int64, error) { return 70, nil }
	if err := m.room("mid-eq", v, "arm"); err == nil {
		t.Fatal("accepted with 70 MB free, which would crowd out an in-place update")
	}
}

// A refusal on an Echo that keeps Fire OS says why there is so little room, and no other one does (#1293).
func TestARefusalForRoomNamesFireOS(t *testing.T) {
	oldFree, oldKeeps := freeMB, keepsFireOS
	t.Cleanup(func() { freeMB, keepsFireOS = oldFree, oldKeeps })
	m := &Manager{root: t.TempDir()}
	v := catalog.Version{DiskMB: 10, Binaries: map[string]update.Binary{"arm": {Size: 1 << 20}}}
	freeMB = func(string) (int64, error) { return 45, nil }
	for _, keeps := range []bool{true, false} {
		keepsFireOS = func() bool { return keeps }
		err := m.room("x", v, "arm")
		if err == nil || strings.Contains(err.Error(), "keeps Fire OS") != keeps {
			t.Errorf("keeps Fire OS %v: %v", keeps, err)
		}
	}
}
