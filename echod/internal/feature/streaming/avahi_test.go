package streaming

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// busOnItsWay is a dbus-daemon that runs without its socket. started is where a second one, started by
// ensureBus, would leave its mark.
func busOnItsWay(t *testing.T, wait time.Duration) (started string) {
	t.Helper()
	sock, path, lock, w, running := busSocket, dbusPath, busStarting, busWait, busRunning
	t.Cleanup(func() { busSocket, dbusPath, busStarting, busWait, busRunning = sock, path, lock, w, running })
	dir := t.TempDir()
	started = filepath.Join(dir, "started")
	busSocket, busStarting = filepath.Join(dir, "socket"), filepath.Join(dir, "starting")
	dbusPath = filepath.Join(dir, "dbus-daemon")
	if err := os.WriteFile(dbusPath, []byte("#!/bin/sh\n: > "+started+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	busWait = wait
	busRunning = func() bool { return true }
	return started
}

func TestABusOnItsWayIsWaitedFor(t *testing.T) {
	started := busOnItsWay(t, 10*time.Second)
	go func(socket string) {
		time.Sleep(200 * time.Millisecond)
		_ = os.WriteFile(socket, nil, 0o600)
	}(busSocket)
	ensureBus()
	if _, err := os.Stat(busSocket); err != nil {
		t.Errorf("returned before the socket was there: %v", err)
	}
	if _, err := os.Stat(started); err == nil {
		t.Error("started a second bus")
	}
}

func TestABusThatNeverComesIsLeftAlone(t *testing.T) {
	started := busOnItsWay(t, 300*time.Millisecond)
	begun := time.Now()
	ensureBus()
	if took := time.Since(begun); took < busWait || took > 5*time.Second {
		t.Errorf("gave up after %v, want about %v", took, busWait)
	}
	if _, err := os.Stat(started); err == nil {
		t.Error("started a second bus beside the one running")
	}
}
