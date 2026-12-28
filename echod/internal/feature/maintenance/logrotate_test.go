package maintenance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A log over the limit goes on in a new file through the same descriptors, and one that is short, or is not
// where the daemon writes, is left alone.
func TestMoveLogAside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "techo5.log")
	open := func(p string) *os.File {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	out, errs, other := open(path), open(path), open(path+".other")
	fds := []int{int(out.Fd()), int(errs.Fd()), int(other.Fd())}
	for round, text := range []string{"first", "second"} {
		out.WriteString(text)
		if moved, err := moveLogAside(path, 20, fds...); moved || err != nil {
			t.Fatalf("a short log: moved %v, %v", moved, err)
		}
		errs.WriteString(strings.Repeat("x", 20))
		if moved, err := moveLogAside(path, 20, int(other.Fd())); moved || err != nil {
			t.Fatalf("a log written by another: moved %v, %v", moved, err)
		}
		if moved, err := moveLogAside(path, 20, fds...); !moved || err != nil {
			t.Fatalf("round %d: moved %v, %v", round, moved, err)
		}
		if got := read(path + ".1"); got != text+strings.Repeat("x", 20) {
			t.Errorf("round %d: kept %q", round, got)
		}
		if fi, err := os.Stat(path); err != nil || fi.Size() != 0 || fi.Mode().Perm() != 0o600 {
			t.Errorf("round %d: the new log is %v, %v", round, fi, err)
		}
	}
	out.WriteString("a")
	errs.WriteString("b")
	other.WriteString("c")
	if got := read(path); got != "ab" {
		t.Errorf("the new log has %q", got)
	}
	if got := read(path + ".other"); got != "c" {
		t.Errorf("the other file has %q", got)
	}
}
