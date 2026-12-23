package main

import (
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Add-on calendar (calendar1) on the fake: a small sample calendar, answered to calendar.get and
// told (serve's CalendarChanged) when the keyboard changes it. The keyboard's "calendar off" is a
// device with no calendar.

// fakeCalendar is the fake's upcoming events now: a timed event soon and an all-day event in two
// days.
func (d *fake) fakeCalendar(title string, off bool, now time.Time) addonapi.Calendar {
	if off {
		return addonapi.Calendar{}
	}
	start := now.Truncate(time.Hour).Add(time.Hour)
	day := now.AddDate(0, 0, 2)
	nextDay := day.AddDate(0, 0, 1)
	return addonapi.Calendar{
		Available: true,
		Until:     time.Date(now.Year(), now.Month(), now.Day()+addonapi.CalendarDays, 0, 0, 0, 0, now.Location()).Format(time.RFC3339),
		Events: []addonapi.CalendarEvent{
			{
				Title: title,
				Start: start.Format(time.RFC3339),
				End:   start.Add(time.Hour).Format(time.RFC3339),
			},
			{
				Title:  "Recycling day",
				Start:  day.Format("2006-01-02"),
				End:    nextDay.Format("2006-01-02"),
				AllDay: true,
			},
		},
	}
}

// Calendar is the fake device's calendar (serve.CalendarReader).
func (d *fake) Calendar() addonapi.Calendar {
	d.mu.Lock()
	title, off := d.calendarTitle, d.calendarOff
	d.mu.Unlock()
	return d.fakeCalendar(title, off, time.Now())
}

var _ serve.CalendarReader = (*fake)(nil)

// calendarKeys is the keyboard's calendar command: a new title for the next event, or off.
func (d *fake) calendarKeys(rest string) {
	arg := strings.TrimSpace(rest)
	d.mu.Lock()
	switch {
	case arg == "off":
		d.calendarOff = true
	case arg == "":
		d.calendarOff = false
	default:
		d.calendarOff, d.calendarTitle = false, arg
	}
	d.mu.Unlock()
	d.say("the calendar changed: %s", map[bool]string{true: "no calendar", false: "a new calendar"}[arg == "off"])
	d.srv.CalendarChanged(d.Calendar())
}
