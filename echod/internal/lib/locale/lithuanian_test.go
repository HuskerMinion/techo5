package locale

import (
	"testing"
	"time"
)

func TestLithuanianDates(t *testing.T) {
	d := time.Date(2026, 12, 30, 21, 32, 0, 0, time.UTC)
	cases := map[string][2]string{
		"long":                          {LongDate(d, "lt"), "Trečiadienis, gruodžio 30 d."},
		"short":                         {ShortDate(d, "lt"), "Tr, gruod. 30 d."},
		"day":                           {Weekday(d, "lt"), "Trečiadienis"},
		"month and day":                 {MonthDay(d, "lt"), "gruodžio 30 d."},
		"short month and day":           {ShortMonthDay(d, "lt"), "gruod. 30 d."},
		"month heading":                 {MonthYear(d, "lt"), "2026 m. gruodis"},
		"short month heading":           {ShortMonthYear(d, "lt"), "2026 m. gruod."},
		"photo":                         {PhotoDate(d, "lt"), "2026 m. gruodžio 30 d."},
		"today":                         {Today("lt"), "Šiandien"},
		"rain":                          {Sky("rainy", "lt"), "Lietus"},
		"temperature":                   {WeatherTemperature("4.9°", "lt"), "4,9°"},
		"English temperature unchanged": {WeatherTemperature("4.9°", "en"), "4.9°"},
		"empty temperature":             {WeatherTemperature("", "lt"), ""},
		"photo plural":                  {YearsAgo("lt", 12), "Prieš 12 metų"},
		"photo plural 2":                {YearsAgo("lt", 22), "Prieš 22 metus"},
	}
	for key, c := range cases {
		if c[0] != c[1] {
			t.Errorf("%s: got %q; want %q", key, c[0], c[1])
		}
	}
	for month := time.January; month <= time.December; month++ {
		x := time.Date(2026, month, 5, 0, 0, 0, 0, time.UTC)
		if MonthDay(x, "lt") == MonthDay(x, "en") || MonthYear(x, "lt") == MonthYear(x, "en") {
			t.Errorf("month %v not localized", month)
		}
	}
	if Sky("unknown", "lt") != "" {
		t.Fatal("unknown weather should not be shown")
	}
}
