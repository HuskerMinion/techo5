//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// The Weather style (#813) on each Show panel and text size, over the weather art, with the weather and
// without it, and in German: the time, the date and the weather stay inside the screen and the weather
// opens the forecast. With SHOW_PREVIEW set, each is written there to look at.
func TestWeatherStyleDraws(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	previewFont(t)
	t.Cleanup(func() {
		_ = config.Set().Screen().ClockStyle("")
		_ = config.Set().Screen().TextSize(0)
		_ = config.Set().Screen().Language("")
	})
	if err := config.Set().Screen().ClockStyle(styleWeather); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 9, 16, 14, 7, 38, 0, time.Local) // a Wednesday: the longest day names
	rise, set := time.Date(2026, 9, 16, 6, 48, 0, 0, time.Local), time.Date(2026, 9, 16, 19, 5, 0, 0, time.Local)
	facts := styleFacts{days: []hass.Day{{When: at, Condition: "partlycloudy", High: 74, Low: 55, HasHigh: true, HasLow: true}}}
	sky := home.Weather{Condition: "partlycloudy", Temp: "72°", Humidity: "64%"}
	dir := os.Getenv("SHOW_PREVIEW")
	for _, v := range []struct {
		name, lang string
		weather    home.Weather
		facts      styleFacts
		sizes      []int
		at         time.Time
	}{
		{"", "", sky, facts, []int{100, 125, 150}, at},
		{"-noweather", "", home.Weather{}, facts, []int{100, 125}, at},
		{"-noforecast", "", sky, styleFacts{}, []int{100, 125}, at},
		{"-notemp", "", home.Weather{Condition: "rainy"}, facts, []int{100}, at},
		{"-nocond", "", home.Weather{Temp: "72°", Humidity: "64%"}, facts, []int{100, 125}, at},
		{"-de", "de", sky, facts, []int{100, 125}, at},
		{"-it", "it", sky, facts, []int{100, 125}, at},
		{"-night", "", home.Weather{Condition: "clear-night", Temp: "45°", Humidity: "80%"}, facts, []int{125}, at.Add(6*time.Hour + 48*time.Minute)},
	} {
		at := v.at
		if err := config.Set().Screen().Language(v.lang); err != nil {
			t.Fatal(err)
		}
		for _, panel := range []struct {
			name       string
			wide, high int
		}{{"show5", showWide, showHigh}, {"show8", show8Wide, show8High}, {"skylight", skylightWide, skylightHigh}} {
			for _, size := range v.sizes {
				if size == 150 && panel.name != "skylight" {
					continue // 150% is the Skylight's alone
				}
				if err := config.Set().Screen().TextSize(size); err != nil {
					t.Fatal(err)
				}
				img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
				r := newRenderer(img)
				s := scene{now: at, phase: "idle", weather: v.weather, style: v.facts}
				// The art's landscape drawn here and now, which the screen draws off its own goroutine.
				k := artKey{artCondFor(v.weather.Condition), artTimeFor(at, rise, set, true), panel.wide, panel.high, artSeed()}
				arts.mu.Lock()
				if arts.land == nil || arts.land.key != k {
					arts.land, arts.frame = paintLandscape(k), nil
				}
				arts.mu.Unlock()
				s.slideshow = artFrame(at, v.weather.Condition, rise, set, true, artMoon{}, panel.wide, panel.high)
				if s.slideshow == nil {
					t.Fatal("no weather art")
				}
				r.draw(s)
				if !r.dateTapped(image.Pt(panel.wide/4, panel.high/2)) {
					t.Errorf("%s%s at %d%%: a tap on the time panel does not open the calendar", panel.name, v.name, size)
				}
				if v.weather.Temp != "" && !r.weatherTapped(image.Pt(panel.wide*5/6, panel.high/2)) {
					t.Errorf("%s%s at %d%%: a tap on the weather panel does not open the forecast", panel.name, v.name, size)
				}
				if dir == "" {
					continue
				}
				f, err := os.Create(filepath.Join(dir, fmt.Sprintf("weatherstyle-%s%s-%d.png", panel.name, v.name, size)))
				if err != nil {
					t.Fatal(err)
				}
				if err := png.Encode(f, img); err != nil {
					t.Fatal(err)
				}
				f.Close()
			}
		}
	}
}

// Late in the evening (for example 22:17), Met.no's daily[0] covers only the remaining hour of today
// (Max 5° / Min 5° while live is 4°): weatherRange24 spans the rolling next 24 hours when hourly points
// are present, clamps with the live reading, and falls back to daily clamped with the live reading (#813).
func TestWeatherRange24AndDigitSize(t *testing.T) {
	at := time.Date(2026, 12, 2, 22, 17, 0, 0, time.Local)
	dailyOnly := scene{
		now:     at,
		weather: home.Weather{Condition: "cloudy", Temp: "4°"},
		style:   styleFacts{days: []hass.Day{{When: at, High: 5, Low: 5, HasHigh: true, HasLow: true}}},
	}
	hi, lo, ok := weatherRange24(dailyOnly)
	if !ok || hi != 5 || lo != 4 {
		t.Fatalf("daily fallback with live 4°: got (%v, %v, %v), want (5, 4, true)", hi, lo, ok)
	}

	withHours := dailyOnly
	withHours.style.hours = []hass.Day{
		{When: time.Date(2026, 12, 2, 21, 0, 0, 0, time.Local), High: 19, HasHigh: true}, // past hour -> ignored
		{When: time.Date(2026, 12, 2, 22, 0, 0, 0, time.Local), High: 5, HasHigh: true},
		{When: time.Date(2026, 12, 3, 4, 0, 0, 0, time.Local), High: 1, HasHigh: true},
		{When: time.Date(2026, 12, 3, 15, 0, 0, 0, time.Local), High: 11, HasHigh: true},
		{When: time.Date(2026, 12, 3, 23, 0, 0, 0, time.Local), High: 22, HasHigh: true}, // >24h -> ignored
	}
	hi, lo, ok = weatherRange24(withHours)
	if !ok || hi != 11 || lo != 1 {
		t.Fatalf("rolling 24h range: got (%v, %v, %v), want (11, 1, true)", hi, lo, ok)
	}

	// Verify 2-digit Max/Min numbers are no longer clamped by "-88°" on Show 5 at 100%.
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	colW := (showWide*2/5)/2 - r.s(28)
	if got := r.fitPx(true, 92, "74°", colW); got < 84 {
		t.Errorf("2-digit Max/Min px on Show 5 = %d (colW=%d), want >= 84", got, colW)
	}
}

// In a zone half an hour off UTC (India), the hour's entry that started at :00 local still counts at
// :45: the window starts at the entry covering now, not at a UTC-rounded hour.
func TestWeatherRange24InAHalfHourZone(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	at := time.Date(2026, 12, 2, 14, 45, 0, 0, ist)
	s := scene{
		now:     at,
		weather: home.Weather{Condition: "sunny", Temp: "30°"},
		style: styleFacts{hours: []hass.Day{
			{When: time.Date(2026, 12, 2, 13, 0, 0, 0, ist), High: 40, HasHigh: true}, // past -> ignored
			{When: time.Date(2026, 12, 2, 14, 0, 0, 0, ist), High: 33, HasHigh: true}, // covers now
			{When: time.Date(2026, 12, 3, 3, 0, 0, 0, ist), High: 21, HasHigh: true},
		}},
	}
	hi, lo, ok := weatherRange24(s)
	if !ok || hi != 33 || lo != 21 {
		t.Fatalf("half-hour zone at :45: got (%v, %v, %v), want (33, 21, true)", hi, lo, ok)
	}
}
