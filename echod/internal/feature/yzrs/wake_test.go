//go:build !dot && !spot

package yzrs

import (
	"path/filepath"
	"testing"
	"time"
)

// Phase 3B: a score fires at the cutoff once per utterance.
func TestWakeJudge(t *testing.T) {
	j := wakeJudge{cutoff: 0.85}
	now := time.Now()
	if j.fire(0.84, now) {
		t.Fatal("fired under the cutoff")
	}
	if !j.fire(0.86, now) {
		t.Fatal("did not fire at the cutoff")
	}
	if j.fire(0.99, now.Add(wakeHold/2)) {
		t.Fatal("one utterance fired twice")
	}
	if !j.fire(0.9, now.Add(wakeHold+time.Millisecond)) {
		t.Fatal("a second call was swallowed")
	}
}

// The switch is on by default, survives a restart, and a bad file falls back.
func TestWakeSettings(t *testing.T) {
	old := wakeFile
	wakeFile = filepath.Join(t.TempDir(), "yzrs-wake.json")
	defer func() { wakeFile = old; wakeOff.Store(false) }()
	s := loadWakeSettings()
	if s.Off || s.Model != "hey_jarvis" || s.Cutoff != 0.85 {
		t.Fatalf("defaults %+v", s)
	}
	f := &Feature{}
	wakeOff.Store(false)
	f.ToggleWake()
	if f.WakeOn() || !loadWakeSettings().Off {
		t.Fatal("off not kept")
	}
	f.ToggleWake()
	if !f.WakeOn() || loadWakeSettings().Off {
		t.Fatal("on not kept")
	}
	if err := saveWakeSettings(wakeSettings{Model: "muse", Cutoff: 7}); err != nil {
		t.Fatal(err)
	}
	if s := loadWakeSettings(); s.Model != "muse" || s.Cutoff != 0.85 {
		t.Fatalf("cutoff out of range kept: %+v", s)
	}
}
