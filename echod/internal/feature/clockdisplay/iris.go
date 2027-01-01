//go:build iris

package clockdisplay

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/ambient"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/segclock"
)

// irisLux reads the STK3311 through hardware/ambient: the kernel's own reading of it is always 0.
func irisLux() func() (float64, bool) {
	return func() (float64, bool) {
		lux, _, ok := ambient.Get().Current()
		return lux, ok
	}
}

// irisWeather fills the Iris-only Face fields from the current weather and time.
func irisWeather(f *segclock.Face, now time.Time, clock24 bool) {
	f.WeatherIcon = -1
	f.WeatherIcon2 = -1
	f.Weekday = int(now.Weekday())

	if !clock24 {
		if now.Hour() >= 12 {
			f.PM = 1
		} else {
			f.PM = 0
		}
	}

	w := home.Get().Weather()
	if w.Temp == "" && w.Condition == "" {
		return
	}
	h := config.Get().Home
	unit, _ := hastate.Get().Value(h.WeatherEntity(), "temperature_unit")
	if t, celsius, ok := irisTemp(w.Temp, unit, h); ok {
		f.Negative = t < 0
		t = max(t, -t)
		f.Hundred = t >= 100
		f.Temperature = strconv.Itoa(t % 100)
		if f.Hundred && t%100 < 10 {
			f.Temperature = "0" + f.Temperature
		}
		f.Celsius = celsius
	}

	f.Humidity = irisHumidity(w.Humidity)

	f.WeatherIcon, f.WeatherIcon2 = segclock.WeatherIconsFor(w.Condition)
	f.Thunder = segclock.IsThunder(w.Condition)
	f.Rain = segclock.IsRain(w.Condition)
}

// irisHumidity is a humidity as home gives it ("64%") in the two digits there are: 99 for 100%.
func irisHumidity(h string) string {
	h = strings.TrimSuffix(h, "%")
	if len(h) > 2 {
		return "99"
	}
	return h
}

// irisTemp is a temperature as home gives it ("-3.6°") in whole degrees, and whether they are Celsius. It is
// in unit, Home Assistant's, or without one, the device's own weather, in the unit chosen here. A unit
// chosen here is kept to; with none chosen, Home Assistant's is shown, not the °F that Home.Fahrenheit
// takes for a device that has not been told its country.
func irisTemp(temp, unit string, h config.Home) (degrees int, celsius, ok bool) {
	v, err := strconv.ParseFloat(strings.TrimSuffix(temp, "°"), 64)
	if err != nil {
		return 0, false, false
	}
	celsius = !h.Fahrenheit()
	if unit != "" {
		is := unit != "°F"
		if h.Units == "" {
			celsius = is
		}
		switch {
		case is && !celsius:
			v = v*9/5 + 32
		case !is && celsius:
			v = (v - 32) * 5 / 9
		}
	}
	return int(math.Round(v)), celsius, true
}
