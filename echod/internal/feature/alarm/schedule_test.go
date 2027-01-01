package alarm

import (
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

var testZone = func() *time.Location {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		return time.FixedZone("EDT", -4*3600)
	}
	return loc
}()

// Wednesday 16 September 2026.
func at(day, hour, min int) time.Time { return time.Date(2026, 9, day, hour, min, 0, 0, testZone) }

func TestNextRepeatsOnItsDays(t *testing.T) {
	weekdays := source{hour: 7, min: 30, days: config.DaysWeekdays}
	for _, tc := range []struct {
		name string
		from time.Time
		want time.Time
	}{
		{"later today", at(16, 6, 0), at(16, 7, 30)},
		{"exactly now", at(16, 7, 30), at(16, 7, 30)},
		{"tomorrow once today has passed", at(16, 8, 0), at(17, 7, 30)},
		{"over the weekend to Monday", at(18, 9, 0), at(21, 7, 30)},
	} {
		got, ok := weekdays.next(tc.from)
		if !ok || !got.Equal(tc.want) {
			t.Errorf("%s: next = %v %v, want %v", tc.name, got, ok, tc.want)
		}
	}
}

func TestNextOnceIsTheNextOccurrence(t *testing.T) {
	once := source{hour: 6, min: 0}
	if got, _ := once.next(at(16, 5, 0)); !got.Equal(at(16, 6, 0)) {
		t.Errorf("before it: %v", got)
	}
	if got, _ := once.next(at(16, 22, 0)); !got.Equal(at(17, 6, 0)) {
		t.Errorf("after it: %v, want tomorrow morning", got)
	}

	fixed := source{once: at(17, 7, 0)}
	if _, ok := fixed.next(at(17, 7, 1)); ok {
		t.Error("a fixed moment in the past rang again")
	}
}

// Across the autumn clock change a 7:30 alarm is still 7:30 on the wall.
func TestNextKeepsWallTimeAcrossDST(t *testing.T) {
	daily := source{hour: 7, min: 30, days: config.DaysEvery}
	got, _ := daily.next(time.Date(2026, 11, 1, 1, 0, 0, 0, testZone))
	if got.Hour() != 7 || got.Minute() != 30 || got.Day() != 1 {
		t.Errorf("next = %v, want 7:30 on 1 November", got)
	}
}

// The clocks go forward over an alarm's time: that day it rings once, at the moment time.Date makes of
// it, and from the day after at its own time again.
func TestAnAlarmInTheHourTheClocksSkip(t *testing.T) {
	const sunday, saturday = 1 << time.Sunday, 1 << time.Saturday
	for _, tc := range []struct {
		name, zone string
		month      time.Month
		day        int // the day the clocks go forward
		hour, min  int
		days       uint8
		want       []string // the rings from noon two days before to noon two days after
	}{
		{"Zurich", "Europe/Zurich", 3, 29, 2, 30, config.DaysEvery, []string{"28 02:30", "29 03:30", "30 02:30", "31 02:30"}},
		{"New York", "America/New_York", 3, 8, 2, 30, config.DaysEvery, []string{"07 02:30", "08 01:30", "09 02:30", "10 02:30"}},
		// Here the clocks go forward at midnight.
		{"Cairo", "Africa/Cairo", 4, 24, 0, 0, config.DaysEvery, []string{"23 00:00", "24 01:00", "25 00:00", "26 00:00"}},
		{"Santiago", "America/Santiago", 9, 6, 0, 30, config.DaysEvery, []string{"05 00:30", "05 23:30", "07 00:30", "08 00:30"}},
		{"Santiago on Sundays", "America/Santiago", 9, 6, 0, 30, sunday, []string{"05 23:30"}},
		{"Santiago on Saturdays", "America/Santiago", 9, 6, 0, 30, saturday, []string{"05 00:30"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Skip(err)
			}
			if on := time.Date(2026, tc.month, tc.day, tc.hour, tc.min, 0, 0, loc); on.Hour() == tc.hour {
				t.Skipf("the clocks do not skip %02d:%02d on that day in this zone database", tc.hour, tc.min)
			}
			s := source{hour: tc.hour, min: tc.min, days: tc.days}
			var rang []string
			end := time.Date(2026, tc.month, tc.day+2, 12, 0, 0, 0, loc)
			for last := time.Date(2026, tc.month, tc.day-2, 12, 0, 0, 0, loc); last.Before(end); last = last.Add(look) {
				if now := last.Add(look); len(due([]source{s}, last, now)) > 0 {
					rang = append(rang, now.Format("02 15:04"))
				}
			}
			if !slices.Equal(rang, tc.want) {
				t.Errorf("rang at %q, want %q", rang, tc.want)
			}
			// What the screen and Home Assistant are told that afternoon.
			noon := time.Date(2026, tc.month, tc.day, 12, 0, 0, 0, loc)
			if got, ok := s.next(noon); !ok || got.Hour() != tc.hour || got.Minute() != tc.min {
				t.Errorf("next that noon = %v %v, want one at %02d:%02d", got, ok, tc.hour, tc.min)
			}
		})
	}
}

func TestDueRingsWhatFellInTheWindowOnly(t *testing.T) {
	sources := []source{
		{key: "a", hour: 7, min: 30, days: config.DaysEvery},
		{key: "b", hour: 7, min: 31, days: config.DaysEvery},
	}
	got := due(sources, at(16, 7, 29), at(16, 7, 30))
	if len(got) != 1 || got[0].key != "a" {
		t.Errorf("due = %+v, want just a", got)
	}
	// The next look starts where the last ended: a is not rung twice.
	got = due(sources, at(16, 7, 30), at(16, 7, 31))
	if len(got) != 1 || got[0].key != "b" {
		t.Errorf("due = %+v, want just b", got)
	}
}

// A clock that jumps hours forward rings nothing it skipped over by more than stale.
func TestDueSkipsStaleRings(t *testing.T) {
	sources := []source{{key: "early", hour: 3, min: 0, days: config.DaysEvery}, {key: "now", hour: 9, min: 55, days: config.DaysEvery}}
	got := due(sources, at(16, 1, 0), at(16, 10, 0))
	if len(got) != 1 || got[0].key != "now" {
		t.Errorf("due = %+v, want only the one five minutes ago", got)
	}
}

func TestFromHelper(t *testing.T) {
	if s, ok := fromHelper("input_datetime.wake", "06:45:00", testZone); !ok || s.hour != 6 || s.min != 45 || s.days != config.DaysEvery {
		t.Errorf("time only = %+v %v, want every day at 6:45", s, ok)
	}
	if s, ok := fromHelper("input_datetime.trip", "2026-09-20 04:15:00", testZone); !ok || !s.once.Equal(time.Date(2026, 9, 20, 4, 15, 0, 0, testZone)) {
		t.Errorf("date and time = %+v %v", s, ok)
	}
	for _, bad := range []string{"", "unknown", "unavailable", "2026-09-20"} {
		if _, ok := fromHelper("x", bad, testZone); ok {
			t.Errorf("%q made an alarm", bad)
		}
	}
}

func TestParseClock(t *testing.T) {
	for in, want := range map[string][2]int{
		"7:30": {7, 30}, "07:30": {7, 30}, "19:05:00": {19, 5}, "7:30 pm": {19, 30}, "7:30 P.M.": {19, 30}, "6am": {6, 0}, "12 am": {0, 0},
		// As speech to text writes them.
		"8.14am": {8, 14}, "8.14 a.m.": {8, 14}, "8-18 AM": {8, 18}, "8.30": {8, 30}, "11.30 p.m.": {23, 30},
	} {
		h, m, err := parseClock(in)
		if err != nil || h != want[0] || m != want[1] {
			t.Errorf("parseClock(%q) = %d:%02d %v, want %d:%02d", in, h, m, err, want[0], want[1])
		}
	}
	for _, bad := range []string{"", "soon", "25:00"} {
		if _, _, err := parseClock(bad); err == nil {
			t.Errorf("parseClock(%q) accepted", bad)
		}
	}
}

func TestDays(t *testing.T) {
	for in, want := range map[string]uint8{
		"": config.DaysOnce, "daily": config.DaysEvery, "weekdays": config.DaysWeekdays, "Weekends": config.DaysWeekends,
		"mon,wed,fri": 0b0101010, "tuesday thursday": 0b0010100,
		"Mo,We,Fr": 0b0101010, "tu th": 0b0010100, "sa,su": config.DaysWeekends, "Mo,Tue,Wed": 0b0001110,
		"Mon, Wed, Fri.": 0b0101010, "tu; th;": 0b0010100,
	} {
		if got, err := config.ParseDays(in); err != nil || got != want {
			t.Errorf("ParseDays(%q) = %07b %v, want %07b", in, got, err, want)
		}
	}
	for _, bad := range []string{"someday", "t", "s", "mo,x", "1", "12", "1,3,5", "mo-fr", "mon-fri", "mon1"} {
		if _, err := config.ParseDays(bad); err == nil {
			t.Errorf("ParseDays accepted %q", bad)
		}
	}
	if got := config.DaysLabel(0b0101010); got != "Mon Wed Fri" {
		t.Errorf("DaysLabel = %q", got)
	}
}
