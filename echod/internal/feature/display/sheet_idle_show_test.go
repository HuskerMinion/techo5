//go:build !dot && !spot

package display

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The Show's settings close by themselves once nobody has touched them for sheetIdle, as the Spot's do
// (#799); a touch starts the wait again, and the lock is back on as they close.
func TestTheShowsSettingsCloseWhenLeftAlone(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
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
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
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

// pinFirstDisplay is a lit, idle clock on a device with the settings lock on, and Ask for the PIN to
// open Settings set to on.
func pinFirstDisplay(t *testing.T, on bool) *Display {
	t.Helper()
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Screen().Welcomed(true); err != nil {
		t.Fatal(err)
	}
	if err := security.Get().SetPIN("2468"); err != nil {
		t.Fatal(err)
	}
	if err := security.Get().SetLockToOpen(on); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pinPress("cancel")
		_ = security.Get().SetPIN("")
	})
	return &Display{r: testRenderer(), on: true, clockUp: true, poke: make(chan struct{}, 1), view: voice.State{Phase: "idle"}}
}

// With Ask for the PIN to open Settings on (#799), the swipe from the top edge puts the pad up, for the
// settings as a whole; a wrong PIN or Cancel leaves them shut, and the right one opens them.
func TestThePINFirstOpensTheSettings(t *testing.T) {
	d := pinFirstDisplay(t, true)
	swipe := func() { d.gesture(touch.Gesture{Kind: touch.SwipeDown, X: 480, Y: 5}) }
	swipe()
	if p := pinNow(time.Now()); d.sheet || !p.open || p.what != "" {
		t.Fatalf("the swipe: settings up %v, pad up %v for %q; want the pad for the settings and nothing open", d.sheet, p.open, p.what)
	}
	typePIN("0000")
	if d.sheet || !pinIsOpen() {
		t.Fatalf("a wrong PIN: settings up %v, pad up %v", d.sheet, pinIsOpen())
	}
	if c := config.Get().Security; c.LockFails != 1 {
		t.Errorf("the wrong PIN counted as %d tries, want 1", c.LockFails)
	}
	pinPress("cancel")
	if d.sheet {
		t.Fatal("Cancel opened the settings")
	}
	swipe()
	typePIN("2468")
	if !d.sheet || pinIsOpen() {
		t.Fatalf("the right PIN: settings up %v, pad up %v", d.sheet, pinIsOpen())
	}

	// Closed, the lock is back on, and Home Assistant's open asks as well.
	d.showSheet(false)
	security.Relock()
	if !d.OpenSheet("sound") || d.sheet || !pinIsOpen() {
		t.Fatalf("OpenSheet: settings up %v, pad up %v; want the pad first", d.sheet, pinIsOpen())
	}
	typePIN("2468")
	if !d.sheet || d.cat != catSound {
		t.Errorf("OpenSheet after the PIN: settings up %v on %v, want Sound", d.sheet, d.cat)
	}
}

// Off, as it always was (#719): the swipe opens the settings with no pad, the lock on or not.
func TestWithoutThePINFirstTheSettingsOpen(t *testing.T) {
	d := pinFirstDisplay(t, false)
	d.gesture(touch.Gesture{Kind: touch.SwipeDown, X: 480, Y: 5})
	if !d.sheet || pinIsOpen() {
		t.Fatalf("the swipe: settings up %v, pad up %v; want the settings and no pad", d.sheet, pinIsOpen())
	}
	if !security.Locked() {
		t.Error("opening the settings opened the lock")
	}
	// On with no PIN set, it means nothing.
	d.showSheet(false)
	if err := security.Get().SetLockToOpen(true); err != nil {
		t.Fatal(err)
	}
	if err := security.Get().SetPIN(""); err != nil {
		t.Fatal(err)
	}
	if !d.OpenSheet("general") || !d.sheet || pinIsOpen() {
		t.Errorf("with no PIN: settings up %v, pad up %v; want the settings and no pad", d.sheet, pinIsOpen())
	}
}

// The Privacy & Security card with the lock on: Ask for the PIN to open Settings under Settings lock,
// on. With SHOW_PREVIEW set, written there as settings-security-lock (golden).
func TestThePINFirstRowIsUnderTheLock(t *testing.T) {
	previewFont(t)
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := security.Get().SetPIN("2468"); err != nil {
		t.Fatal(err)
	}
	if err := security.Get().SetLockToOpen(true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = security.Get().SetPIN("") })
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	for _, panel := range []struct {
		name       string
		wide, high int
	}{{"", showWide, showHigh}, {"-show8", show8Wide, show8High}} {
		img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
		r := newRenderer(img)
		r.draw(scene{now: at, phase: "idle", showSheet: true, sheet: settings{cat: catSecurity, cardScroll: 55}})
		found := false
		for _, z := range r.zones {
			found = found || z.id == "locktoopen"
		}
		if !found {
			t.Errorf("%s: no Ask for the PIN to open Settings row on the card", panel.name)
		}
		if dir := os.Getenv("SHOW_PREVIEW"); dir != "" {
			f, err := os.Create(filepath.Join(dir, "settings-security-lock"+panel.name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
		}
	}
}

// With Ask for the PIN to open Settings on, the Show's alarms asked for from a dashboard tile or Home
// Assistant open with no PIN, but another tab from them asks for it first.
func TestTheShowsAlarmsOpenButOtherTabsAskFirst(t *testing.T) {
	d := pinFirstDisplay(t, true)
	t.Cleanup(func() { alarmsOnly.Store(false) })
	d.OpenSheet("alarms")
	if !d.sheet || d.cat != catAlarms || pinIsOpen() {
		t.Fatalf("alarms: up %v on %v, pad up %v; want the alarms and no pad", d.sheet, d.cat, pinIsOpen())
	}
	d.r.zones = []zone{{r: image.Rect(10, 10, 90, 90), kind: zoneCat, cat: catSecurity}}
	d.nextTap(50, 50)
	if !pinIsOpen() || d.cat == catSecurity {
		t.Fatalf("another tab from the alarms: pad up %v, tab %v; want the pad first", pinIsOpen(), d.cat)
	}
	typePIN("2468")
	if d.cat != catSecurity || alarmsOnly.Load() {
		t.Fatalf("after the PIN: tab %v, alarms only %v; want the tab", d.cat, alarmsOnly.Load())
	}
}
