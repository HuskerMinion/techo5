package home

import (
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/openmeteo"
)

// What the device knows of the weather, for a reader that is not a screen (the add-on API's weather.get):
// the forecast as last fetched, from Home Assistant's weather entity or, with no Home Assistant, the
// device's own (own_weather.go). Nothing here fetches or writes anything.

// The sources a Forecasted is from.
const (
	SourceHomeAssistant = "home_assistant"
	SourceDevice        = "device"
)

// HoursKept is how many of the next hours a Forecasted lists.
const HoursKept = 3

// Forecasted is the weather and forecast as last fetched, in the unit of its source.
type Forecasted struct {
	Source     string // SourceHomeAssistant or SourceDevice
	Fahrenheit bool   // the temperatures are in Fahrenheit, else Celsius
	PrecipUnit string // the unit of an hour's Precip: "mm", "in", or empty when the source did not say
	Fetched    time.Time

	Condition string   // now; empty when not known
	Temp      *float64 // now
	Humidity  *float64 // percent, now

	Today *hass.Day  // today's entry of the daily forecast, nil when there is none
	Hours []hass.Day // the next HoursKept entries after now of the hourly forecast
}

// ForecastNow is the forecast as last fetched, at now. ok is false when there is none or it is older than
// ownStale: a device that has lost its network does not go on telling the morning's forecast.
func (f *Feature) ForecastNow(now time.Time) (out Forecasted, ok bool) {
	if config.Get().Home.WeatherEntity() == "" {
		return Forecasted{}, false
	}
	f.mu.Lock()
	fetched, own, ownF := f.fetched, f.fetchedOwn, f.ownF
	days := append([]hass.Day(nil), f.forecast...)
	hours := append([]hass.Day(nil), f.hourly...)
	ownNow := f.own
	f.mu.Unlock()
	if fetched.IsZero() || now.Sub(fetched) > ownStale {
		return Forecasted{}, false
	}
	h := config.Get().Home
	out = Forecasted{Source: SourceHomeAssistant, Fetched: fetched}
	if own {
		out.Source = SourceDevice
		out.Fahrenheit = ownF
		out.PrecipUnit = openmeteo.PrecipUnit(out.Fahrenheit)
		if ownNow.Condition != "" {
			out.Condition = f.SkyAt(ownNow.Condition, now)
		}
		t := ownNow.Temp
		out.Temp = &t
		if ownNow.HasHumid {
			v := ownNow.Humidity
			out.Humidity = &v
		}
	} else {
		entity := h.WeatherEntity()
		t := hastate.Get()
		unit, _ := t.Value(entity, "temperature_unit")
		out.Fahrenheit = unit == "°F" || (unit == "" && h.Fahrenheit())
		switch p, _ := t.Value(entity, "precipitation_unit"); strings.TrimSpace(p) {
		case "mm", "in", "cm":
			out.PrecipUnit = strings.TrimSpace(p)
		}
		if state := t.State(entity); state != "" && state != "unavailable" && state != "unknown" {
			out.Condition = f.SkyAt(state, now)
		}
		if v, ok := t.Value(entity, "temperature"); ok {
			if n, isNum := number(v); isNum {
				out.Temp = &n
			}
		}
		if v, ok := t.Value(entity, "humidity"); ok {
			if n, isNum := number(v); isNum {
				out.Humidity = &n
			}
		}
	}
	y, m, d := now.Date()
	for i := range days {
		dy, dm, dd := days[i].When.In(now.Location()).Date()
		if dy == y && dm == m && dd == d {
			day := days[i]
			out.Today = &day
			break
		}
	}
	for _, e := range hours {
		if e.When.After(now) {
			out.Hours = append(out.Hours, e)
			if len(out.Hours) == HoursKept {
				break
			}
		}
	}
	return out, true
}
