package ical

import (
	"strings"
	"testing"
	"time"
)

func cal(events ...string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\n" + strings.Join(events, "") + "END:VCALENDAR\r\n"
}

func ev(lines ...string) string {
	return "BEGIN:VEVENT\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VEVENT\r\n"
}

func events(t *testing.T, ics string, from, to time.Time) []Event {
	t.Helper()
	out, err := Events(strings.NewReader(ics), from, to)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func denver(t *testing.T) *time.Location {
	t.Helper()
	l, err := time.LoadLocation("America/Denver")
	if err != nil {
		t.Skip("no zone database")
	}
	return l
}

func TestOneOffAndAllDay(t *testing.T) {
	old := time.Local
	time.Local = denver(t)
	defer func() { time.Local = old }()
	ics := cal(
		ev("UID:a", "SUMMARY:Dentist", "DTSTART;TZID=America/Denver:20261005T140000", "DTEND;TZID=America/Denver:20261005T150000"),
		ev("UID:b", "SUMMARY:Trip", "DTSTART;VALUE=DATE:20261010", "DTEND;VALUE=DATE:20261013", "LOCATION:Lake\\, cabin"),
		ev("UID:c", "SUMMARY:Call", "DTSTART:20261007T200000Z", "DURATION:PT30M"),
	)
	got := events(t, ics, time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local), time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local))
	if len(got) != 3 {
		t.Fatalf("got %d events: %+v", len(got), got)
	}
	if got[0].Summary != "Dentist" || got[0].Start.Hour() != 14 || got[0].End.Sub(got[0].Start) != time.Hour {
		t.Errorf("dentist: %+v", got[0])
	}
	if got[1].Summary != "Call" || got[1].Start.Hour() != 14 || got[1].End.Sub(got[1].Start) != 30*time.Minute {
		t.Errorf("call at 20:00 UTC is 14:00 in Denver: %+v", got[1])
	}
	if !got[2].AllDay || got[2].Start.Day() != 10 || got[2].End.Day() != 13 || got[2].Location != "Lake, cabin" {
		t.Errorf("trip: %+v", got[2])
	}
}

// A weekly class on Tuesdays and Thursdays, one week skipped, keeps its hour across the change of clocks.
func TestWeeklyWithAnExceptionAcrossTheClockChange(t *testing.T) {
	old := time.Local
	time.Local = denver(t)
	defer func() { time.Local = old }()
	ics := cal(ev("UID:w", "SUMMARY:Class", "DTSTART;TZID=America/Denver:20261020T180000", "DTEND;TZID=America/Denver:20261020T190000",
		"RRULE:FREQ=WEEKLY;BYDAY=TU,TH;UNTIL=20261115T235959Z", "EXDATE;TZID=America/Denver:20261029T180000"))
	got := events(t, ics, time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local), time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local))
	var days []int
	for _, e := range got {
		days = append(days, e.Start.Day())
		if e.Start.Hour() != 18 {
			t.Errorf("%v is not at six in the evening", e.Start)
		}
	}
	want := []int{20, 22, 27, 3, 5, 10, 12} // the 29th is skipped; the rule ends on the 15th
	if len(days) != len(want) {
		t.Fatalf("days %v, want %v", days, want)
	}
	for i := range want {
		if days[i] != want[i] {
			t.Fatalf("days %v, want %v", days, want)
		}
	}
}

func TestMonthlyAndYearly(t *testing.T) {
	ics := cal(
		ev("UID:m", "SUMMARY:Payday", "DTSTART:20260130T090000", "RRULE:FREQ=MONTHLY;BYDAY=-1FR"),
		ev("UID:y", "SUMMARY:Birthday", "DTSTART;VALUE=DATE:19900314", "RRULE:FREQ=YEARLY"),
		ev("UID:t", "SUMMARY:Thanksgiving", "DTSTART;VALUE=DATE:20201126", "RRULE:FREQ=YEARLY;BYMONTH=11;BYDAY=4TH"),
		ev("UID:31", "SUMMARY:Rent", "DTSTART:20260131T080000", "RRULE:FREQ=MONTHLY;COUNT=4"),
	)
	got := events(t, ics, time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local), time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local))
	count := map[string][]string{}
	for _, e := range got {
		count[e.Summary] = append(count[e.Summary], e.Start.Format("01-02"))
	}
	if len(count["Payday"]) != 12 || count["Payday"][9] != "10-30" {
		t.Errorf("last Fridays: %v", count["Payday"])
	}
	if len(count["Birthday"]) != 1 || count["Birthday"][0] != "03-14" {
		t.Errorf("birthday: %v", count["Birthday"])
	}
	if len(count["Thanksgiving"]) != 1 || count["Thanksgiving"][0] != "11-26" {
		t.Errorf("thanksgiving 2026: %v", count["Thanksgiving"])
	}
	// The 31st happens in January, March, May and July: four times, none of them moved into another month.
	if strings.Join(count["Rent"], " ") != "01-31 03-31 05-31 07-31" {
		t.Errorf("rent: %v", count["Rent"])
	}
}

// With both BYDAY and BYMONTHDAY a month's days are those that are both: Friday the 13th, not every Friday.
func TestMonthDayAndWeekday(t *testing.T) {
	ics := cal(
		ev("UID:f", "SUMMARY:Friday 13th", "DTSTART:20260213T190000", "RRULE:FREQ=MONTHLY;BYDAY=FR;BYMONTHDAY=13"),
		ev("UID:y", "SUMMARY:November", "DTSTART:20201113T190000", "RRULE:FREQ=YEARLY;BYMONTH=11;BYDAY=FR;BYMONTHDAY=13"),
		ev("UID:l", "SUMMARY:Month end", "DTSTART:20260131T170000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=-1;COUNT=3"),
	)
	got := events(t, ics, time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local), time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local))
	days := map[string][]string{}
	for _, e := range got {
		days[e.Summary] = append(days[e.Summary], e.Start.Format("01-02"))
	}
	for _, c := range []struct{ summary, want string }{
		{"Friday 13th", "02-13 03-13 11-13"},
		{"November", "11-13"},
		{"Month end", "01-31 02-28 03-31"}, // BYMONTHDAY alone is as before
	} {
		if got := strings.Join(days[c.summary], " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.summary, got, c.want)
		}
	}
}

// BYSETPOS picks from the days the rest of a rule names, which is how Outlook and Nextcloud write the
// second Tuesday of a month or its last weekday: COUNT counts only the days picked, and a rule that
// picks none still ends.
func TestBySetPos(t *testing.T) {
	ics := cal(
		ev("UID:t", "SUMMARY:Second Tuesday", "DTSTART:20260113T190000", "RRULE:FREQ=MONTHLY;BYDAY=TU;BYSETPOS=2"),
		ev("UID:p", "SUMMARY:Payday", "DTSTART:20260130T090000", "RRULE:FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1;COUNT=4"),
		ev("UID:b", "SUMMARY:First and last", "DTSTART:20260102T090000", "RRULE:FREQ=MONTHLY;BYDAY=FR;BYSETPOS=1,-1;COUNT=4"),
		ev("UID:y", "SUMMARY:Year", "DTSTART:20250105T090000", "RRULE:FREQ=YEARLY;BYMONTH=1,3;BYDAY=SU;BYSETPOS=-1"),
		ev("UID:w", "SUMMARY:Week", "DTSTART:20260107T090000", "RRULE:FREQ=WEEKLY;BYDAY=MO,WE,FR;BYSETPOS=2;COUNT=3"),
		ev("UID:n", "SUMMARY:Never", "DTSTART:20260107T090000", "RRULE:FREQ=WEEKLY;BYDAY=WE;BYSETPOS=2"),
		ev("UID:a", "SUMMARY:All day", "DTSTART;VALUE=DATE:20260118", "EXDATE;VALUE=DATE:20260215", "RRULE:FREQ=MONTHLY;BYDAY=SU;BYSETPOS=3;COUNT=4"),
	)
	got := events(t, ics, time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local), time.Date(2026, 6, 1, 0, 0, 0, 0, time.Local))
	days := map[string][]string{}
	for _, e := range got {
		days[e.Summary] = append(days[e.Summary], e.Start.Format("01-02"))
	}
	for _, c := range []struct{ summary, want string }{
		{"Second Tuesday", "01-13 02-10 03-10 04-14 05-12"},
		{"Payday", "01-30 02-27 03-31 04-30"},
		{"First and last", "01-02 01-30 02-06 02-27"},
		{"Year", "03-29"},
		{"Week", "01-07 01-14 01-21"},
		{"Never", ""},
		{"All day", "01-18 03-15 04-19"},
	} {
		if got := strings.Join(days[c.summary], " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.summary, got, c.want)
		}
	}
}

// A yearly rule that names no month takes its days from the whole year: 20MO is the twentieth Monday of
// the year, as in RFC 5545's own example, and BYSETPOS counts over all twelve months.
func TestYearlyWithoutMonth(t *testing.T) {
	ics := cal(
		ev("UID:n", "SUMMARY:20th Monday", "DTSTART:19970519T090000", "RRULE:FREQ=YEARLY;BYDAY=20MO"),
		ev("UID:l", "SUMMARY:Last Sunday", "DTSTART:19971228T090000", "RRULE:FREQ=YEARLY;BYDAY=-1SU"),
		ev("UID:p", "SUMMARY:100th weekday", "DTSTART:19970520T090000", "RRULE:FREQ=YEARLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=100"),
		ev("UID:m", "SUMMARY:Last 15th", "DTSTART:19971215T090000", "RRULE:FREQ=YEARLY;BYMONTHDAY=1,15;BYSETPOS=-1"),
		ev("UID:f", "SUMMARY:Friday 13th", "DTSTART:19970613T090000", "RRULE:FREQ=YEARLY;BYDAY=FR;BYMONTHDAY=13"),
		ev("UID:x", "SUMMARY:Never", "DTSTART:19970519T090000", "RRULE:FREQ=YEARLY;BYDAY=MO;BYSETPOS=54"),
	)
	got := events(t, ics, time.Date(1997, 1, 1, 0, 0, 0, 0, time.Local), time.Date(2000, 1, 1, 0, 0, 0, 0, time.Local))
	days := map[string][]string{}
	for _, e := range got {
		days[e.Summary] = append(days[e.Summary], e.Start.Format("2006-01-02"))
	}
	for _, c := range []struct{ summary, want string }{
		{"20th Monday", "1997-05-19 1998-05-18 1999-05-17"},
		{"Last Sunday", "1997-12-28 1998-12-27 1999-12-26"},
		{"100th weekday", "1997-05-20 1998-05-20 1999-05-20"},
		{"Last 15th", "1997-12-15 1998-12-15 1999-12-15"},
		{"Friday 13th", "1997-06-13 1998-02-13 1998-03-13 1998-11-13 1999-08-13"},
		{"Never", ""},
	} {
		if got := strings.Join(days[c.summary], " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.summary, got, c.want)
		}
	}
}

// A day a rule names twice, as the 30th and the last of the month, is one day: it shows once, COUNT
// counts it once and BYSETPOS gives it one place.
func TestADayNamedTwiceIsOneDay(t *testing.T) {
	ics := cal(
		ev("UID:c", "SUMMARY:Count", "DTSTART:20260430T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=30,-1;COUNT=3"),
		ev("UID:p", "SUMMARY:Last but one", "DTSTART:20260415T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=15,30,-1;BYSETPOS=-2;COUNT=2"),
		ev("UID:w", "SUMMARY:Week", "DTSTART:20260406T090000", "RRULE:FREQ=WEEKLY;BYDAY=MO,MO,WE;COUNT=3"),
	)
	days := map[string][]string{}
	for _, e := range events(t, ics, time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local), time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local)) {
		days[e.Summary] = append(days[e.Summary], e.Start.Format("01-02"))
	}
	for _, c := range []struct{ summary, want string }{
		{"Count", "04-30 05-30 05-31"},
		{"Last but one", "04-15 05-30"},
		{"Week", "04-06 04-08 04-13"},
	} {
		if got := strings.Join(days[c.summary], " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.summary, got, c.want)
		}
	}
}

// Weeks and days of the year are not read: such a rule stays in the month it starts in, and does not
// spread over the whole year.
func TestAWeekOfTheYearStaysInItsMonth(t *testing.T) {
	for _, rule := range []string{"BYWEEKNO=20;BYDAY=MO", "BYYEARDAY=132;BYDAY=MO", "BYWEEKNO=20"} {
		ics := cal(ev("UID:w", "SUMMARY:W", "DTSTART:20250512T090000", "RRULE:FREQ=YEARLY;"+rule))
		got := events(t, ics, time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local), time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local))
		if len(got) == 0 {
			t.Errorf("%s: nothing in 2026", rule)
		}
		for _, e := range got {
			if e.Start.Month() != time.May {
				t.Errorf("%s: %s", rule, e.Start.Format("2006-01-02"))
			}
		}
	}
}

// A daily rule with BYDAY happens only on those days, as Thunderbird writes "every weekday": COUNT counts
// only the days that happen, INTERVAL steps before the days are picked, and a rule none of whose
// steps fall on its days still ends.
func TestDailyByDay(t *testing.T) {
	ics := cal(
		ev("UID:wd", "SUMMARY:Weekday", "DTSTART:20261005T090000", "RRULE:FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR"),
		ev("UID:c", "SUMMARY:Counted", "DTSTART:20261005T090000", "RRULE:FREQ=DAILY;BYDAY=MO,WE,FR;COUNT=4"),
		ev("UID:i", "SUMMARY:Every other", "DTSTART:20261005T090000", "RRULE:FREQ=DAILY;INTERVAL=2;BYDAY=MO,TU,WE,TH,FR"),
		ev("UID:n", "SUMMARY:Never", "DTSTART:20261005T090000", "RRULE:FREQ=DAILY;INTERVAL=7;BYDAY=TU"),
	)
	got := events(t, ics, time.Date(2026, 10, 5, 0, 0, 0, 0, time.Local), time.Date(2026, 10, 14, 0, 0, 0, 0, time.Local))
	days := map[string][]string{}
	for _, e := range got {
		days[e.Summary] = append(days[e.Summary], e.Start.Format("01-02"))
	}
	for _, c := range []struct{ summary, want string }{
		{"Weekday", "10-05 10-06 10-07 10-08 10-09 10-12 10-13"}, // not Saturday the 10th or Sunday the 11th
		{"Counted", "10-05 10-07 10-09 10-12"},
		{"Every other", "10-05 10-07 10-09 10-13"}, // the step to Sunday the 11th is left out
		{"Never", ""},
	} {
		if got := strings.Join(days[c.summary], " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.summary, got, c.want)
		}
	}
}

// A DURATION in days is days on the calendar, not 24 hours each (RFC 5545 3.3.6): across the change of
// clocks a day is 23 or 25 hours, so an all-day event still ends at midnight and a timed one at its hour.
func TestDurationInDaysAcrossTheClockChange(t *testing.T) {
	old := time.Local
	time.Local = denver(t)
	defer func() { time.Local = old }()
	ics := cal(
		ev("UID:s", "SUMMARY:Sundays", "DTSTART;VALUE=DATE:20260301", "DURATION:P1D", "RRULE:FREQ=WEEKLY;COUNT=2"),
		ev("UID:f", "SUMMARY:Retreat", "DTSTART;TZID=America/Denver:20261031T120000", "DURATION:P1DT30M"),
	)
	got := events(t, ics, time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local), time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local))
	if len(got) != 3 {
		t.Fatalf("got %d events: %+v", len(got), got)
	}
	if want := time.Date(2026, 3, 9, 0, 0, 0, 0, time.Local); !got[1].End.Equal(want) {
		t.Errorf("the Sunday clocks go forward ends %v, want %v", got[1].End, want)
	}
	if want := time.Date(2026, 11, 1, 12, 30, 0, 0, time.Local); !got[2].End.Equal(want) {
		t.Errorf("a day and half an hour from noon the day before clocks go back ends %v, want %v", got[2].End, want)
	}
	if got := events(t, ics, time.Date(2026, 3, 9, 0, 0, 0, 0, time.Local), time.Date(2026, 3, 10, 0, 0, 0, 0, time.Local)); len(got) != 0 {
		t.Errorf("the Sunday spills into Monday: %+v", got)
	}
}

// WKST is the day a rule's weeks start on, which picks the days of a weekly rule with an INTERVAL: RFC
// 5545's own example, every other week on Tuesday and Sunday, is other Sundays when weeks start on Sunday.
func TestWeeklyWeekStart(t *testing.T) {
	ics := cal(
		ev("UID:mo", "SUMMARY:Monday", "DTSTART:19970805T090000", "RRULE:FREQ=WEEKLY;INTERVAL=2;COUNT=4;BYDAY=TU,SU;WKST=MO"),
		ev("UID:su", "SUMMARY:Sunday", "DTSTART:19970805T090000", "RRULE:FREQ=WEEKLY;INTERVAL=2;COUNT=4;BYDAY=TU,SU;WKST=SU"),
		ev("UID:no", "SUMMARY:Default", "DTSTART:19970805T090000", "RRULE:FREQ=WEEKLY;INTERVAL=2;COUNT=4;BYDAY=TU,SU"),
	)
	got := events(t, ics, time.Date(1997, 8, 1, 0, 0, 0, 0, time.Local), time.Date(1997, 10, 1, 0, 0, 0, 0, time.Local))
	days := map[string][]string{}
	for _, e := range got {
		days[e.Summary] = append(days[e.Summary], e.Start.Format("01-02"))
	}
	for _, c := range []struct{ summary, want string }{
		{"Monday", "08-05 08-10 08-19 08-24"},
		{"Sunday", "08-05 08-17 08-19 08-31"},
		{"Default", "08-05 08-10 08-19 08-24"}, // weeks start on Monday when the rule does not say
	} {
		if got := strings.Join(days[c.summary], " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.summary, got, c.want)
		}
	}
}

func TestMovedAndCanceledOccurrences(t *testing.T) {
	ics := cal(
		ev("UID:s", "SUMMARY:Standup", "DTSTART:20261005T090000", "DTEND:20261005T091500", "RRULE:FREQ=DAILY;COUNT=5"),
		ev("UID:s", "SUMMARY:Standup (late)", "RECURRENCE-ID:20261006T090000", "DTSTART:20261006T110000", "DTEND:20261006T111500"),
		ev("UID:s", "SUMMARY:Standup", "RECURRENCE-ID:20261008T090000", "DTSTART:20261008T090000", "STATUS:CANCELLED"),
	)
	got := events(t, ics, time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local), time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local))
	var s []string
	for _, e := range got {
		s = append(s, e.Start.Format("02 15:04")+" "+e.Summary)
	}
	want := "05 09:00 Standup|06 11:00 Standup (late)|07 09:00 Standup|09 09:00 Standup"
	if strings.Join(s, "|") != want {
		t.Errorf("got %q\nwant %q", strings.Join(s, "|"), want)
	}
}

// A meeting set up elsewhere, by Outlook's name for that zone, comes at its own moment on the device's clock.
func TestOutlookZonesElsewhere(t *testing.T) {
	old := time.Local
	time.Local = denver(t)
	defer func() { time.Local = old }()
	for tzid, want := range map[string]string{
		"India Standard Time":            "10-11 22:30",
		"China Standard Time":            "10-11 20:00",
		"Tokyo Standard Time":            "10-11 19:00",
		"AUS Eastern Standard Time":      "10-11 17:00",
		"E. South America Standard Time": "10-12 07:00",
		"Central European Standard Time": "10-12 02:00",
		"UTC-11":                         "10-12 15:00",
		"\"tzone://Microsoft/Utc\"":      "10-12 04:00",
	} {
		got := events(t, cal(ev("UID:m", "SUMMARY:Meeting", "DTSTART;TZID="+tzid+":20261012T100000")),
			time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local), time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local))
		if len(got) != 1 || got[0].Start.Format("01-02 15:04") != want {
			t.Errorf("10:00 in %s: %+v, want %s", tzid, got, want)
		}
	}
	for name, zone := range windowsZones {
		if _, err := time.LoadLocation(zone); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Outlook names zones its own way, long lines are folded, and alarms inside an event are not events.
func TestOutlookZonesFoldingAndAlarms(t *testing.T) {
	old := time.Local
	time.Local = denver(t)
	defer func() { time.Local = old }()
	ics := cal(ev("UID:o", "SUMMARY:A meeting with a very long", " name that was folded",
		"DTSTART;TZID=Eastern Standard Time:20261012T100000", "DTEND;TZID=Eastern Standard Time:20261012T110000",
		"BEGIN:VALARM", "TRIGGER:-PT15M", "SUMMARY:not an event", "END:VALARM"))
	got := events(t, ics, time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local), time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local))
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	if got[0].Summary != "A meeting with a very longname that was folded" || got[0].Start.Hour() != 8 {
		t.Errorf("got %+v (10:00 Eastern is 8:00 Mountain)", got[0])
	}
}

// An event starting in the hour repeated when the clocks go back ends after it starts: 01:30 MST
// (the second 01:30) plus PT30M is 02:00 MST, not 01:00 MST.
func TestDurationInTheRepeatedHour(t *testing.T) {
	den, err := time.LoadLocation("America/Denver")
	if err != nil {
		t.Skip("no tz database:", err)
	}
	start := time.Date(2026, 11, 1, 8, 30, 0, 0, time.UTC).In(den) // 01:30 MST, after the change
	v := &vevent{duration: 30 * time.Minute}
	end := v.endFor(start)
	if got := end.Sub(start); got != 30*time.Minute {
		t.Errorf("end %v is %v after start %v, want 30m", end, got, start)
	}
}

// A calendar comes from the network, so a rule made to be slow, or to overflow the 32-bit int of an
// Echo, ends as soon as it is past the time asked for.
func TestARuleMadeToBeSlow(t *testing.T) {
	start := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC) // a Monday
	to := time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC)
	week := "MO,TU,WE,TH,FR,SA,SU"
	for _, c := range []struct {
		name, rule string
		want       int
	}{
		{"one weekday many times", "FREQ=MONTHLY;COUNT=5;BYDAY=MO" + strings.Repeat(",MO", 100000), 5},
		{"one month many times", "FREQ=YEARLY;COUNT=5;BYDAY=" + week + ";BYMONTH=1" + strings.Repeat(",1", 100000), 5},
		{"one day many times", "FREQ=MONTHLY;COUNT=5;BYMONTHDAY=7" + strings.Repeat(",7", 100000), 5},
		{"one position many times", "FREQ=YEARLY;COUNT=5;BYDAY=" + week + ";BYSETPOS=9" + strings.Repeat(",9", 100000), 5},
		{"a year too far", "FREQ=YEARLY;INTERVAL=2147483647;BYDAY=" + week + ";BYSETPOS=5", 1},
		{"a month too far", "FREQ=MONTHLY;INTERVAL=2147483647", 1},
		{"a week too far", "FREQ=WEEKLY;INTERVAL=2147483647", 1},
		{"a day too far", "FREQ=DAILY;INTERVAL=2147483647", 1},
		{"more than an int", "FREQ=YEARLY;INTERVAL=99999999999999999999", 1},
		{"no such weekday of a month", "FREQ=MONTHLY;BYDAY=99MO,-99MO", 0},
		{"no such day of a month", "FREQ=MONTHLY;BYMONTHDAY=99,-99", 0},
		{"no such position", "FREQ=MONTHLY;BYDAY=" + week + ";BYSETPOS=32,400,-400", 0},
		{"never on a Tuesday", "FREQ=DAILY;INTERVAL=7;BYDAY=TU", 0},
	} {
		v := &vevent{start: start, rrule: c.rule}
		began := time.Now()
		if got := v.occurrences(to); len(got) != c.want {
			t.Errorf("%s: %d occurrences, want %d", c.name, len(got), c.want)
		}
		if took := time.Since(began); took > 2*time.Second {
			t.Errorf("%s: took %v", c.name, took)
		}
	}
}

// UNTIL is the last moment that still counts, also where it ends the walk before the time asked for.
func TestUntilIsIncluded(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC)
	for rule, want := range map[string]int{
		"FREQ=DAILY;UNTIL=20260103T000000Z":         3,
		"FREQ=WEEKLY;UNTIL=20260115T000000Z":        3,
		"FREQ=MONTHLY;UNTIL=20260301T000000Z":       3,
		"FREQ=YEARLY;UNTIL=20280101T000000Z":        3,
		"FREQ=MONTHLY;UNTIL=20260228T235959Z":       2,
		"FREQ=DAILY;UNTIL=20251231T000000Z":         0,
		"FREQ=YEARLY;UNTIL=20500101T000000Z":        10,
		"FREQ=MONTHLY;BYDAY=1TH;UNTIL=20260305":     3,
		"FREQ=WEEKLY;BYDAY=TH;UNTIL=20260108T0000Z": 522,
	} {
		v := &vevent{start: start, rrule: rule}
		if got := v.occurrences(to); len(got) != want {
			t.Errorf("%s: %d occurrences, want %d: %v", rule, len(got), want, got[:min(len(got), 5)])
		}
	}
}
