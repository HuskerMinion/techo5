package assistant

import (
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/pkg/tzrule"
)

// localFrom is a zone as the device has it (#1089): the zoneinfo file feature/timezone builds from Home
// Assistant's POSIX rule, read as Go reads /etc/localtime, so the location's own name is "Local".
func localFrom(t *testing.T, rule string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocationFromTZData("Local", tzrule.TZif(rule))
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// The model is told the local date unmistakably (#1089): with its offset from UTC and the zone's
// abbreviation, never Go's "Local", and with today, tomorrow and yesterday named, so an evening in New
// York, already the next day in UTC, is not answered with the UTC date.
func TestInstructionsSayTheLocalDate(t *testing.T) {
	ny := localFrom(t, "EST5EDT,M3.2.0,M11.1.0")
	cet := localFrom(t, "CET-1CEST,M3.5.0,M10.5.0/3")
	india := localFrom(t, "<+0530>-5:30")
	for _, c := range []struct {
		name string
		now  time.Time
		want []string
		not  []string
	}{
		{"new york evening, next day in UTC", time.Date(2026, 12, 19, 0, 42, 0, 0, time.UTC).In(ny),
			[]string{"Friday, December 18, 2026, 7:42 PM, UTC-05:00 (EST)",
				"Today is Friday, December 18, 2026", "tomorrow is Saturday, December 19, 2026",
				"yesterday was Thursday, December 17, 2026",
				"Saturday December 19, Sunday December 20, Monday December 21, Tuesday December 22, " +
					"Wednesday December 23, Thursday December 24, Friday December 25"},
			[]string{"Local", "Today is Saturday"}},
		{"new york summer, just before midnight UTC", time.Date(2026, 7, 3, 23, 59, 0, 0, time.UTC).In(ny),
			[]string{"Friday, July 3, 2026, 7:59 PM, UTC-04:00 (EDT)", "Today is Friday, July 3, 2026",
				"tomorrow is Saturday, July 4, 2026", "yesterday was Thursday, July 2, 2026"},
			[]string{"Local"}},
		{"berlin just after midnight, still yesterday in UTC", time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC).In(cet),
			[]string{"Friday, January 1, 2027, 12:30 AM, UTC+01:00 (CET)", "Today is Friday, January 1, 2027",
				"tomorrow is Saturday, January 2, 2027", "yesterday was Thursday, December 31, 2026"},
			[]string{"Local"}},
		{"a zone with no letters", time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC).In(india),
			[]string{"Saturday, December 19, 2026, 1:30 AM, UTC+05:30.", "Today is Saturday, December 19, 2026"},
			[]string{"Local", "(+0530)"}},
	} {
		got := instructions(config.Brain{}, c.now)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: instructions lack %q:\n%s", c.name, w, got[:min(len(got), 700)])
			}
		}
		for _, n := range c.not {
			if strings.Contains(got, n) {
				t.Errorf("%s: instructions have %q:\n%s", c.name, n, got[:min(len(got), 700)])
			}
		}
	}
}
