package home

import (
	"slices"
	"testing"
	"time"
	_ "time/tzdata" // the zone below, whatever the machine running the test has

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// The screens and the assistant call the forecast's first day today, so one fetched before midnight
// must not still start with yesterday after it.
func TestForecastStartsToday(t *testing.T) {
	now := time.Now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	f := &Feature{forecast: []hass.Day{
		{When: midnight.AddDate(0, 0, -1), High: 10},
		{When: midnight, High: 20},
		{When: midnight.AddDate(0, 0, 1), High: 30},
	}}
	if days := f.Forecast(); len(days) != 2 || days[0].High != 20 {
		t.Errorf("forecast = %+v, want today's and tomorrow's", days)
	}
}

func TestFromToday(t *testing.T) {
	newYork, zurich, auckland := time.FixedZone("EST", -5*3600), time.FixedZone("CET", 3600), time.FixedZone("NZDT", 13*3600)
	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	day := func(d, hour int, loc *time.Location) hass.Day {
		return hass.Day{When: time.Date(2026, 12, d, hour, 0, 0, 0, loc)}
	}
	for _, c := range []struct {
		name string
		now  time.Time
		days []hass.Day
		want int // how many of days are left, counted from the end
	}{
		{"before midnight", time.Date(2026, 12, 21, 23, 59, 0, 0, zurich), []hass.Day{day(21, 0, zurich), day(22, 0, zurich)}, 2},
		{"after midnight", time.Date(2026, 12, 22, 0, 0, 0, 0, zurich), []hass.Day{day(21, 0, zurich), day(22, 0, zurich)}, 1},
		{"local midnight sent in UTC", time.Date(2026, 12, 22, 0, 10, 0, 0, zurich), []hass.Day{day(20, 23, time.UTC), day(21, 23, time.UTC)}, 1},
		{"days given at noon", time.Date(2026, 12, 22, 18, 0, 0, 0, newYork), []hass.Day{day(21, 12, newYork), day(22, 12, newYork)}, 1},
		{"midnight UTC, west of Greenwich", time.Date(2026, 12, 22, 0, 10, 0, 0, newYork), []hass.Day{day(21, 0, time.UTC), day(22, 0, time.UTC)}, 1},
		{"midnight UTC, west of Greenwich in the evening", time.Date(2026, 12, 22, 23, 50, 0, 0, newYork), []hass.Day{day(21, 0, time.UTC), day(22, 0, time.UTC)}, 1},
		{"midnight UTC, east of Greenwich", time.Date(2026, 12, 22, 0, 10, 0, 0, auckland), []hass.Day{day(21, 0, time.UTC), day(22, 0, time.UTC)}, 1},
		{"over the new year", time.Date(2027, 1, 1, 0, 10, 0, 0, zurich), []hass.Day{day(31, 0, zurich), day(32, 0, zurich)}, 1},
		// The clocks go forward at midnight there, so this day has none: Go reads it as 23:00 the day before.
		{"a day without a midnight", time.Date(2026, 9, 6, 12, 0, 0, 0, santiago), []hass.Day{
			{When: time.Date(2026, 9, 5, 0, 0, 0, 0, santiago)}, {When: time.Date(2026, 9, 6, 0, 0, 0, 0, santiago)}}, 1},
		{"no date", time.Date(2026, 12, 22, 0, 10, 0, 0, zurich), []hass.Day{{}}, 1},
		{"every day over", time.Date(2026, 12, 30, 9, 0, 0, 0, zurich), []hass.Day{day(21, 0, zurich), day(22, 0, zurich)}, 0},
		{"none fetched", time.Date(2026, 12, 22, 9, 0, 0, 0, zurich), nil, 0},
	} {
		// As lib/hass hands them over: in the device's own time.
		for i := range c.days {
			if !c.days[i].When.IsZero() {
				c.days[i].When = c.days[i].When.In(c.now.Location())
			}
		}
		if got := fromToday(c.days, c.now); !slices.Equal(got, c.days[len(c.days)-c.want:]) {
			t.Errorf("%s: %+v left of %+v, want the last %d", c.name, got, c.days, c.want)
		}
	}
}
