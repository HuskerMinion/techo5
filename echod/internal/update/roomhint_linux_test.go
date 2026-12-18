//go:build linux

package update

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestARefusalForRoomNamesFireOSsDownloadedUpdate(t *testing.T) {
	dir := t.TempDir()
	old := fireOSDownloads
	fireOSDownloads = dir
	t.Cleanup(func() { fireOSDownloads = old })
	refused := errors.New("update: 72511488 bytes free on /data/techo5-linux, need 84921434")

	if got := roomHint(refused); got != refused {
		t.Fatalf("an empty ota_package: got %q, want the refusal alone", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "update.zip"), make([]byte, 12<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	got := roomHint(refused)
	if !errors.Is(got, refused) || !strings.Contains(got.Error(), "downloaded update of 12 MB in "+dir) {
		t.Fatalf("a 12 MB update left: got %q", got)
	}
	fireOSDownloads = filepath.Join(dir, "missing")
	if got := roomHint(refused); got != refused {
		t.Fatalf("no ota_package: got %q, want the refusal alone", got)
	}
}

// #1073: an Echo Dot 5th gen with Fire OS kept whose store is a few MB short for an update in place
// may still hold the ~12 MB boot image update-boot.py kept before it wrote boot_b; the refusal says so,
// and how to remove it, only when the file is there (in the store root the ramdisk binds as /store/techo5).
func TestARefusalForRoomNamesThePreviousBootImageLeftInTheStore(t *testing.T) {
	dir := t.TempDir()
	oldStore, oldDownloads := storeDir, fireOSDownloads
	storeDir, fireOSDownloads = dir, filepath.Join(dir, "no-ota_package")
	t.Cleanup(func() { storeDir, fireOSDownloads = oldStore, oldDownloads })
	root := filepath.Join(dir, "techo5")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".techo5-store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("update: the new root filesystem needs 116872192 bytes once unpacked and the store has 110915274 for it with the running slot emptied")

	if got := roomHint(refused); got != refused {
		t.Fatalf("no boot_b-prev.img: got %q, want the refusal alone", got)
	}
	prev := filepath.Join(root, "boot_b-prev.img")
	if err := os.WriteFile(prev, make([]byte, 12<<20+300<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	got := roomHint(refused)
	if !errors.Is(got, refused) || !strings.Contains(got.Error(), "boot_b-prev.img (12 MB)") ||
		!strings.Contains(got.Error(), "--forget-previous") {
		t.Fatalf("a 12 MB boot_b-prev.img: got %q", got)
	}

	// Under 1 MB, or not a regular file, it is not worth a line.
	if err := os.WriteFile(prev, make([]byte, 100<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := roomHint(refused); got != refused {
		t.Fatalf("a tiny boot_b-prev.img: got %q, want the refusal alone", got)
	}
	os.Remove(prev)
	if err := os.Symlink("/dev/zero", prev); err != nil {
		t.Fatal(err)
	}
	if got := roomHint(refused); got != refused {
		t.Fatalf("a link named boot_b-prev.img: got %q, want the refusal alone", got)
	}
}
