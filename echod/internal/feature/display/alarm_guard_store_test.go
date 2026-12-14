//go:build !dot && !spot

package display

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The keypad's back-off outlives a restart: kept after each code not accepted, taken up again at start,
// never longer than the longest lockout whatever the clock did, and gone once a code is accepted.
func TestTheAlarmBackOffOutlivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alarm-guard.json")
	g := &alarmGuard
	reset := func() {
		g.mu.Lock()
		g.fails, g.next, g.until, g.pend = 0, 0, time.Time{}, nil
		alarmGuardPath = ""
		g.mu.Unlock()
	}
	reset()
	t.Cleanup(reset)

	now := time.Now()
	loadAlarmGuard(path, now) // nothing kept yet
	for range alarmTries {
		alarmRejected(now)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("not kept: %v", err)
	}
	reset()
	if alarmLocked(now) != 0 {
		t.Fatal("reset did not unlock")
	}
	loadAlarmGuard(path, now) // a restart
	if l := alarmLocked(now); l < alarmFirst-time.Second || l > alarmFirst {
		t.Errorf("locked %v after the restart, want about %v", l, alarmFirst)
	}
	reset()
	loadAlarmGuard(path, now.Add(-time.Hour)) // the clock went back an hour
	if l := alarmLocked(now.Add(-time.Hour)); l > alarmLongest {
		t.Errorf("locked %v, more than the longest", l)
	}
	g.mu.Lock()
	alarmAcceptedLocked()
	g.mu.Unlock()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("still kept after a code was accepted: %v", err)
	}
}
