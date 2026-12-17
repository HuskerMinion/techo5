//go:build !dot

package display

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// A change in the room's light arrives as one reading, or a few while it settles, and then the sensor
// goes quiet: the input layer drops a value equal to the last, so a steady room sends nothing. Each
// reading moves the backlight only part of the way, so it has to keep moving between readings, or it
// is left short of the room's level until something else relights the screen - which is what the
// auto-brightness switch and the brightness arrows were doing.
func TestAutoBrightnessFinishesWithoutMoreReadings(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "config.json"))

	d := &Display{on: true, autoOn: true, ceiling: 100}
	d.relight(true)
	d.mu.Lock()
	target := d.level
	d.level = 1 // where the backlight stood before the room changed
	d.mu.Unlock()

	d.relight(false) // the one reading the change sent
	d.mu.Lock()
	partway := d.level
	d.mu.Unlock()
	if math.Abs(target-partway) < 1 {
		t.Fatalf("one reading took the backlight to %.1f, all the way to %.1f: nothing left to test", partway, target)
	}

	for range 100 {
		d.settleStep()
	}
	d.mu.Lock()
	got := d.level
	d.mu.Unlock()
	if math.Abs(target-got) > 0.5 {
		t.Fatalf("with no more readings the backlight stopped at %.1f of %.1f (it was %.1f after the reading)", got, target, partway)
	}
}

// Close enough is the target itself: the settled backlight is the room's level, not the step under it
// that smoothing alone stops on.
func TestSettleLandsOnTheTarget(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "config.json"))

	d := &Display{on: true, autoOn: true, ceiling: 100}
	d.relight(true)
	d.mu.Lock()
	target := d.level
	d.level = 1
	d.mu.Unlock()
	d.relight(false) // the one reading the change sent
	for range 100 {
		d.settleStep()
	}
	d.mu.Lock()
	got, settled := d.level, d.settled
	d.mu.Unlock()
	if got != target || !settled {
		t.Fatalf("settled=%t at %.3f, want exactly %.3f", settled, got, target)
	}
}

// A non-setting jump (such as undimming after idle) keeps the dimLux hold so a hand shading the
// light sensor does not drop the panel straight to the dark-room level, whereas a setting change
// (relightNow) or the panel turning off and back on resets the hold and follows the room at once.
func TestRelightJumpKeepsLuxHoldUntilSettingOrPowerChange(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "config.json"))
	if err := config.Set().Screen().Night(nightNever); err != nil {
		t.Fatal(err)
	}
	lux := 300.0
	oldLux := roomLux
	roomLux = func() (float64, bool) { return lux, true }
	t.Cleanup(func() { roomLux = oldLux })

	d := &Display{on: true, autoOn: true, ceiling: 100}
	d.relightNow()
	d.mu.Lock()
	bright := d.level
	d.mu.Unlock()

	// Hand shades the sensor: relight(true) jumps to target without clearing the 3 s hold.
	lux = 1.0
	d.relight(true)
	d.mu.Lock()
	held, waiting := d.level, d.dimLux.waiting()
	d.mu.Unlock()
	if held != bright || !waiting {
		t.Fatalf("after shaded relight(true): level=%.1f waiting=%v, want %.1f held and waiting", held, waiting, bright)
	}

	// A setting change (relightNow) resets the hold and follows the current room reading immediately.
	d.relightNow()
	d.mu.Lock()
	dark, waiting := d.level, d.dimLux.waiting()
	d.mu.Unlock()
	if dark >= bright || waiting {
		t.Fatalf("after relightNow: level=%.1f waiting=%v, want under %.1f and not waiting", dark, waiting, bright)
	}

	// Turning the panel off clears the hold so coming back on starts fresh from the room as it is.
	lux = 300.0
	d.relightNow()
	d.mu.Lock()
	d.on = false
	d.mu.Unlock()
	d.relight(false)
	lux = 1.0
	d.mu.Lock()
	d.on = true
	d.mu.Unlock()
	d.relight(true)
	d.mu.Lock()
	woke := d.level
	d.mu.Unlock()
	if woke >= bright {
		t.Fatalf("after turning back on in a dark room: level=%.1f, want under %.1f", woke, bright)
	}
}
