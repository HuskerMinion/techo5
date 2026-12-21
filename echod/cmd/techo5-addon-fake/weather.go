package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Add-on weather (weather1) on the fake: a plausible forecast, in the fake device's units, answered to
// weather.get and told (serve's WeatherChanged) when the keyboard changes it. The keyboard's "weather off"
// is a device with no forecast.

// fakeWeather is the fake's weather now: Fahrenheit, from the device's own provider, a few hours around
// the time of the day it is.
func (d *fake) fakeWeather(temp float64, off bool, units string, now time.Time) addonapi.Weather {
	if off {
		return addonapi.Weather{}
	}
	hi, lo, humidity, rain := 72.0, 54.0, 61.0, 20
	hour := func(n int, t float64, cond string, chance int, amount float64) addonapi.WeatherHour {
		c, a := chance, amount
		w := addonapi.WeatherHour{Time: now.Truncate(time.Hour).Add(time.Duration(n) * time.Hour).Format(time.RFC3339),
			Temperature: &t, Condition: cond, RainChance: &c}
		if a > 0 {
			w.Precipitation = &addonapi.Precipitation{Amount: a, Unit: "in"}
		}
		return w
	}
	return addonapi.Weather{Available: true, Units: units, Updated: now.Add(-10 * time.Minute).Format(time.RFC3339),
		Source:  addonapi.WeatherDevice,
		Current: &addonapi.WeatherCurrent{Condition: "partlycloudy", Temperature: &temp, Humidity: &humidity},
		Today:   &addonapi.WeatherToday{High: &hi, Low: &lo, RainChance: &rain},
		Hours:   []addonapi.WeatherHour{hour(1, temp+1, "partlycloudy", 10, 0), hour(2, temp+2, "cloudy", 40, 0), hour(3, temp+1, "rainy", 70, 0.05)}}
}

// Weather is the fake device's weather (serve.WeatherReader).
func (d *fake) Weather() addonapi.Weather {
	d.mu.Lock()
	temp, off, units := d.weatherTemp, d.weatherOff, d.locale.Units // the locale command changes it under d.mu
	d.mu.Unlock()
	return d.fakeWeather(temp, off, units, time.Now())
}

var _ serve.WeatherReader = (*fake)(nil)

// weatherKeys is the keyboard's weather command: a new temperature now, or off.
func (d *fake) weatherKeys(rest string) {
	arg := strings.TrimSpace(rest)
	d.mu.Lock()
	switch {
	case arg == "off":
		d.weatherOff = true
	case arg == "":
		d.weatherOff = false
	default:
		t, err := strconv.ParseFloat(arg, 64)
		if err != nil {
			d.mu.Unlock()
			d.say("weather takes a temperature or off: weather 64")
			return
		}
		d.weatherOff, d.weatherTemp = false, t
	}
	d.mu.Unlock()
	d.say("the weather changed: %s", map[bool]string{true: "no forecast", false: "a new forecast"}[arg == "off"])
	d.srv.WeatherChanged(d.Weather())
}
