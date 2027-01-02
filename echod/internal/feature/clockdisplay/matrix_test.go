package clockdisplay

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/segclock"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

func TestTheVolumeTakesTheTimesPlaceForAMoment(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	d := &Display{now: func() time.Time { return now }, kick: make(chan struct{}, 1)}
	clock := segclock.Face{Text: "1200", Colon: true, Alarm: true}
	d.volumeChanged(3)
	got, _ := d.overlay(now, clock, time.Minute, false)
	if got.Message == "" || got.Text != "" || !got.Alarm {
		t.Errorf("after a change the face is %+v", got)
	}
	if got, _ := d.overlay(now, clock, time.Minute, true); got != clock {
		t.Errorf("something ringing was covered: %+v", got)
	}
	if got, _ := d.overlay(now.Add(volumeShow), clock, time.Minute, false); got != clock {
		t.Errorf("the volume stayed: %+v", got)
	}
}

func TestAMessageStaysUntilItsTimeOrAClear(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	d := &Display{now: func() time.Time { return now }, kick: make(chan struct{}, 1)}
	clock := segclock.Face{Text: "1200", Colon: true}

	d.showMessage("  hi  ", 10*time.Second)
	got, wait := d.overlay(now, clock, time.Minute, false)
	if got.Message != "hi" || got.Shift != 0 || wait > 10*time.Second+slack {
		t.Errorf("a short message gives %+v for %v", got, wait)
	}
	if got, _ := d.overlay(now.Add(10*time.Second), clock, time.Minute, false); got != clock {
		t.Errorf("it outstayed its time: %+v", got)
	}

	d.showMessage("the washing is done", 0)
	got, wait = d.overlay(now.Add(time.Hour), clock, time.Minute, false)
	if got.Message == "" || got.Shift == 0 || wait > scrollEvery {
		t.Errorf("a long message gives %+v for %v", got, wait)
	}
	d.showMessage("", 0)
	if got, _ := d.overlay(now, clock, time.Minute, false); got != clock {
		t.Errorf("cleared, the face is %+v", got)
	}
}

// The alarm dot is lit for an alarm due within a day or ringing, and stays dark with its switch off.
func TestTheAlarmDotIsForTheNextDay(t *testing.T) {
	now := time.Date(2026, 12, 28, 7, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		a    alarms
		on   bool
		want bool
	}{
		{"none", alarms{}, true, false},
		{"tonight", alarms{set: true, at: now.Add(12 * time.Hour)}, true, true},
		{"the same time tomorrow", alarms{set: true, at: now.Add(24 * time.Hour)}, true, true},
		{"in two days", alarms{set: true, at: now.Add(48 * time.Hour)}, true, false},
		{"ringing", alarms{ringing: true}, true, true},
		{"turned off", alarms{set: true, at: now.Add(time.Hour)}, false, false},
	} {
		if got := alarmDot(now, c.a, c.on); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTheAlarmDotSwitch(t *testing.T) {
	d, _ := (&world{}).display(t, config.Config{ClockDisplay: config.ClockDisplay{NoAlarmDot: true}})
	if d.alarmDot.Get() {
		t.Error("restored on, want off as saved")
	}
	var saved []bool
	d.saveAlarmDot = func(v bool) error { saved = append(saved, v); return nil }
	d.alarmDot.OnCommand(true)
	if !d.alarmDot.Get() || !d.cfg.alarmDot || len(saved) != 1 || !saved[0] {
		t.Errorf("turned on: shown %v, using %v, saved %v", d.alarmDot.Get(), d.cfg.alarmDot, saved)
	}
}

func TestTheDigitStyle(t *testing.T) {
	d, _ := (&world{}).display(t, config.Config{ClockDisplay: config.ClockDisplay{Style: "Slim"}})
	if d.style.Get() != "Slim" {
		t.Errorf("restored %q, want the one saved", d.style.Get())
	}
	var saved []string
	d.saveStyle = func(v string) error { saved = append(saved, v); return nil }
	d.style.OnCommand("Square")
	d.style.OnCommand("Comic")
	if d.style.Get() != "Square" || d.cfg.style != "Square" || len(saved) != 1 || saved[0] != "Square" {
		t.Errorf("shown %q, using %q, saved %v; want Square, once", d.style.Get(), d.cfg.style, saved)
	}
	for _, c := range []string{"", "Comic"} {
		d, _ = (&world{}).display(t, config.Config{ClockDisplay: config.ClockDisplay{Style: c}})
		if d.style.Get() != "Rounded" {
			t.Errorf("with %q saved it shows %q, want the default", c, d.style.Get())
		}
	}
}

// Every volume fits the matrix: one that had to scroll would be shown from off its edge, all dark.
func TestEveryVolumeHoldsStill(t *testing.T) {
	for step := 0; step <= speaker.VolumeSteps; step++ {
		if text := volumeText(step); segclock.ScrollSteps(text) != 0 {
			t.Errorf("step %d: %q does not fit the matrix", step, text)
		}
	}
}
