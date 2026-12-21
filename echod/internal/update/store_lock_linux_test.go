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
			dotLayout(t)
			writeGate(t, storeRoot())
			before := snapshot(t, storeRoot())
			err := c.run()
			if !errors.Is(err, ErrMoveInProgress) || !strings.Contains(err.Error(), "updates wait until it finishes") {
				t.Fatalf("err = %v, want ErrMoveInProgress", err)
			}
			if ran() || *reboots != 0 || !sameTree(before, snapshot(t, storeRoot())) {
				t.Errorf("refused, yet ran=%v reboots=%d or the store changed", ran(), *reboots)
			}
		})
	}
}

// A gate that appears while the lock is being waited for is seen again under the lock.
func TestGateIsRecheckedUnderTheLock(t *testing.T) {
	good := [2]string{"good", release40}
	rollbackRig(t, "b", map[string][2]string{"a": good, "b": good}, 0, nil)
	dotLayout(t)
	old := lockWait
	lockWait = 5 * time.Second
	defer func() { lockWait = old }()
	other, err := os.OpenFile(filepath.Join(storeRoot(), lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	fd := int(other.Fd())
	syscall.Flock(fd, syscall.LOCK_EX)
	// The gate goes up while the lock is held, then the lock is let go. The goroutine is waited for
	// before the descriptor is closed.
	root := storeRoot()
	done := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		err := os.WriteFile(filepath.Join(root, gateName), []byte("state=go\n"), 0o644)
		syscall.Flock(fd, syscall.LOCK_UN)
		done <- err
	}()
	err = RollBack(nil)
	if gerr := <-done; gerr != nil {
		t.Fatal(gerr)
	}
	if !errors.Is(err, ErrMoveInProgress) {
		t.Fatalf("err = %v, want ErrMoveInProgress", err)
	}
}

// A lock another descriptor holds is waited for a bounded time, then the writer fails closed with
// nothing written.
func TestLockHeldElsewhereFailsClosed(t *testing.T) {
	good := [2]string{"good", release40}
	ran, reboots := rollbackRig(t, "b", map[string][2]string{"a": good, "b": good}, 0, nil)
	dotLayout(t)
	old := lockWait
	lockWait = 300 * time.Millisecond
	defer func() { lockWait = old }()
	other, err := os.OpenFile(filepath.Join(storeRoot(), lockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	syscall.Flock(int(other.Fd()), syscall.LOCK_EX)
	before := snapshot(t, storeRoot())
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
	if ran() || *reboots != 0 || !sameTree(before, snapshot(t, storeRoot())) {
		t.Errorf("fail closed, yet ran=%v reboots=%d or the store changed", ran(), *reboots)
	}
}

// Without the gate the rollback goes ahead; slotctl gets the lock file as descriptor 3 with
// T5_LOCK_FD=3, the file is 0600, and the lock is free again afterwards.
func TestChildGetsTheLockAsFd3(t *testing.T) {
	good := [2]string{"good", release40}
	rollbackRig(t, "b", map[string][2]string{"a": good, "b": good}, 0, nil)
	dotLayout(t)
	rec := filepath.Join(t.TempDir(), "fd")
	fdTool(t, rec)
	if err := RollBack(nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(rec)
	want := "fd=3\n" + filepath.Join(storeRoot(), lockName)
	if strings.TrimSpace(string(b)) != want {
		t.Fatalf("child saw %q, want %q", b, want)
	}
	fi, err := os.Stat(filepath.Join(storeRoot(), lockName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("lock file: %v %v", fi, err)
	}
	f, _ := os.Open(filepath.Join(storeRoot(), lockName))
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Errorf("the lock was not released: %v", err)
	}
	if heldLock != nil {
		t.Error("heldLock not cleared")
	}
}

// dotLayout moves the rig's store under storeDir/techo5 with its marker, as the Dot's ramdisk binds it.
func dotLayout(t *testing.T) {
	t.Helper()
	ents, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(storeDir, "techo5")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if err := os.Rename(filepath.Join(storeDir, e.Name()), filepath.Join(root, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".techo5-store"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// On any other layout (the Show and Spot store, read-only while running) there is no gate and no lock:
// the writers go on as before and nothing is created.
func TestNonDotLayoutHasNoGateOrLock(t *testing.T) {
	good := [2]string{"good", release40}
	rec := filepath.Join(t.TempDir(), "fd")
	rollbackRig(t, "b", map[string][2]string{"a": good, "b": good}, 0, nil)
	fdTool(t, rec)
	os.Chmod(storeDir, 0o555)
	defer os.Chmod(storeDir, 0o755)
	if err := RollBack(nil); err != nil {
		t.Fatalf("rollback on a read-only flat store: %v", err)
	}
	// No lock descriptor named, and descriptor 3 is not the store's lock. Descriptor 3 may be open for
	// some other reason: a test run under a build lock of its own hands that one down.
	b, _ := os.ReadFile(rec)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if lines[0] != "fd=" || (len(lines) > 1 && lines[1] == filepath.Join(storeDir, lockName)) {
		t.Errorf("child saw %q, want no lock descriptor", b)
	}
	if _, err := os.Lstat(filepath.Join(storeDir, lockName)); err == nil {
		t.Error("a lock file was created")
	}
	if GateUp() {
		t.Error("GateUp on a flat store")
	}
	if rel, err := lockStore(); err != nil || heldLock != nil {
		t.Errorf("lockStore: %v held=%v", err, heldLock)
	} else {
		rel()
	}
}
