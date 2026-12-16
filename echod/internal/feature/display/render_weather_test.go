//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

func sampleForecast(at time.Time) []hass.Day {
	return []hass.Day{
		{When: at, Condition: "cloudy", High: 72, Low: 58, Rain: 10},
		{When: at.AddDate(0, 0, 1), Condition: "partlycloudy", High: 74, Low: 59, Rain: 5},
		{When: at.AddDate(0, 0, 2), Condition: "sunny", High: 78, Low: 60},
		{When: at.AddDate(0, 0, 3), Condition: "rainy", High: 68, Low: 55, Rain: 60},
		{When: at.AddDate(0, 0, 4), Condition: "cloudy", High: 70, Low: 56, Rain: 20},
		{When: at.AddDate(0, 0, 5), Condition: "sunny", High: 76, Low: 58},
	}
}

// On cloudy and partly cloudy skies with weather animation on, the big cloud behind the forecast
// drifts deterministically with time and allocates nothing on cached frames. With animation off
// (fxNone), the page stays completely still.
func TestWeatherPageDriftingCloudAndSwitchOff(t *testing.T) {
	t0 := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	t1 := t0.Add(20 * time.Second)
	days := sampleForecast(t0)

	for _, cond := range []string{"cloudy", "partlycloudy", home.PartlyCloudyNight} {
		drawAt := func(when time.Time, fx skyFx) []byte {
			img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
			r := newRenderer(img)
			r.draw(scene{
				now: when, phase: "idle", showWeather: true,
				weather:  home.Weather{Condition: cond, Temp: "72°"},
				forecast: days, sky: fx,
			})
			return append([]byte(nil), img.Pix...)
		}

		a, a2, b := drawAt(t0, fxCloudy), drawAt(t0, fxCloudy), drawAt(t1, fxCloudy)
		if !bytes.Equal(a, a2) {
			t.Errorf("%s: drifting cloud is not deterministic at the same time", cond)
		}
		if bytes.Equal(a, b) {
			t.Errorf("%s: big cloud did not drift between %v and %v", cond, t0, t1)
		}

		stillA, stillB := drawAt(t0, fxNone), drawAt(t1, fxNone)
		if !bytes.Equal(stillA, stillB) {
			t.Errorf("%s: weather page moved with sky off (fxNone)", cond)
		}
	}

	// Steady-state calm frames allocate nothing.
	img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	r := newRenderer(img)
	bolt := image.Rect(r.w/2-r.s(80), r.s(70), r.w/2-r.s(10), r.s(400))
	for _, tc := range []struct {
		cond string
		fx   skyFx
	}{
		{"cloudy", fxCloudy},
		{"partlycloudy", fxCloudy},
		{"sunny", fxClear},
		{"clear-night", fxClearNight},
	} {
		sc := scene{
			now: t0, phase: "idle", showWeather: true,
			weather:  home.Weather{Condition: tc.cond, Temp: "72°"},
			forecast: days, sky: tc.fx,
		}
		// Prime the kept page once.
		r.weatherPageKept(sc)
		r.sky(sc.sky, sc.now, r.dst.Rect, bolt)
		step := 0
		allocs := testing.AllocsPerRun(10, func() {
			step++
			sc.now = t0.Add(time.Duration(step) * calmFxFrame)
			r.weatherPageKept(sc)
			r.sky(sc.sky, sc.now, r.dst.Rect, bolt)
		})
		if allocs != 0 {
			t.Errorf("%s cached calm frame allocated %.1f times, want 0", tc.cond, allocs)
		}
	}
}

// On partly cloudy skies, the drifting cloud hides the faded sun or moon where it passes in front
// rather than letting it show through, matching the still weather icon when drift is zero.
func TestWeatherPagePartlyCloudyHidesSunBehindCloud(t *testing.T) {
	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.UTC).Truncate(90 * time.Second)
	days := sampleForecast(at)
	for _, cond := range []string{"partlycloudy", home.PartlyCloudyNight} {
		render := func(fx skyFx) *image.RGBA {
			img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
			r := newRenderer(img)
			r.draw(scene{
				now: at, phase: "idle", showWeather: true,
				weather:  home.Weather{Condition: cond, Temp: "72°"},
				forecast: days, sky: fx, sunPlaced: true,
			})
			return img
		}
		still, drift := render(fxNone), render(fxCloudy)
		maxDiff := 0
		for i := range still.Pix {
			d := int(still.Pix[i]) - int(drift.Pix[i])
			if d < 0 {
				d = -d
			}
			if d > maxDiff {
				maxDiff = d
			}
		}
		if maxDiff > 2 {
			t.Errorf("%s at zero drift: max channel diff vs still icon = %d, want <= 2", cond, maxDiff)
		}
	}
}

// Closing the weather page releases its kept calm buffers, and reopening within the same minute
// redraws cleanly.
func TestWeatherPageDropsCalmBuffersOnClose(t *testing.T) {
	t0 := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	days := sampleForecast(t0)
	img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	r := newRenderer(img)
	cloudy := scene{
		now: t0, phase: "idle", showWeather: true,
		weather:  home.Weather{Condition: "partlycloudy", Temp: "72°"},
		forecast: days, sky: fxCloudy,
	}
	r.draw(cloudy)
	first := append([]byte(nil), img.Pix...)
	if r.weatherKept == nil || r.weatherBg == nil || r.weatherSky == nil || r.weatherTrans == nil || r.weatherCloud == nil {
		t.Fatal("expected weather calm buffers to be populated while cloudy weather page is up")
	}

	r.draw(scene{now: t0, phase: "idle", showWeather: false})
	if r.weatherKept != nil || r.weatherBg != nil || r.weatherSky != nil || r.weatherTrans != nil || r.weatherCloud != nil {
		t.Fatal("weather calm buffers were not released after weather page closed")
	}

	r.draw(cloudy)
	if !bytes.Equal(first, img.Pix) {
		t.Error("reopening cloudy weather page in the same minute did not redraw identically")
	}
}

// forecastDaysEqual compares HasHigh, HasLow and Night alongside the temperatures and condition.
func TestForecastDaysEqualChecksFlags(t *testing.T) {
	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	base := []hass.Day{{When: at, Condition: "sunny", High: 72, Low: 58, Rain: 10, HasHigh: true, HasLow: true}}
	if !forecastDaysEqual(base, append([]hass.Day(nil), base...)) {
		t.Fatal("identical forecast slices reported unequal")
	}
	for _, tc := range []struct {
		name string
		edit func(*hass.Day)
	}{
		{"HasHigh", func(d *hass.Day) { d.HasHigh = false }},
		{"HasLow", func(d *hass.Day) { d.HasLow = false }},
		{"Night", func(d *hass.Day) { d.Night = true }},
	} {
		other := append([]hass.Day(nil), base...)
		tc.edit(&other[0])
		if forecastDaysEqual(base, other) {
			t.Errorf("forecastDaysEqual ignored %s change", tc.name)
		}
	}
}

// Around sunrise and sunset the weather page takes a warm sky tint when weather animation is on,
// and stays untinted at midday or when weather animation is off.
func TestWeatherPageSunriseTintAndSwitchOff(t *testing.T) {
	day := func(h, m int) time.Time {
		return time.Date(2026, 10, 4, h, m, 0, 0, time.Local)
	}
	rise, set := day(6, 30), day(19, 30)
	days := sampleForecast(rise)

	topPixel := func(at time.Time, fx skyFx, sunOK, placed bool) (rCh, bCh uint8) {
		img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
		r := newRenderer(img)
		r.draw(scene{
			now: at, phase: "idle", showWeather: true,
			weather:  home.Weather{Condition: "sunny", Temp: "62°"},
			forecast: days, sky: fx, sunRise: rise, sunSet: set, sunOK: sunOK, sunPlaced: placed,
		})
		c := img.RGBAAt(show8Wide/2+80, 8)
		return c.R, c.B
	}

	dawnR, dawnB := topPixel(rise, fxClear, true, true)
	noonR, noonB := topPixel(day(13, 0), fxClear, true, true)
	offR, offB := topPixel(rise, fxNone, true, true)
	offNoonR, offNoonB := topPixel(day(13, 0), fxNone, true, true)
	polarR, polarB := topPixel(day(6, 45), fxClear, false, true)

	if dawnR <= noonR || dawnR <= dawnB {
		t.Errorf("sunrise top pixel (%d, _, %d) not warmer than midday R=%d", dawnR, dawnB, noonR)
	}
	if offR != offNoonR || offB != offNoonB {
		t.Errorf("sunrise tint applied with fxNone: rise=(%d,%d) midday=(%d,%d)", offR, offB, offNoonR, offNoonB)
	}
	if polarR != noonR || polarB != noonB {
		t.Errorf("sunrise tint applied during polar day/night: polar=(%d,%d) midday=(%d,%d)", polarR, polarB, noonR, noonB)
	}
}

// When Home Assistant reports temperature with no condition (for example NWS setting state to
// "unknown", #1039), the clock and weather page still render the temperature without drawing a
// stray icon or "unknown" text.
func TestWeatherEmptyConditionRendersWithoutIcon(t *testing.T) {
	// weatherIcon must leave the canvas untouched for empty, unknown, and unavailable conditions.
	iconImg := image.NewRGBA(image.Rect(0, 0, 120, 120))
	blank := append([]byte(nil), iconImg.Pix...)
	ir := newRenderer(iconImg)
	for _, cond := range []string{"", "unknown", "unavailable"} {
		ir.weatherIcon(cond, 60, 60, 48)
		if !bytes.Equal(iconImg.Pix, blank) {
			t.Errorf("weatherIcon(%q) painted pixels on a blank canvas", cond)
		}
	}
	ir.weatherIcon("cloudy", 60, 60, 48)
	if bytes.Equal(iconImg.Pix, blank) {
		t.Error("weatherIcon(\"cloudy\") painted nothing")
	}

	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	drawClock := func(w home.Weather) ([]byte, image.Rectangle) {
		img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
		r := newRenderer(img)
		r.draw(scene{now: at, phase: "idle", weather: w, style: styleFacts{chosen: true}})
		return img.Pix, r.weatherAt
	}

	nonePix, noneAt := drawClock(home.Weather{})
	tempOnlyPix, tempOnlyAt := drawClock(home.Weather{Temp: "72°"})
	unknownPix, unknownAt := drawClock(home.Weather{Condition: "unknown", Temp: "72°"})
	cloudyPix, cloudyAt := drawClock(home.Weather{Condition: "cloudy", Temp: "72°"})
	unknownOnlyPix, unknownOnlyAt := drawClock(home.Weather{Condition: "unknown"})

	if !noneAt.Empty() {
		t.Errorf("empty weather set tap rect %v", noneAt)
	}
	if tempOnlyAt.Empty() {
		t.Fatal("temperature with empty condition did not draw a weather tap rect")
	}
	if bytes.Equal(tempOnlyPix, nonePix) {
		t.Error("temperature with empty condition drew nothing on the clock face")
	}
	if !bytes.Equal(tempOnlyPix, unknownPix) || tempOnlyAt != unknownAt {
		t.Errorf("unknown condition rendered differently from empty condition (tap %v vs %v)", unknownAt, tempOnlyAt)
	}
	if bytes.Equal(tempOnlyPix, cloudyPix) || tempOnlyAt.Dx() >= cloudyAt.Dx() {
		t.Errorf("empty condition appears to have reserved icon/text width (%v vs cloudy %v)", tempOnlyAt, cloudyAt)
	}
	if !bytes.Equal(unknownOnlyPix, nonePix) || !unknownOnlyAt.Empty() {
		t.Errorf("unknown condition without temperature drew or set tap rect %v", unknownOnlyAt)
	}

	drawPage := func(w home.Weather) []byte {
		img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
		r := newRenderer(img)
		r.draw(scene{now: at, phase: "idle", showWeather: true, weather: w})
		return img.Pix
	}
	emptyPage := drawPage(home.Weather{})
	tempOnlyPage := drawPage(home.Weather{Temp: "72°"})
	unknownPage := drawPage(home.Weather{Condition: "unknown", Temp: "72°"})
	cloudyPage := drawPage(home.Weather{Condition: "cloudy", Temp: "72°"})

	if bytes.Equal(tempOnlyPage, emptyPage) {
		t.Error("weather page with temperature and empty condition drew nothing")
	}
	if !bytes.Equal(tempOnlyPage, unknownPage) {
		t.Error("weather page rendered unknown condition differently from empty condition")
	}
	if bytes.Equal(tempOnlyPage, cloudyPage) {
		t.Error("weather page with empty condition matched cloudy icon rendering")
	}
}
