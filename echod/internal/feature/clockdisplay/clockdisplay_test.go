package clockdisplay

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/segclock"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

func at(hh, mm, ss int) time.Time {
	return time.Date(2026, time.November, 3, hh, mm, ss, 0, time.Local)
}

func TestClockText(t *testing.T) {
	for _, c := range []struct {
		hh, mm   int
		h12, h24 string
	}{
		{0, 5, "1205", "0005"},
		{9, 5, " 905", "0905"},
		{12, 30, "1230", "1230"},
		{13, 45, " 145", "1345"},
		{23, 59, "1159", "2359"},
	} {
		now := at(c.hh, c.mm, 0)
		if got := clockText(now, false); got != c.h12 {
			t.Errorf("%02d:%02d in 12 hours is %q, want %q", c.hh, c.mm, got, c.h12)
		}
		if got := clockText(now, true); got != c.h24 {
			t.Errorf("%02d:%02d in 24 hours is %q, want %q", c.hh, c.mm, got, c.h24)
		}
	}
}

// Under an hour a countdown is MM:SS, an hour or more H:MM, the seconds rounded up; each comes with how
// long until it changes.
func TestCountdown(t *testing.T) {
	ms := time.Millisecond
	for _, c := range []struct {
		left time.Duration
		text string
		step time.Duration
	}{
		{0, "0000", time.Second},
		{300 * ms, "0001", 300 * ms},
		{59*time.Second + 500*ms, "0100", 500 * ms},
		{5 * time.Minute, "0500", time.Second},
		{59*time.Minute + 59*time.Second, "5959", time.Second},
		{59*time.Minute + 59*time.Second + 200*ms, " 100", 200 * ms},
		{time.Hour, " 100", time.Second},
		{time.Hour + time.Minute, " 101", time.Second},
		{2*time.Hour - time.Second, " 159", time.Minute},
		{12*time.Hour + 30*time.Minute, "1230", time.Second},
		{150 * time.Hour, "9959", time.Second},
		{-time.Second, "0000", time.Second},
	} {
		text, step := countdown(c.left)
		if text != c.text || step != c.step {
			t.Errorf("countdown(%v) = %q, %v; want %q, %v", c.left, text, step, c.text, c.step)
		}
	}
}

// What the readout shows, and how long it holds: the time to the next minute; a running timer's time
// left, with its dot; a ringing timer's 00:00 half of each second; dashes before the clock is set.
func TestFace(t *testing.T) {
	now := at(7, 30, 15)
	f, wait := face(now, true, timers{}, alarms{set: true}, "", time.Time{})
	if f.Text != "0730" || !f.Colon || f.Timer || !f.Alarm || wait != 45*time.Second+slack {
		t.Errorf("the time: %+v for %v", f, wait)
	}

	f, wait = face(now, true, timers{running: true, left: 90 * time.Second}, alarms{}, "", time.Time{})
	if f.Text != "0130" || !f.Colon || !f.Timer || f.Alarm || wait != time.Second+slack {
		t.Errorf("a countdown: %+v for %v", f, wait)
	}

	// A countdown in hours is looked at again on the minute anyway.
	f, wait = face(now, true, timers{running: true, left: 2*time.Hour - time.Second}, alarms{}, "", time.Time{})
	if f.Text != " 159" || wait != 45*time.Second+slack {
		t.Errorf("a countdown in hours: %+v for %v", f, wait)
	}

	ringing := timers{ringing: true}
	f, wait = face(now, false, ringing, alarms{}, "", time.Time{})
	if f.Text != "0000" || !f.Colon || wait != 500*time.Millisecond+slack {
		t.Errorf("ringing, lit: %+v for %v", f, wait)
	}
	f, wait = face(now.Add(700*time.Millisecond), false, ringing, alarms{set: true}, "", time.Time{})
	dark := (segclock.Face{Alarm: true}).Frame(1)
	if f.Colon || f.Frame(1) != dark || wait != 300*time.Millisecond+slack {
		t.Errorf("ringing, dark: %+v for %v", f, wait)
	}

	// Before the clock is set, dashes, looked at again every second so the time comes up when it is.
	f, wait = face(time.Date(2010, time.January, 1, 0, 3, 0, 0, time.Local), false, timers{}, alarms{}, "", time.Time{})
	if f.Text != "----" || wait > time.Second {
		t.Errorf("before the clock is set: %q for %v", f.Text, wait)
	}
}

func TestLevel(t *testing.T) {
	for _, c := range []struct {
		percent int
		quiet   bool
		want    byte
	}{
		{100, false, 255},
		{config.DefaultClockBrightness, false, 102},
		{1, false, 3},
		{100, true, 38},
		{config.DefaultClockBrightness, true, 15},
		{5, true, 10}, // 13 dimmed would be 2: kept at 10
		{3, true, 8},  // already at or below 10: left as it is
	} {
		if got := level(c.percent, 16, c.quiet, false, 0, false); got != c.want {
			t.Errorf("level(%d, quiet %v) = %d, want %d", c.percent, c.quiet, got, c.want)
		}
	}
}

// Quiet hours and the room's light each dim the brightness set, and the dimmer of the two is taken;
// nothing dims a readout showing something ringing.
func TestQuietAndAdaptiveTakeTheLower(t *testing.T) {
	for _, c := range []struct {
		percent        int
		quiet, ringing bool
		frac           float64
		want           byte
	}{
		{40, false, false, 1, 102},
		{40, false, false, 0.5, 22},
		{40, true, false, 0.5, 15},    // quiet's 15 under adaptive's 22
		{40, true, false, 0.1, 15},    // quiet's 15 under adaptive's least, 16
		{100, true, false, 0.35, 25},  // adaptive's 25 under quiet's 38
		{100, false, false, 0.05, 16}, // never under the least visible level
		{40, true, true, 0.1, 102},    // ringing
	} {
		if got := level(c.percent, 16, c.quiet, true, c.frac, c.ringing); got != c.want {
			t.Errorf("level(%d%%, quiet %v, fraction %v, ringing %v) = %d, want %d",
				c.percent, c.quiet, c.frac, c.ringing, got, c.want)
		}
	}
}

// world is what the display sees, set by the test.
type world struct {
	now      time.Time
	quiet    bool
	timers   timers
	alarms   alarms
	on       []bool
	bright   []int
	adaptive []bool
	clock24  []bool
	listened int

	// lux is the room's light, and reads how often it was read; luxFails makes every read fail, and
	// noSensor is a device with none.
	lux      float64
	reads    int
	luxFails bool
	noSensor bool

	// ask is what the display listens for weather questions with, and outside the temperature it reads.
	ask     func()
	outside string
}

func (w *world) display(t *testing.T, c config.Config) (*Display, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "frame")
	clock := segclock.New(path)
	d := New()
	d.readout = func() *segclock.Clock { return clock }
	d.now = func() time.Time { return w.now }
	d.quiet = func(time.Time) bool { return w.quiet }
	d.timers = func(time.Time) timers { return w.timers }
	d.alarms = func(time.Time) alarms { return w.alarms }
	d.changes = func(func()) func() { w.listened++; return func() { w.listened-- } }
	d.asked = func(f func()) func() { w.ask = f; return func() { w.ask = nil } }
	d.outside = func() string { return w.outside }
	d.findLux = func() func() (float64, bool) {
		if w.noSensor {
			return nil
		}
		return func() (float64, bool) { w.reads++; return w.lux, !w.luxFails }
	}
	d.saveOn = func(v bool) error { w.on = append(w.on, v); return nil }
	d.saveBright = func(v int) error { w.bright = append(w.bright, v); return nil }
	d.saveAdaptive = func(v bool) error { w.adaptive = append(w.adaptive, v); return nil }
	d.saveClock24 = func(v bool) error { w.clock24 = append(w.clock24, v); return nil }
	d.Restore(c)
	return d, path
}

func shown(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func frameOf(text string, colon, timerDot, alarmDot bool, lvl byte) string {
	return segclock.Face{Text: text, Colon: colon, Timer: timerDot, Alarm: alarmDot}.Frame(lvl).String()
}

// The time at the brightness set, faded down in quiet hours but at full at once while a timer or an alarm
// rings; an identical frame is not written again.
func TestDraw(t *testing.T) {
	w := &world{now: at(18, 4, 0), alarms: alarms{set: true}}
	c := config.Defaults()
	c.ClockDisplay.Brightness = 50
	d, path := w.display(t, c)
	clock := d.readout()

	d.draw(clock)
	if got, want := shown(t, path), frameOf(" 604", true, false, true, 128); got != want {
		t.Fatalf("the time in 12 hours:\n got %q\nwant %q", got, want)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	d.draw(clock)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the same frame was written again")
	}

	w.quiet = true
	if wait := d.draw(clock); wait > fadeTick {
		t.Errorf("waits %v while fading, want at most %v", wait, fadeTick)
	}
	w.now = w.now.Add(fadeTime / 2)
	d.draw(clock)
	got := shown(t, path)
	if got == frameOf(" 604", true, false, true, 128) || got == frameOf(" 604", true, false, true, 19) {
		t.Errorf("halfway into quiet hours: %q, want a level between", got)
	}
	w.now = w.now.Add(fadeTime / 2)
	d.draw(clock)
	if got, want := shown(t, path), frameOf(" 604", true, false, true, 19); got != want {
		t.Errorf("in quiet hours:\n got %q\nwant %q", got, want)
	}

	w.timers = timers{running: true, ringing: true}
	d.draw(clock)
	if got, want := shown(t, path), frameOf("0000", true, true, true, 128); got != want {
		t.Errorf("a timer ringing in quiet hours:\n got %q\nwant %q", got, want)
	}

	// An alarm ringing, still at full once a fade would have ended.
	w.timers, w.alarms = timers{}, alarms{set: true, ringing: true}
	d.draw(clock)
	w.now = w.now.Add(fadeTime)
	d.draw(clock)
	if got, want := shown(t, path), frameOf(" 604", true, false, true, 128); got != want {
		t.Errorf("an alarm ringing in quiet hours:\n got %q\nwant %q", got, want)
	}
}

// The four entities change the settings, save them and redraw: off is a dark readout, the brightness is
// kept to 1 to 100, adaptive brightness is saved as set, and the clock format is the screen's 24-hour
// setting.
func TestCommands(t *testing.T) {
	w := &world{now: at(9, 5, 0)}
	d, path := w.display(t, config.Defaults())
	clock := d.readout()

	d.format.OnCommand(clock24Label)
	d.draw(clock)
	if got, want := shown(t, path), frameOf("0905", true, false, false, 102); got != want {
		t.Errorf("24 hours at the default brightness:\n got %q\nwant %q", got, want)
	}
	if d.format.Get() != clock24Label || len(w.clock24) != 1 || !w.clock24[0] {
		t.Errorf("clock format: shown %q, saved %v", d.format.Get(), w.clock24)
	}
	d.format.OnCommand("13-hour")
	if len(w.clock24) != 1 {
		t.Errorf("an option there is not was saved: %v", w.clock24)
	}

	d.bright.OnCommand(250)
	if d.bright.Get() != 100 || len(w.bright) != 1 || w.bright[0] != 100 {
		t.Errorf("brightness 250: shown %v, saved %v; want 100", d.bright.Get(), w.bright)
	}
	d.bright.OnCommand(0.2)
	if d.bright.Get() != 1 {
		t.Errorf("brightness 0.2: shown %v, want 1", d.bright.Get())
	}

	d.adaptive.OnCommand(false)
	if d.adaptive.Get() || len(w.adaptive) != 1 || w.adaptive[0] {
		t.Errorf("adaptive brightness off: shown %v, saved %v", d.adaptive.Get(), w.adaptive)
	}

	d.sw.OnCommand(false)
	d.draw(clock)
	if got := shown(t, path); got != (segclock.Frame{}).String() {
		t.Errorf("off: %q, want a dark readout", got)
	}
	if d.sw.Get() || len(w.on) != 1 || w.on[0] {
		t.Errorf("off: shown %v, saved %v", d.sw.Get(), w.on)
	}
}

// What was saved comes back: off, the brightness, adaptive brightness, and the screen's clock format.
func TestRestore(t *testing.T) {
	c := config.Defaults()
	c.ClockDisplay = config.ClockDisplay{Off: true, Brightness: 70, AdaptiveOff: true}
	c.Screen.Clock24 = true
	d, _ := (&world{}).display(t, c)
	if d.sw.Get() || d.bright.Get() != 70 || d.adaptive.Get() || d.format.Get() != clock24Label {
		t.Errorf("restored %v %v %v %q", d.sw.Get(), d.bright.Get(), d.adaptive.Get(), d.format.Get())
	}
	d, _ = (&world{}).display(t, config.Defaults())
	if !d.sw.Get() || d.bright.Get() != config.DefaultClockBrightness || !d.adaptive.Get() ||
		d.format.Get() != clock12Label {
		t.Errorf("defaults %v %v %v %q", d.sw.Get(), d.bright.Get(), d.adaptive.Get(), d.format.Get())
	}
}

// drawn waits up to five seconds for the readout at path to show want.
func drawn(path, want string) bool {
	deadline := time.Now().Add(5 * time.Second)
	for {
		if b, _ := os.ReadFile(path); string(b) == want {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// runUntilDrawn starts Run and waits for it to draw want; what it returns stops Run and waits for it.
func runUntilDrawn(t *testing.T, d *Display, path, want string) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	if !drawn(path, want) {
		cancel()
		t.Fatal("Run did not draw what it should")
	}
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not stop")
		}
	}
}

// Run draws at once, and leaves the readout dark when it stops.
func TestRunDarkensTheReadoutWhenItStops(t *testing.T) {
	w := &world{now: at(12, 34, 0), noSensor: true}
	d, path := w.display(t, config.Defaults())
	runUntilDrawn(t, d, path, frameOf("1234", true, false, false, 102))()
	if got := shown(t, path); got != (segclock.Frame{}).String() {
		t.Errorf("after the stop: %q, want a dark readout", got)
	}
	if w.listened != 0 {
		t.Error("Run left its listeners on the timers and alarms")
	}
}

// A setting changed redraws the readout at once, not at the next minute.
func TestAChangeRedrawsAtOnce(t *testing.T) {
	w := &world{now: at(12, 34, 0), noSensor: true}
	d, path := w.display(t, config.Defaults())
	stop := runUntilDrawn(t, d, path, frameOf("1234", true, false, false, 102))
	defer stop()
	d.sw.OnCommand(false)
	if !drawn(path, (segclock.Frame{}).String()) {
		t.Error("turned off, the readout was not darkened at once")
	}
}

// A readout that cannot be written is said once, not at every tick, and its coming back once.
func TestAWriteFailureIsSaidOnce(t *testing.T) {
	var buf bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })

	w := &world{now: at(10, 0, 0)}
	d, _ := w.display(t, config.Defaults())
	path := filepath.Join(t.TempDir(), "gone", "frame")
	clock := segclock.New(path)
	for range 3 {
		d.draw(clock)
		w.now = w.now.Add(time.Minute)
	}
	if n := strings.Count(buf.String(), "writing the readout failed"); n != 1 {
		t.Errorf("said %d times, want once:\n%s", n, buf.String())
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	d.draw(clock)
	d.draw(clock)
	if n := strings.Count(buf.String(), "works again"); n != 1 {
		t.Errorf("its coming back said %d times, want once:\n%s", n, buf.String())
	}
}

// The entities are there where the readout is, and nowhere else.
func TestEntitiesOnlyWithTheReadout(t *testing.T) {
	was := Here
	t.Cleanup(func() { Here = was })
	d := New()
	Here = func() bool { return false }
	if got := d.Entities(); got != nil {
		t.Errorf("no readout, but %d entities", len(got))
	}
	Here = func() bool { return true }
	want := 4
	if layout.Iris() {
		want++ // the temperature's unit
	}
	if got := d.Entities(); len(got) != want {
		t.Errorf("a readout, and %d entities; want %d", len(got), want)
	}
}
