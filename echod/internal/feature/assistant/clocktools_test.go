package assistant

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
)

// Monday the 7th of December 2026, ten in the morning.
var monday = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

func TestControlTimers(t *testing.T) {
	list := []timer.Countdown{
		{ID: "a", Name: "Pasta", Active: true, Local: true},
		{ID: "b", Name: "Laundry", Active: false, Local: true},
		{ID: "c", Name: "Oven", Active: true, Local: false},              // Home Assistant's: left alone
		{ID: "d", Name: "Wait", Active: true, Local: true, Silent: true}, // an automation's: left alone
	}
	run := func(label string, running bool) (changed, already int, did []string, err error) {
		changed, already, err = controlTimers(list, label, running, func(id string) error { did = append(did, id); return nil })
		return
	}

	changed, already, did, _ := run("", true)
	if changed != 1 || already != 1 || !slices.Equal(did, []string{"a"}) {
		t.Errorf("pause all: changed %d, already %d, did %v; want only Pasta paused and Laundry already paused", changed, already, did)
	}
	changed, already, did, _ = run("laundry", false)
	if changed != 1 || already != 0 || !slices.Equal(did, []string{"b"}) {
		t.Errorf("resume Laundry: changed %d, already %d, did %v", changed, already, did)
	}
	if changed, already, _, _ = run("pasta", false); changed != 0 || already != 1 {
		t.Errorf("resume a running timer: changed %d, already %d; want it left as it is", changed, already)
	}
	if changed, already, _, _ = run("oven", true); changed != 0 || already != 0 {
		t.Errorf("a Home Assistant timer was changed (%d, %d)", changed, already)
	}

	// A lone timer is the one meant, whatever label the model gave it.
	changed, _, did, _ = func() (int, int, []string, error) {
		var did []string
		c, a, err := controlTimers(list[:1], "dinner", true, func(id string) error { did = append(did, id); return nil })
		return c, a, did, err
	}()
	if changed != 1 || !slices.Equal(did, []string{"a"}) {
		t.Errorf("a lone timer was not taken for the one meant: %v", did)
	}

	boom := errors.New("boom")
	if _, _, err := controlTimers(list, "pasta", true, func(string) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("an error from pausing was lost: %v", err)
	}
}

func TestAlarmDate(t *testing.T) {
	for _, c := range []struct{ days, date, wantDays, wantDate string }{
		{"", "", "", ""},
		{"daily", "", "daily", ""},
		{"today", "", "once", ""},
		{"tomorrow", "", "once", "2026-12-08"},
		{"once", "friday", "once", "2026-12-11"},
		{"", "2027-01-02", "once", "2027-01-02"},
	} {
		days, date, err := alarmDate(c.days, c.date, monday)
		if err != nil || days != c.wantDays || date != c.wantDate {
			t.Errorf("alarmDate(%q, %q) = %q, %q, %v; want %q, %q", c.days, c.date, days, date, err, c.wantDays, c.wantDate)
		}
	}
	if _, _, err := alarmDate("daily", "tomorrow", monday); err == nil {
		t.Error("a date on a repeating alarm was accepted")
	}
}

func TestNextRing(t *testing.T) {
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC) }
	for _, c := range []struct {
		name string
		al   config.Alarm
		want time.Time // zero for never
	}{
		{"an hour gone rings tomorrow", config.Alarm{Hour: 7, Minute: 30, On: true}, at(8, 7, 30)},
		{"an hour ahead rings today", config.Alarm{Hour: 11, Minute: 0, On: true}, at(7, 11, 0)},
		{"weekdays, with today's hour gone, go to Tuesday", config.Alarm{Hour: 7, Minute: 30, On: true, Days: config.DaysWeekdays}, at(8, 7, 30)},
		{"a day of its own", config.Alarm{Hour: 7, Minute: 30, On: true, Date: "2026-12-12"}, at(12, 7, 30)},
		{"a day that has gone", config.Alarm{Hour: 7, Minute: 30, On: true, Date: "2026-12-06"}, time.Time{}},
		{"off", config.Alarm{Hour: 11, Minute: 0}, time.Time{}},
		{"weekends from a Monday", config.Alarm{Hour: 9, Minute: 0, On: true, Days: config.DaysWeekends}, at(12, 9, 0)},
	} {
		got, ok := nextRing(c.al, monday)
		if ok != !c.want.IsZero() || !got.Equal(c.want) {
			t.Errorf("%s: got %v, %v; want %v", c.name, got, ok, c.want)
		}
	}
}

func TestRingsWhen(t *testing.T) {
	for at, want := range map[time.Time]string{
		time.Date(2026, 12, 7, 11, 0, 0, 0, time.UTC):  "today at 11:00",
		time.Date(2026, 12, 8, 7, 30, 0, 0, time.UTC):  "tomorrow at 07:30",
		time.Date(2026, 12, 11, 7, 30, 0, 0, time.UTC): "on Friday 11 December at 07:30",
	} {
		if got := ringsWhen(at, monday); got != want {
			t.Errorf("ringsWhen(%v) = %q, want %q", at, got, want)
		}
	}
}
