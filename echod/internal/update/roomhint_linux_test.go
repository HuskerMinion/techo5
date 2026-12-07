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
