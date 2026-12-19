// Package nowtext is the local date and time as a model is told them (#1089): the device's clock in its
// own zone, written so it cannot be taken for another's.
//
// The device's zone is a zoneinfo file read as /etc/localtime (feature/timezone), so Go names it "Local":
// "time zone Local" told a model nothing, and in the evening west of Greenwich, when UTC is already on
// the next day, Gemini answered with that day. The offset from UTC and the zone's abbreviation are said
// instead, and today, tomorrow and yesterday are named with their weekdays and dates.
package nowtext

import (
	"fmt"
	"strings"
	"time"
)

const (
	long  = "Monday, January 2, 2006"
	short = "Monday January 2"
)

// Zone is now's offset from UTC with its zone's abbreviation, as "UTC-05:00 (EST)". An abbreviation
// that is only the offset again ("+0530", from a rule like "<+0530>-5:30") is left out, as is Go's
// "Local"; a zone's IANA name, when the location has one, is added.
func Zone(now time.Time) string {
	abbr, off := now.Zone()
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	s := fmt.Sprintf("UTC%s%02d:%02d", sign, off/3600, off%3600/60)
	var names []string
	if abbr != "" && abbr != "Local" && !strings.ContainsAny(abbr[:1], "+-0123456789") {
		names = append(names, abbr)
	}
	if n := now.Location().String(); strings.Contains(n, "/") {
		names = append(names, n)
	}
	if len(names) > 0 {
		s += " (" + strings.Join(names, ", ") + ")"
	}
	return s
}

// Day is now's local date, as 2006-01-02: what a session compares to tell the date has changed.
func Day(now time.Time) string { return now.Format(time.DateOnly) }

// Stamp is now for a log line: "Friday 2026-12-18 19:42 UTC-05:00 (EST)".
func Stamp(now time.Time) string { return now.Format("Monday 2006-01-02 15:04 ") + Zone(now) }

// Said is the date and time as the model is told them: now with its offset, today, tomorrow and
// yesterday by name, and the coming week's days, to use rather than working a date out.
func Said(now time.Time) string {
	var s strings.Builder
	fmt.Fprintf(&s, "The local date and time right now, where this device is, are %s, %s, %s. ",
		now.Format(long), now.Format("3:04 PM"), Zone(now))
	fmt.Fprintf(&s, "Today is %s; tomorrow is %s; yesterday was %s. ",
		now.Format(long), now.AddDate(0, 0, 1).Format(long), now.AddDate(0, 0, -1).Format(long))
	s.WriteString("These are correct and are the local date, not UTC's: use them whenever the time or the date ")
	s.WriteString("is asked for, and for today, tomorrow, yesterday and any day of the week. The coming days are ")
	var days []string
	for i := 1; i <= 7; i++ {
		days = append(days, now.AddDate(0, 0, i).Format(short))
	}
	s.WriteString(strings.Join(days, ", "))
	s.WriteString(": use these rather than working a date out.")
	return s.String()
}

// Changed is what a session that has run past local midnight is told: the date it was given at the
// start is no longer today.
func Changed(now time.Time) string {
	return "The local date has changed since this conversation began, so the date given before is no longer " +
		"today. " + Said(now)
}
