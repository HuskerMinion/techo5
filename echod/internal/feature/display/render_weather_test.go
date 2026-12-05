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

	// Steady-state cached calm frames allocate (almost) nothing.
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
		// At most one: a frame may format one string of its own (the previews' catalog run does), but
		// nothing per pixel or per cloud is made again.
		if allocs > 1 {
			t.Errorf("%s cached calm frame allocated %.1f times, want at most 1", tc.cond, allocs)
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

	topPixel := func(at time.Time, fx skyFx) (rCh, bCh uint8) {
		img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
		r := newRenderer(img)
		r.draw(scene{
			now: at, phase: "idle", showWeather: true,
			weather:  home.Weather{Condition: "sunny", Temp: "62°"},
			forecast: days, sky: fx, sunRise: rise, sunSet: set, sunOK: true,
		})
		c := img.RGBAAt(show8Wide/2+80, 8)
		return c.R, c.B
	}

	dawnR, dawnB := topPixel(rise, fxClear)
	noonR, _ := topPixel(day(13, 0), fxClear)
	offR, offB := topPixel(rise, fxNone)
	offNoonR, offNoonB := topPixel(day(13, 0), fxNone)

	if dawnR <= noonR || dawnR <= dawnB {
		t.Errorf("sunrise top pixel (%d, _, %d) not warmer than midday R=%d", dawnR, dawnB, noonR)
	}
	if offR != offNoonR || offB != offNoonB {
		t.Errorf("sunrise tint applied with fxNone: rise=(%d,%d) midday=(%d,%d)", offR, offB, offNoonR, offNoonB)
	}
}
