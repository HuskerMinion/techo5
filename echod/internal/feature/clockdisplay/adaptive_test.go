package clockdisplay

import (
	"bytes"
	"log/slog"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/segclock"
)

// The curve: nothing in the dark, all of the brightness set from 500 lux up, and a log scale between, on
// which 10 lux is a little below halfway. The level never goes under the least visible one unless the brightness
// set is under it.
func TestAdaptiveCurve(t *testing.T) {
	for _, c := range []struct {
		lux, want float64
	}{
		{0, 0},
		{10, 0.38572},
		{100, 0.74239},
		{500, 1},
		{5000, 1},
	} {
		if got := fractionOf(math.Log10(1 + c.lux)); math.Abs(got-c.want) > 1e-4 {
			t.Errorf("at %.1f lx the fraction is %v, want %v", c.lux, got, c.want)
		}
	}
	for _, c := range []struct {
		ceiling int
		frac    float64
		want    int
	}{
		{255, 1, 255},
		{102, 0.5, 26},  // looking half as bright is a quarter of the value
		{168, 0.45, 34}, // 45% as bright is about a fifth of the value
		{102, 0, 7},     // a dark room
		{3, 0, 3},       // a brightness set under the least visible level is kept
	} {
		if got := adaptiveLevel(c.ceiling, 7, c.frac); got != c.want {
			t.Errorf("adaptiveLevel(%d, %v) = %d, want %d", c.ceiling, c.frac, got, c.want)
		}
	}

	// A readout with no module brightness keeps the least frame value that is sure to be seen.
	if got := adaptiveLevel(102, 16, 0); got != 16 {
		t.Errorf("by the frame alone, in the dark: %d, want 16", got)
	}

	// At 40%, 102 from 500 lux up, and dimmer at 100.
	lvl := func(lux float64) byte { return level(40, 7, false, true, fractionOf(math.Log10(1+lux)), false) }
	if lvl(500) != 102 || lvl(1000) != 102 || lvl(100) >= 102 {
		t.Errorf("at 100, 500 and 1000 lux: %d, %d and %d; want under 102, then 102", lvl(100), lvl(500), lvl(1000))
	}

	// The calibration points measured on Ganache at a 50% brightness ceiling.
	for _, c := range []struct {
		lux  float64
		want byte
	}{
		{3, 7},
		{80, 64},
		{513, 128},
	} {
		if got := level(50, 7, false, true, fractionOf(math.Log10(1+c.lux)), false); got != c.want {
			t.Errorf("at %.0f lux: brightness %d, want %d", c.lux, got, c.want)
		}
	}
}

// A reading that wavers leaves the level as it is; a lamp switched on moves it over several readings, not
// at once, and in steps of adaptiveStep or more until it reaches full.
func TestSmoothingAndHysteresis(t *testing.T) {
	var r roomLight
	now := at(20, 0, 0)
	if !r.add(10, now) {
		t.Fatal("the first reading set no fraction")
	}
	start, ok := r.fraction()
	if !ok || math.Abs(start-0.38572) > 1e-4 {
		t.Fatalf("after the first reading: %v, %v; want 0.38572", start, ok)
	}

	for i := range 30 {
		now = now.Add(luxEvery)
		lux := 8.0
		if i%2 == 1 {
			lux = 12
		}
		if r.add(lux, now) {
			f, _ := r.fraction()
			t.Fatalf("a wavering reading moved the fraction to %v", f)
		}
	}

	now = now.Add(luxEvery)
	r.add(1000, now)
	f, _ := r.fraction()
	if f <= start+adaptiveStep || f >= 0.8 {
		t.Errorf("one reading after the lamp: %v, want a step up from %v, not the whole way", f, start)
	}
	last := f
	for range 30 {
		now = now.Add(luxEvery)
		if r.add(1000, now) {
			f, _ := r.fraction()
			if f-last < adaptiveStep && f != 1 {
				t.Errorf("a step of %v, under adaptiveStep", f-last)
			}
			last = f
		}
	}
	if f, _ := r.fraction(); f != 1 {
		t.Errorf("a minute after the lamp: %v, want full", f)
	}
}

// The display reads the sensor every luxEvery, not at every step, and dims to the room.
func TestTheRoomDimsTheReadout(t *testing.T) {
	w := &world{now: at(21, 0, 0), lux: 0}
	d, path := w.display(t, config.Defaults())
	d.lux = d.findLux() // as Run does
	clock := d.readout()

	if wait := d.step(clock); wait > luxEvery+slack {
		t.Errorf("waits %v with adaptive brightness on, want at most %v", wait, luxEvery+slack)
	}
	if got, want := shown(t, path), frameOf(" 900", true, false, false, 16); got != want {
		t.Errorf("a dark room:\n got %q\nwant %q", got, want)
	}
	w.now = w.now.Add(luxEvery / 2)
	d.step(clock)
	if w.reads != 1 {
		t.Errorf("read %d times within luxEvery, want once", w.reads)
	}

	// The lamp goes on; 80 seconds on, the smoothing has caught up and the minute has turned, and the
	// readout is at the brightness set.
	w.lux = 1000
	for range 40 {
		w.now = w.now.Add(2 * time.Second)
		d.step(clock)
	}
	if got, want := shown(t, path), frameOf(" 901", true, false, false, 102); got != want {
		t.Errorf("a lit room:\n got %q\nwant %q", got, want)
	}

	// With quiet hours too, the dimmer of the two, once it has faded there.
	w.quiet = true
	d.step(clock)
	w.now = w.now.Add(fadeTime)
	d.step(clock)
	if got, want := shown(t, path), frameOf(" 901", true, false, false, 15); got != want {
		t.Errorf("a lit room in quiet hours:\n got %q\nwant %q", got, want)
	}

	// Turned off, the brightness set, and no more reading.
	d.adaptive.OnCommand(false)
	w.quiet, w.lux = false, 0
	reads := w.reads
	for range 3 {
		w.now = w.now.Add(luxEvery)
		d.step(clock)
	}
	if w.reads != reads {
		t.Errorf("read the sensor %d times with adaptive brightness off", w.reads-reads)
	}
	if got, want := shown(t, path), frameOf(" 901", true, false, false, 102); got != want {
		t.Errorf("adaptive off in a dark room:\n got %q\nwant %q", got, want)
	}
	if len(w.adaptive) != 1 || w.adaptive[0] {
		t.Errorf("saved %v", w.adaptive)
	}
}

// With no sensor, adaptive brightness works as off, and Run says so once.
func TestNoSensorIsAdaptiveOff(t *testing.T) {
	var buf bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })

	w := &world{now: at(21, 0, 0), noSensor: true}
	d, path := w.display(t, config.Defaults())
	d.lux = d.findLux()
	clock := d.readout()
	for range 3 {
		d.step(clock)
		w.now = w.now.Add(luxEvery)
	}
	if got, want := shown(t, path), frameOf(" 900", true, false, false, 102); got != want {
		t.Errorf("no sensor:\n got %q\nwant %q", got, want)
	}

	runUntilDrawn(t, d, path, frameOf(" 900", true, false, false, 102))()
	if n := strings.Count(buf.String(), "no light sensor found"); n != 1 {
		t.Errorf("said %d times, want once:\n%s", n, buf.String())
	}
}

// Every change from Home Assistant is logged as a setting changed, by its object id.
func TestChangesAreLogged(t *testing.T) {
	var buf bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })

	d, _ := (&world{now: at(8, 0, 0)}).display(t, config.Defaults())
	d.sw.OnCommand(false)
	d.bright.OnCommand(30)
	d.adaptive.OnCommand(false)
	d.format.OnCommand(clock24Label)
	for _, id := range []string{
		"clock_display", "clock_display_brightness", "clock_display_adaptive_brightness", "clock_display_format",
	} {
		if !strings.Contains(buf.String(), `msg="setting changed" setting=`+id+" ") {
			t.Errorf("no setting changed line for %s:\n%s", id, buf.String())
		}
	}
}

// A setting that could not be saved is not applied, and its entity goes back to what is in force.
func TestASettingNotSavedIsNotApplied(t *testing.T) {
	d, _ := (&world{now: at(8, 0, 0)}).display(t, config.Defaults())
	d.saveBright = func(int) error { return os.ErrPermission }
	d.bright.OnCommand(80)
	if d.bright.Get() != config.DefaultClockBrightness {
		t.Errorf("brightness shown %v after a failed save, want %d", d.bright.Get(), config.DefaultClockBrightness)
	}
	d.mu.Lock()
	lvl := d.cfg.level
	d.mu.Unlock()
	if lvl != config.DefaultClockBrightness {
		t.Errorf("brightness in force %d after a failed save", lvl)
	}
}

// A reading that fails is left out: the readout stays where the readings before it put it.
func TestAFailedReadLeavesTheLevel(t *testing.T) {
	w := &world{now: at(21, 0, 0), lux: 1000}
	d, path := w.display(t, config.Defaults())
	d.lux = d.findLux()
	clock := d.readout()
	d.step(clock)
	w.lux, w.luxFails = 0, true
	for range 10 {
		w.now = w.now.Add(luxEvery)
		d.step(clock)
	}
	if w.reads != 11 {
		t.Errorf("read %d times, want 11", w.reads)
	}
	if got, want := shown(t, path), frameOf(" 900", true, false, false, 102); got != want {
		t.Errorf("after failed reads:\n got %q\nwant %q", got, want)
	}
}

// Turned off and on again, the readout starts from the room as it is then: no average carried over from
// before it was off, and no fade from the level it had.
func TestOffAndOnStartsFromTheRoom(t *testing.T) {
	w := &world{now: at(21, 0, 0), lux: 1000}
	d, path := w.display(t, config.Defaults())
	d.lux = d.findLux()
	clock := d.readout()
	d.step(clock)
	if got, want := shown(t, path), frameOf(" 900", true, false, false, 102); got != want {
		t.Fatalf("a lit room:\n got %q\nwant %q", got, want)
	}

	d.sw.OnCommand(false)
	w.now = w.now.Add(luxEvery)
	d.step(clock)
	if got := shown(t, path); got != (segclock.Frame{}).String() {
		t.Fatalf("off: %q, want a dark readout", got)
	}

	w.lux = 0
	d.sw.OnCommand(true)
	w.now = w.now.Add(luxEvery)
	d.step(clock)
	if got, want := shown(t, path), frameOf(" 900", true, false, false, 16); got != want {
		t.Errorf("on again in a dark room:\n got %q\nwant %q", got, want)
	}
}
