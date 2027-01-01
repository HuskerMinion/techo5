//go:build !dot && !spot && !panel

package camera

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDumpRawWritesOneFramePerTouch(t *testing.T) {
	dir := t.TempDir()
	oldT, oldO, oldL := dumpTrigger, dumpOut, dumpLast
	t.Cleanup(func() { dumpTrigger, dumpOut, dumpLast = oldT, oldO, oldL })
	dumpTrigger, dumpOut = filepath.Join(dir, "camera-dump"), filepath.Join(dir, "camera-raw.bin")

	dumpLast = time.Time{}
	dumpRaw([]byte{1, 2, 3}, 3)
	if _, err := os.Stat(dumpOut); err == nil {
		t.Fatal("dumped with no trigger")
	}
	if err := os.WriteFile(dumpTrigger, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dumpLast = time.Time{}
	dumpRaw([]byte{1, 2, 3, 4, 5}, 4)
	got, err := os.ReadFile(dumpOut)
	if err != nil || !bytes.Equal(got, []byte{1, 2, 3, 4}) {
		t.Fatalf("dump = %v, %v", got, err)
	}
	if _, err := os.Stat(dumpTrigger); err == nil {
		t.Fatal("trigger left behind")
	}
	if _, err := os.Stat(dumpOut + ".txt"); err != nil {
		t.Fatal("no geometry file")
	}
	// A used size past the buffer writes the buffer.
	os.Remove(dumpOut)
	os.WriteFile(dumpTrigger, nil, 0o644)
	dumpLast = time.Time{}
	dumpRaw([]byte{9, 9}, 99)
	if got, _ := os.ReadFile(dumpOut); len(got) != 2 {
		t.Fatalf("oversize used: %d bytes", len(got))
	}
}
