package home

import (
	"slices"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// UpcomingUntil is where the days from now's day end: a local midnight, so it is the same all day.
func UpcomingUntil(now time.Time, days int) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day()+days, 0, 0, 0, 0, now.Location())
}

// CalendarUpcoming is the events on this device's shown calendars that are not yet over at now and
// begin before UpcomingUntil, earliest first, at most most of them (more is true when some were left
// out). ok is false when this device shows no calendars or any month in that stretch has not been
// read yet. Reading a month returns what is kept and starts the device's own background read when
// stale (every 15 minutes at most); this never waits on the network.
func (f *Feature) CalendarUpcoming(now time.Time, days, most int) (events []hass.Event, more, ok bool) {
	sources := f.CalendarSources()
	if len(sources) == 0 {
		return nil, false, false
	}
	until := UpcomingUntil(now, days)
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	var months [][]hass.Event
	allRead := true
	for m := first; m.Equal(first) || m.Before(until); m = m.AddDate(0, 1, 0) {
		me, read, _ := f.MonthRead(m)
		allRead = allRead && read
		months = append(months, me)
	}
	if !allRead {
		return nil, false, false
	}
	events, more = chooseUpcoming(months, HiddenAmong(config.Get().Calendar.Hidden, sources), now, days, most)
	return events, more, true
}

// chooseUpcoming joins monthly slices, drops hidden calendars and events outside now to UpcomingUntil,
// sorts earliest first, and caps at most.
func chooseUpcoming(months [][]hass.Event, hidden []string, now time.Time, days, most int) (events []hass.Event, more bool) {
	until := UpcomingUntil(now, days)
	var kept []hass.Event
	for _, e := range JoinMonths(months) {
		if !eventVisible(e, hidden) {
			continue
		}
		if eventOver(e, now) {
			continue
		}
		if !e.Start.Before(until) {
			continue
		}
		kept = append(kept, e)
	}
	slices.SortStableFunc(kept, func(a, b hass.Event) int {
		return a.Start.Compare(b.Start)
	})
	if most > 0 && len(kept) > most {
		return kept[:most], true
	}
	return kept, false
}

// eventVisible is true when e is on at least one calendar not hidden on this screen.
func eventVisible(e hass.Event, hidden []string) bool {
	if len(hidden) == 0 {
		return true
	}
	if !slices.Contains(hidden, e.Calendar) {
		return true
	}
	for _, c := range e.Also {
		if !slices.Contains(hidden, c) {
			return true
		}
	}
	return false
}

// eventOver reports whether e has already ended at now.
//
// Both hass/calendar.go and ical/ical.go store all-day events with AllDay true, Start at local
// midnight on the first day, and End at local midnight after the last day (the exclusive end date
// from Home Assistant and RFC 5545 iCalendar). If a source omitted End or gave End <= Start, the
// event's last day is Start's day, so it is over at the next local midnight.
//
// Timed events are over when End is not after now; one with End <= Start is over when Start is
// before now.
func eventOver(e hass.Event, now time.Time) bool {
	if e.AllDay {
		loc := now.Location()
		start := e.Start.In(loc)
		end := e.End.In(loc)
		if !end.After(start) {
			end = time.Date(start.Year(), start.Month(), start.Day()+1, 0, 0, 0, 0, loc)
		}
		return !end.After(now)
	}
	if !e.End.After(e.Start) {
		return e.Start.Before(now)
	}
	return !e.End.After(now)
}

// JoinMonths is the months' events one after another, an event in more than one of them (one running
// across the turn of a month) kept the first time: the same calendar, title, start, end and
// all-day-ness, as mergeSame tells events apart, so two it keeps apart in a month stay apart here. Only
// against the months before: two alike in one month are as that month has them. Looked up in a map,
// where a search of those kept was thousands of comparisons for each of thousands of events. A time
// is its seconds and nanoseconds, which hold any date, where UnixNano holds none past 2262.
func JoinMonths(months [][]hass.Event) []hass.Event {
	type same struct {
		calendar, summary  string
		start, end         int64
		startNano, endNano int
		allDay             bool
	}
	key := func(e hass.Event) same {
		return same{e.Calendar, e.Summary, e.Start.Unix(), e.End.Unix(), e.Start.Nanosecond(), e.End.Nanosecond(), e.AllDay}
	}
	var events []hass.Event
	seen := map[same]bool{}
	for _, more := range months {
		var added []same
		for _, e := range more {
			k := key(e)
			if !seen[k] {
				added = append(added, k)
				events = append(events, e)
			}
		}
		for _, k := range added {
			seen[k] = true
		}
	}
	return events
}

// HiddenAmong is the calendars of hidden that are still among those shown, in order: one hidden and
// then taken off the device is not left hidden for good, to come back hidden if it is chosen again
// some other day, and with a single calendar shown none is hidden, since there are no chips to show it
// again.
func HiddenAmong(hidden, shown []string) []string {
	if len(shown) <= 1 || len(hidden) == 0 {
		return nil
	}
	var out []string
	for _, h := range hidden {
		if slices.Contains(shown, h) && !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out
}
