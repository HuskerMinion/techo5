//go:build !dot && !spot

package display

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The keypad's back-off outlives a restart (owner, 2026-12-14): kept in memory only, pulling the plug
// after every third wrong code would have made guessing about three times faster than the lockouts allow.
// It is written only when a code is not accepted, and taken away when one is, a few bytes each time.

// alarmGuardPath is where it is kept; empty (tests, until the display starts) keeps it in memory only.
var alarmGuardPath string

type savedAlarmGuard struct {
	Fails  int   `json:"fails"`
	NextMS int64 `json:"next_ms"`
	Until  int64 `json:"until_unix_ms"`
	// LeftMS is what was left of the lockout when it was kept: a clock that starts early (before the
	// network sets it) makes Until look far off, and this bounds it ([ring]'s check).
	LeftMS int64 `json:"left_ms"`
}

// loadAlarmGuard takes up the back-off the last run left, and keeps it at path from now on.
func loadAlarmGuard(path string, now time.Time) {
	g := &alarmGuard
	g.mu.Lock()
	defer g.mu.Unlock()
	alarmGuardPath = path
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var s savedAlarmGuard
	if json.Unmarshal(b, &s) != nil {
		return
	}
	g.fails = min(max(s.Fails, 0), alarmTries-1)
	if s.NextMS > 0 {
		g.next = min(max(time.Duration(s.NextMS)*time.Millisecond, alarmFirst), alarmLongest)
	}
	if s.Until > 0 {
		// What is left, by the wall clock and by what was left when it was kept, whichever is less, and
		// never more than the longest; held from now on the monotonic clock, so a wall clock stepping
		// later does not stretch it. One already over is forgotten, and the file says so.
		left := min(time.UnixMilli(s.Until).Sub(now), alarmLongest)
		if s.LeftMS > 0 {
			left = min(left, time.Duration(s.LeftMS)*time.Millisecond)
		}
		if left > 0 {
			g.until = now.Add(left)
		} else {
			saveAlarmGuardLocked()
		}
	}
	slog.Info("dashboard alarm: keypad back-off taken up from the last run", "fails", g.fails, "locked", max(g.until.Sub(now), 0).Round(time.Second))
}

// saveAlarmGuardLocked keeps the back-off as it is now; alarmGuard.mu is held.
func saveAlarmGuardLocked() {
	path := alarmGuardPath
	if path == "" {
		return
	}
	g := &alarmGuard
	if g.fails == 0 && g.next == 0 && g.until.IsZero() {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("dashboard alarm: the keypad back-off could not be cleared", "err", err)
		}
		return
	}
	s := savedAlarmGuard{Fails: g.fails, NextMS: g.next.Milliseconds()}
	if !g.until.IsZero() {
		s.Until = g.until.UnixMilli()
		s.LeftMS = max(time.Until(g.until), time.Millisecond).Milliseconds()
	}
	b, _ := json.Marshal(s)
	if err := writeSynced(path, b); err != nil {
		slog.Warn("dashboard alarm: the keypad back-off could not be kept", "path", path, "err", err)
	}
}

// writeSynced puts b at path through a synced temporary file and a synced folder: the plug pulled the
// moment after a wrong code is the case this is for, so the page cache is not enough (Gemini).
func writeSynced(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// alarmGuardFile is where the display keeps it on the device.
func alarmGuardFile() string { return filepath.Join(layout.StateDir, "alarm-guard.json") }
