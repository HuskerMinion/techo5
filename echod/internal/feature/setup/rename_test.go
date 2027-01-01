package setup

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// A new name is written beside the old one and renamed over it. Written into the old file, which is
// emptied first, a power cut can leave a device with no name.
func TestRenamingNeverEmptiesTheNameFile(t *testing.T) {
	was := layout.NamePath
	t.Cleanup(func() { layout.NamePath = was })
	layout.NamePath = filepath.Join(t.TempDir(), "name")
	select { // a restart an earlier test asked for
	case <-update.Wanted():
	default:
	}

	renamed := func(to string, mode os.FileMode) {
		t.Helper()
		synctest.Test(t, func(t *testing.T) {
			if got := rename(to, true); got != "" {
				t.Fatalf("renaming to %q refused with %q", to, got)
			}
			time.Sleep(4 * time.Second) // past the wait before the restart
			select {
			case <-update.Wanted():
			default:
				t.Error("no restart asked for")
			}
		})
		if b, err := os.ReadFile(layout.NamePath); err != nil || string(b) != to+"\n" {
			t.Fatalf("the name file holds %q, %v; want %q", b, err, to)
		}
		if info, err := os.Stat(layout.NamePath); err != nil || info.Mode().Perm() != mode {
			t.Fatalf("permissions %v, %v; want %v", info.Mode().Perm(), err, mode)
		}
	}

	renamed("Kitchen", 0o644) // a device with no name file yet
	if err := os.Chmod(layout.NamePath, 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := os.Open(layout.NamePath)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()

	renamed("Bedroom", 0o600)
	if b, err := io.ReadAll(old); err != nil || string(b) != "Kitchen\n" {
		t.Errorf("the old name's file now holds %q, %v; it was written over", b, err)
	}
	if files, _ := os.ReadDir(filepath.Dir(layout.NamePath)); len(files) != 1 {
		t.Errorf("left behind: %v", files)
	}
}
