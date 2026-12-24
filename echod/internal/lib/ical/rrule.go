package ical

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// rule is an RRULE, the parts of it real calendars use.
type rule struct {
	freq       string // DAILY, WEEKLY, MONTHLY, YEARLY
	interval   int
	count      int
	until      time.Time
	byDay      []byDay
	byMonthDay []int
	byMonth    []int
	bySetPos   []int        // which of a week's, month's or year's days: 2 is the second, -1 the last, none is all
	unread     bool         // names weeks or days of the year (BYWEEKNO, BYYEARDAY), which are not read
	wkst       time.Weekday // the day a week starts on, Monday unless WKST says
}

// byDay is a weekday, and for a month or a year which one of them: 2 is the second, -1 the last, 0 every.
type byDay struct {
	n   int
	day time.Weekday
}

var weekdays = map[string]time.Weekday{"SU": time.Sunday, "MO": time.Monday, "TU": time.Tuesday,
	"WE": time.Wednesday, "TH": time.Thursday, "FR": time.Friday, "SA": time.Saturday}

// maxInterval is the longest INTERVAL walked. A feed can name any number, and maxOccurrences steps of
// this many weeks still fit the 32-bit int of an Echo.
const maxInterval = 10000

// noted adds one value of a list to those kept, each once: a feed can name the same one thousands of
// times over.
func noted[T comparable](list []T, v T) []T {
	if slices.Contains(list, v) {
		return list
	}
	return append(list, v)
}

// within brings n to at most one past last, either way: a day that no week, month or year has stays one,
// where leaving it out would leave a rule that names no day at all.
func within(n, last int) int {
	return max(-last-1, min(n, last+1))
}

func parseRule(s string, loc *time.Location) (rule, bool) {
	r := rule{interval: 1, wkst: time.Monday}
	for _, part := range strings.Split(s, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(k) {
		case "FREQ":
			r.freq = strings.ToUpper(v)
		case "INTERVAL":
			// A number too big for an int comes back as the biggest one, on a 32-bit Echo sooner.
			if n, _ := strconv.Atoi(v); n > 0 {
				r.interval = min(n, maxInterval)
			}
		case "COUNT":
			r.count, _ = strconv.Atoi(v)
		case "UNTIL":
			p := prop{value: v, params: map[string]string{}}
			if !strings.HasSuffix(v, "Z") && len(v) > 8 {
				p.params["TZID"] = loc.String()
			}
			t, allDay := when(p)
			if allDay {
				t = t.AddDate(0, 0, 1).Add(-time.Second) // the whole of that day
			}
			r.until = t
		case "BYDAY":
			for _, d := range strings.Split(v, ",") {
				d = strings.ToUpper(strings.TrimSpace(d))
				if len(d) < 2 {
					continue
				}
				wd, ok := weekdays[d[len(d)-2:]]
				if !ok {
					continue
				}
				n, _ := strconv.Atoi(d[:len(d)-2])
				r.byDay = noted(r.byDay, byDay{n: within(n, 53), day: wd})
			}
		case "BYMONTHDAY":
			for _, d := range strings.Split(v, ",") {
				if n, err := strconv.Atoi(strings.TrimSpace(d)); err == nil && n != 0 {
					r.byMonthDay = noted(r.byMonthDay, within(n, 31))
				}
			}
		case "BYMONTH":
			for _, m := range strings.Split(v, ",") {
				if n, err := strconv.Atoi(strings.TrimSpace(m)); err == nil && n >= 1 && n <= 12 {
					r.byMonth = noted(r.byMonth, n)
				}
			}
		case "BYSETPOS":
			for _, p := range strings.Split(v, ",") {
				if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n != 0 {
					r.bySetPos = noted(r.bySetPos, within(n, 366))
				}
			}
		case "BYWEEKNO", "BYYEARDAY":
			r.unread = true
		case "WKST":
			if wd, ok := weekdays[strings.ToUpper(strings.TrimSpace(v))]; ok {
				r.wkst = wd
			}
		}
	}
	switch r.freq {
	case "DAILY", "WEEKLY", "MONTHLY", "YEARLY":
		return r, true
	}
	return r, false
}

// occurrences is every start of the event before to: the one start, or the rule's, less its EXDATEs.
func (v *vevent) occurrences(to time.Time) []time.Time {
	if v.rrule == "" {
		return []time.Time{v.start}
	}
	r, ok := parseRule(v.rrule, v.start.Location())
	if !ok {
		return []time.Time{v.start}
	}
	skip := map[int64]bool{}
	for _, x := range v.exdates {
		skip[x.Unix()] = true
		if v.allDay { // a date excludes the day whatever time it is read at
			skip[time.Date(x.Year(), x.Month(), x.Day(), 0, 0, 0, 0, v.start.Location()).Unix()] = true
		}
	}
	// stop is the first moment nothing is wanted from any more. The loops below look at it themselves,
	// as a rule may name days that never come and then has nothing to emit.
	stop := to
	if !r.until.IsZero() && r.until.Before(to) {
		stop = r.until.Add(1)
	}
	var out []time.Time
	n := 0
	emit := func(t time.Time) bool {
		if t.Before(v.start) {
			return true
		}
		if !t.Before(stop) {
			return false
		}
		n++
		if r.count > 0 && n > r.count {
			return false
		}
		if !skip[t.Unix()] {
			out = append(out, t)
		}
		return n < maxOccurrences
	}
	s := v.start
	at := func(y int, m time.Month, d int) time.Time {
		return time.Date(y, m, d, s.Hour(), s.Minute(), s.Second(), 0, s.Location())
	}
	past := func(y int, m time.Month, d int) bool { // whether all from this day on is too late
		return !time.Date(y, m, d, 0, 0, 0, 0, s.Location()).Before(stop)
	}

	switch r.freq {
	case "DAILY":
		// BYDAY limits the days: one it leaves out is not an occurrence and does not count.
		for i := 0; i <= maxOccurrences; i++ {
			t := at(s.Year(), s.Month(), s.Day()+i*r.interval)
			if !t.Before(stop) || (onWeekday(r.byDay, t.Weekday()) && !emit(t)) {
				return out
			}
		}

	case "WEEKLY":
		days := r.byDay
		if len(days) == 0 {
			days = []byDay{{day: s.Weekday()}}
		}
		// The week the event starts in, from its first day (WKST, Monday by default): with an INTERVAL
		// it is which weeks are skipped, so every other week on Tuesday and Sunday is other Sundays when
		// weeks start on Sunday.
		first := s.Day() - (int(s.Weekday())-int(r.wkst)+7)%7
		for w := 0; w <= maxOccurrences; w++ {
			begins := first + w*7*r.interval
			if past(s.Year(), s.Month(), begins) {
				return out
			}
			var week []time.Time
			for _, d := range days {
				week = append(week, at(s.Year(), s.Month(), begins+(int(d.day)-int(r.wkst)+7)%7))
			}
			week = inOrder(week)
			for _, t := range r.picked(week) {
				if !emit(t) {
					return out
				}
			}
		}

	case "MONTHLY":
		for i := 0; i <= maxOccurrences; i++ {
			y, m := s.Year(), s.Month()+time.Month(i*r.interval)
			if past(y, m, 1) {
				return out
			}
			for _, t := range r.picked(monthDays(r, y, m, s, at)) {
				if !emit(t) {
					return out
				}
			}
		}

	case "YEARLY":
		// With no month named, BYDAY and BYMONTHDAY are days of the whole year: 20MO is its twentieth
		// Monday. With neither it is the start's own day, in its month. A rule that also names weeks or
		// days of the year, which are not read, stays in the start's month: the whole year would be
		// nearly all wrong.
		months := r.byMonth
		allYear := len(months) == 0 && len(r.byDay) > 0 && len(r.byMonthDay) == 0 && !r.unread
		switch {
		case len(months) > 0:
		case r.unread:
			months = []int{int(s.Month())}
		case len(r.byMonthDay) > 0:
			months = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
		default:
			months = []int{int(s.Month())}
		}
		for i := 0; i <= maxOccurrences; i++ {
			y := s.Year() + i*r.interval
			if past(y, time.January, 1) {
				return out
			}
			var year []time.Time
			if allYear {
				days := time.Date(y, time.December, 31, 0, 0, 0, 0, time.UTC).YearDay()
				year = onWeekdays(r.byDay, y, time.January, days, at)
			} else {
				for _, m := range months {
					year = append(year, monthDays(r, y, time.Month(m), s, at)...)
				}
			}
			year = inOrder(year)
			for _, t := range r.picked(year) {
				if !emit(t) {
					return out
				}
			}
		}
	}
	return out
}

// picked is the starts of one week, month or year, in order, that BYSETPOS leaves.
func (r rule) picked(starts []time.Time) []time.Time {
	if len(r.bySetPos) == 0 {
		return starts
	}
	keep := make([]bool, len(starts))
	for _, p := range r.bySetPos {
		if p < 0 {
			p += len(starts) + 1
		}
		if p >= 1 && p <= len(starts) {
			keep[p-1] = true
		}
	}
	var out []time.Time
	for i, t := range starts {
		if keep[i] {
			out = append(out, t)
		}
	}
	return out
}

// monthDays is the starts in one month: by weekday (the nth, or every), by day of the month (from
// the end when negative, and with BYDAY too only on those weekdays, whichever nth they are), or the
// start's own day. A day the month does not have is not moved into the next: the 31st does not
// happen in April.
func monthDays(r rule, y int, m time.Month, s time.Time, at func(int, time.Month, int) time.Time) []time.Time {
	first := time.Date(y, m, 1, 0, 0, 0, 0, s.Location())
	y, m = first.Year(), first.Month() // a month past December is next year's
	last := first.AddDate(0, 1, -1).Day()
	var out []time.Time
	switch {
	case len(r.byDay) > 0 && len(r.byMonthDay) == 0:
		out = onWeekdays(r.byDay, y, m, last, at)
	case len(r.byMonthDay) > 0:
		for _, d := range r.byMonthDay {
			if d < 0 {
				d = last + 1 + d
			}
			if d >= 1 && d <= last && onWeekday(r.byDay, time.Date(y, m, d, 0, 0, 0, 0, s.Location()).Weekday()) {
				out = append(out, at(y, m, d))
			}
		}
	default:
		if s.Day() <= last {
			out = append(out, at(y, m, s.Day()))
		}
	}
	return inOrder(out)
}

// inOrder sorts the starts and leaves each once: a rule may name one day twice, as the 31st and the last.
func inOrder(starts []time.Time) []time.Time {
	slices.SortFunc(starts, time.Time.Compare)
	return slices.CompactFunc(starts, time.Time.Equal)
}

// onWeekdays is the starts on the weekdays, the nth or every, among the first last days from the 1st of
// a month: its own days, or from January a whole year's.
func onWeekdays(days []byDay, y int, m time.Month, last int, at func(int, time.Month, int) time.Time) []time.Time {
	first := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC).Weekday()
	var out []time.Time
	for _, d := range days {
		day := 1 + (int(d.day)-int(first)+7)%7
		if d.n == 0 {
			for ; day <= last; day += 7 {
				out = append(out, at(y, m, day))
			}
			continue
		}
		nth := d.n - 1
		if d.n < 0 {
			nth = (last-day)/7 + 1 + d.n
		}
		if day += nth * 7; nth >= 0 && day <= last {
			out = append(out, at(y, m, day))
		}
	}
	return out
}

// onWeekday is whether wd is one of the days, or true when there are none.
func onWeekday(days []byDay, wd time.Weekday) bool {
	if len(days) == 0 {
		return true
	}
	for _, d := range days {
		if d.day == wd {
			return true
		}
	}
	return false
}
