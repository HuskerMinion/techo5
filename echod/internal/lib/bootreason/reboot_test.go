//go:build linux

package bootreason

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// stubReboot keeps a test's Reboot off the machine it runs on: no reboot, no sync of its disks (which
// under a build's writes took 5 to 9 s and failed the test that timed the hooks), a mark in a folder
// of the test's own and no hooks but the test's. It gives the hooks wait, which a hook that never
// returns uses up in full.
func stubReboot(t *testing.T, wait time.Duration, fn func() error) (synced *int) {
	t.Helper()
	oldReboot, oldFlush, oldMark, oldHooks, oldTime := reboot, flush, markFile, hooks, hookTime
	t.Cleanup(func() { reboot, flush, markFile, hooks, hookTime = oldReboot, oldFlush, oldMark, oldHooks, oldTime })
	markFile = filepath.Join(t.TempDir(), "restart-reason")
	hooks = nil
	hookTime = wait
	synced = new(int)
	flush = func() { *synced++ }
	reboot = fn
	return synced
}

// Every reboot runs what was registered first, and a reboot that fails takes its mark back.
func TestRebootRunsTheHooksFirst(t *testing.T) {
	var order []string
	synced := stubReboot(t, time.Minute, func() error { order = append(order, "reboot"); return errors.New("refused") })
	BeforeReboot(func() { order = append(order, "hook") })
	if err := Reboot(Restart); err == nil {
		t.Fatal("a failed reboot said nothing")
	}
	if len(order) != 2 || order[0] != "hook" || order[1] != "reboot" {
		t.Errorf("ran %v", order)
	}
	if *synced != 1 {
		t.Errorf("synced %d times before the reboot, want once", *synced)
	}
	if _, err := os.Stat(markFile); err == nil {
		t.Error("a failed reboot left its mark")
	}
}

// A hook that panics or never returns does not stop the reboot. That Reboot comes back at all is the
// proof: the stuck hook is let go only after it, so no clock is read, and a busy machine cannot fail it.
func TestAStuckOrPanickingHookDoesNotStopTheReboot(t *testing.T) {
	rebooted := false
	stubReboot(t, 20*time.Millisecond, func() error { rebooted = true; return nil })
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	BeforeReboot(func() { panic("a hook went wrong") })
	BeforeReboot(func() { <-stuck })
	if err := Reboot(Restart); err != nil {
		t.Fatal(err)
	}
	if !rebooted {
		t.Fatal("did not reboot")
	}
	if b, err := os.ReadFile(markFile); err != nil || string(b) != Restart+"\n" {
		t.Errorf("the mark reads %q (%v), want restart", b, err)
	}
}
