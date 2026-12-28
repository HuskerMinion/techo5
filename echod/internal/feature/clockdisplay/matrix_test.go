package clockdisplay

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/segclock"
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
