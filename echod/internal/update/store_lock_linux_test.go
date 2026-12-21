//go:build linux

package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// snapshot lists every file under dir with its bytes, so a test can tell nothing was written.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		b, _ := os.ReadFile(p)
		out[p] = fi.Mode().String() + string(b)
		return nil
	})
	return out
}

func sameTree(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A stand-in slotctl that records what descriptor 3 is and the env, then succeeds.
func fdTool(t *testing.T, out string) {
	t.Helper()
	script := "#!/bin/sh\n{ echo \"fd=$T5_LOCK_FD\"; readlink /proc/$$/fd/3; } > " + out + "\necho ok\n"
	if err := os.WriteFile(slotctl, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeGate(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, gateName), []byte("state=go\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// With the gate up, every writer refuses before anything: the store is byte-identical, no lock file
// is made, slotctl does not run, and the error is the move's.
func TestWritersRefuseUnderTheGate(t *testing.T) {
	good := [2]string{"good", release40}
	cases := []struct {
		name string
		run  func() error
	}{
		{"install", func() error {
			return Install(context.Background(), Manifest{Version: "9.9.9"}, nil, nil)
		}},
		{"rollback", func() error { return RollBack(func() { t.Error("saved") }) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ran, reboots := rollbackRig(t, "b", map[string][2]string{"a": good, "b": good}, 0, nil)
			writeGate(t, storeDir)
			before := snapshot(t, storeDir)
			err := c.run()
			if !errors.Is(err, ErrMoveInProgress) || !strings.Contains(err.Error(), "updates wait until it finishes") {
				t.Fatalf("err = %v, want ErrMoveInProgress", err)
			}
			if ran() || *reboots != 0 || !sameTree(before, snapshot(t, storeDir)) {
				t.Errorf("refused, yet ran=%v reboots=%d or the store changed", ran(), *reboots)
			}
		})
	}
}

// A gate that appears while the lock is being waited for is seen again under the lock.
func TestGateIsRecheckedUnderTheLock(t *testing.T) {
	good := [2]string{"good", release40}
	rollbackRig(t, "b", map[string][2]string{"a": good, "b": good}, 0, nil)
	old := lockWait
	lockWait = 5 * time.Second
	defer func() { lockWait = old }()
	other, err := os.OpenFile(filepath.Join(storeDir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	syscall.Flock(int(other.Fd()), syscall.LOCK_EX)
	go func() {
		time.Sleep(200 * time.Millisecond)
		writeGate(t, storeDir)
		syscall.Flock(int(other.Fd()), syscall.LOCK_UN)
	}()
	if err := RollBack(nil); !errors.Is(err, ErrMoveInProgress) {
		t.Fatalf("err = %v, want ErrMoveInProgress", err)
	}
}

// A lock another descriptor holds is waited for a bounded time, then the writer fails closed with
// nothing written.
func TestLockHeldElsewhereFailsClosed(t *testing.T) {
	good := [2]string{"good", release40}
	ran, reboots := rollbackRig(t, "b", map[string][2]string{"a": good, "b": good}, 0, nil)
	old := lockWait
	lockWait = 300 * time.Millisecond
	defer func() { lockWait = old }()
	other, err := os.OpenFile(filepath.Join(storeDir, lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	syscall.Flock(int(other.Fd()), syscall.LOCK_EX)
	before := snapshot(t, storeDir)
	for name, run := range map[string]func() error{
		"rollback": func() error { return RollBack(nil) },
		"install":  func() error { return Install(context.Background(), Manifest{Version: "9.9.9"}, nil, nil) },
	} {
		start := time.Now()
		err := run()
		if err == nil || !strings.Contains(err.Error(), "another writer holds the update lock") {
			t.Fatalf("%s: err = %v", name, err)
		}
		if d := time.Since(start); d < 250*time.Millisecond || d > 5*time.Second {
			t.Errorf("%s: waited %v, want about 300ms", name, d)
		}
	}
	if ran() || *reboots != 0 || !sameTree(before, snapshot(t, storeDir)) {
		t.Errorf("fail closed, yet ran=%v reboots=%d or the store changed", ran(), *reboots)
	}
}

// Without the gate the rollback goes ahead; slotctl gets the lock file as descriptor 3 with
// T5_LOCK_FD=3, the file is 0600, and the lock is free again afterwards.
func TestChildGetsTheLockAsFd3(t *testing.T) {
	good := [2]string{"good", release40}
	rollbackRig(t, "b", map[string][2]string{"a": good, "b": good}, 0, nil)
	rec := filepath.Join(t.TempDir(), "fd")
	fdTool(t, rec)
	if err := RollBack(nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(rec)
	want := "fd=3\n" + filepath.Join(storeDir, lockName)
	if strings.TrimSpace(string(b)) != want {
		t.Fatalf("child saw %q, want %q", b, want)
	}
	fi, err := os.Stat(filepath.Join(storeDir, lockName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("lock file: %v %v", fi, err)
	}
	f, _ := os.Open(filepath.Join(storeDir, lockName))
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Errorf("the lock was not released: %v", err)
	}
	if heldLock != nil {
		t.Error("heldLock not cleared")
	}
}
