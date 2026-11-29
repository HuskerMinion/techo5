//go:build !dot && !spot

package display

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
)

// The Show's settings close by themselves once nobody has touched them for sheetIdle, as the Spot's do
// (#799); a touch starts the wait again, and the lock is back on as they close.
func TestTheShowsSettingsCloseWhenLeftAlone(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := security.Get().SetPIN("2468"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pinPress("cancel")
		_ = security.Get().SetPIN("")
	})
	security.TryPIN("2468")
	d := &Display{poke: make(chan struct{}, 1), sheet: true}
	t0 := time.Now()
	d.sheetIdleLocked(t0)
	relockOnClose(d.sheet)
	d.sheetIdleLocked(t0.Add(sheetIdle - time.Second))
	if !d.sheet {
		t.Fatal("closed before sheetIdle")
	}
	d.touchedAt = t0.Add(50 * time.Second)
	d.sheetIdleLocked(t0.Add(sheetIdle + time.Second))
	if !d.sheet {
		t.Fatal("closed with a touch less than sheetIdle ago")
	}
	if security.Locked() {
		t.Fatal("the lock came back while the settings were still up")
	}
	d.sheetIdleLocked(d.touchedAt.Add(sheetIdle + time.Second))
	relockOnClose(d.sheet)
	if d.sheet {
		t.Fatal("still open sheetIdle after the last touch")
	}
	if !security.Locked() {
		t.Error("closed by itself, the settings left the lock open")
	}
}

// Never in the middle of something: the PIN pad over the settings, an alarm in its editor, the custom
// colors editor, a finger on the page, the Wi-Fi pages and the camera test. Once that is over, the wait
// starts from then, not from the last touch before it.
func TestTheShowsSettingsStayUpMidEdit(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { pinPress("cancel") })
	for name, edit := range map[string]struct{ on, off func(*Display) }{
		"pin pad":     {func(*Display) { openPIN("SSH", nil) }, func(*Display) { pinPress("cancel") }},
		"alarm":       {func(d *Display) { d.draft = &alarmDraft{} }, func(d *Display) { d.draft = nil }},
		"colors":      {func(d *Display) { d.colors = true }, func(d *Display) { d.colors = false }},
		"dragging":    {func(d *Display) { d.dragging = true }, func(d *Display) { d.dragging = false }},
		"wifi pages":  {func(d *Display) { d.wifiOpen = true }, func(d *Display) { d.wifiOpen = false }},
		"camera test": {func(d *Display) { d.camtest = &camTest{} }, func(d *Display) { d.camtest = nil }},
	} {
		d := &Display{poke: make(chan struct{}, 1), sheet: true}
		// The pad closes itself after pinIdle untouched: a later time is in its past.
		t0 := time.Now().Add(-10 * time.Minute)
		d.sheetIdleLocked(t0)
		edit.on(d)
		at := time.Now()
		d.sheetIdleLocked(at)
		if !d.sheet {
			t.Errorf("%s: closed mid-edit", name)
			continue
		}
		edit.off(d)
		d.sheetIdleLocked(at.Add(sheetIdle - time.Second))
		if !d.sheet {
			t.Errorf("%s: closed less than sheetIdle after the edit", name)
		}
		d.sheetIdleLocked(at.Add(sheetIdle + time.Second))
		if d.sheet {
			t.Errorf("%s: still up sheetIdle after the edit", name)
		}
	}
}
