//go:build linux

package helperlog

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The log is moved aside under a running helper by putting a new file on fd 2 (moveLogAside).
func TestARunningHelperFollowsTheLog(t *testing.T) {
	keep, err := unix.FcntlInt(2, unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(keep)
	defer unix.Dup3(keep, 2, 0)
	dir := t.TempDir()
	onto := func(name string) string {
		path := filepath.Join(dir, name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := unix.Dup3(int(f.Fd()), 2, 0); err != nil {
			t.Fatal(err)
		}
		return path
	}
	holds := func(path, want string) bool {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), want) {
				return true
			}
		}
		return false
	}

	first := onto("first")
	cmd := exec.Command("sh", "-c", "echo one >&2; read x; echo two >&2")
	Attach(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	gotOne := holds(first, "one")
	second := onto("second")
	_, _ = io.WriteString(in, "\n")
	werr := cmd.Wait()
	_ = unix.Dup3(keep, 2, 0)
	if !gotOne || !holds(second, "two") || werr != nil {
		t.Errorf("before the move: %v, wait: %v; the new file must hold what came after it", gotOne, werr)
	}
	if b, _ := os.ReadFile(first); strings.Contains(string(b), "two") {
		t.Error("still writing to the old file")
	}
}

func TestAGrandchildDoesNotHoldUpWait(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 20 & exit 0")
	Attach(cmd)
	start := time.Now()
	_ = cmd.Run()
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("Wait took %v", d)
	}
}
