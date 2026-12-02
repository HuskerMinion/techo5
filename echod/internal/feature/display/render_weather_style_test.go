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
	config.Use(filepath.Join(t.TempDir(), "state.json"))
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
