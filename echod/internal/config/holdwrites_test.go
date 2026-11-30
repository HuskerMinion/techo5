package config

import (
	"path/filepath"
	"testing"
)

// While writes are held, a change is in memory at once but reaches the file only with the last
// release, and a release called twice does not take another hold's away.
func TestHeldWritesReachTheFileOnTheLastRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	onDisk := func() float64 {
		t.Helper()
		again, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		return again.Get().Wake.Slot(0).Threshold
	}
	set := func(v float64) {
		t.Helper()
		if err := st.Update(func(c *Config) { c.Wake.Words[0].Threshold = v }); err != nil {
			t.Fatal(err)
		}
	}
	set(0.9)

	outer := st.HoldWrites()
	inner := st.HoldWrites()
	set(0.91)
	set(0.92)
	if got := st.Get().Wake.Slot(0).Threshold; got != 0.92 {
		t.Fatalf("memory reads %v while held, want 0.92", got)
	}
	inner()
	inner()
	if got := onDisk(); got != 0.9 {
		t.Fatalf("the file reads %v with a hold still open, want 0.9", got)
	}
	outer()
	if got := onDisk(); got != 0.92 {
		t.Fatalf("the file reads %v after the last release, want 0.92", got)
	}

	// Unheld again: each change is written as it is made.
	set(0.93)
	if got := onDisk(); got != 0.93 {
		t.Fatalf("the file reads %v after an unheld change, want 0.93", got)
	}
}

// A checked change made while writes are held is on disk at once, and takes the held ones with it.
func TestACheckedChangeWritesWhatWasHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	release := st.HoldWrites()
	defer release()
	if err := st.Update(func(c *Config) { c.Wake.Words[0].Threshold = 0.95 }); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateChecked(func(c *Config) error { c.Speaker.Bass = 3; return nil }); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c := again.Get(); c.Wake.Slot(0).Threshold != 0.95 || c.Speaker.Bass != 3 {
		t.Fatalf("the file reads threshold %v, bass %v; want 0.95 and 3", c.Wake.Slot(0).Threshold, c.Speaker.Bass)
	}
}

// Flush writes what a hold is keeping without closing it, for the daemon stopping under a held stepper.
func TestFlushWritesWhatIsHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	release := st.HoldWrites()
	defer release()
	if err := st.Update(func(c *Config) { c.Speaker.Bass = 2 }); err != nil {
		t.Fatal(err)
	}
	st.Flush()
	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Get().Speaker.Bass; got != 2 {
		t.Fatalf("the file has bass %v after a flush, want 2", got)
	}
}
