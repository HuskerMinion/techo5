package addonhost

import (
	"math"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Add-on weather ("weather1") on this device: what the device already keeps of the weather (home's
// forecast, from Home Assistant or, with none, the device's own), read only. Nothing is fetched, timed or
// written for it: the weather event follows home's Changed, which fires after each fetch, and the server
// holds it to one a minute and drops one the same as the last sent.

// startWeather has the add-ons granted weather.read told when home's forecast changes, once.
func (h *Host) startWeather() {
	home.Get().Changed.Listen(func(struct{}) {
		if !h.granted(addonapi.CapWeatherRead) {
			// Untold, so the weather last sent may be stale by the time one is granted: sent whatever it is.
			h.srv.ForgetWeather()
			return
		}
		// Not on home's goroutine: it must not block.
		safe.Go("add-on weather", func() { h.srv.WeatherChanged(h.dev.Weather()) })
	})
}

// Weather is the weather and forecast now (serve.WeatherReader).
func (d *device) Weather() addonapi.Weather {
	now := time.Now()
	f, ok := home.Get().ForecastNow(now)
	return weatherReport(f, ok)
}

var _ serve.WeatherReader = (*device)(nil)

// weatherReport is a forecast as the add-ons are told it: what is not known is left out, and a source
// that has none, or only a stale one, says only that it is not available. The place, the entity and any
// key are not in it.
func weatherReport(f home.Forecasted, ok bool) addonapi.Weather {
	if !ok {
		return addonapi.Weather{}
	}
	w := addonapi.Weather{Available: true, Units: addonapi.UnitsC, Source: f.Source}
	if f.Fahrenheit {
		w.Units = addonapi.UnitsF
	}
	if !f.Fetched.IsZero() {
		w.Updated = f.Fetched.Local().Format(time.RFC3339)
	}
	if f.Condition != "" || f.Temp != nil || f.Humidity != nil {
		w.Current = &addonapi.WeatherCurrent{Condition: f.Condition, Temperature: num(f.Temp), Humidity: num(f.Humidity)}
	}
	if t := f.Today; t != nil {
		today := addonapi.WeatherToday{RainChance: rainChance(t.Rain)}
		if t.HasHigh {
			today.High = ptr(t.High)
		}
		if t.HasLow {
			today.Low = ptr(t.Low)
		}
		if today != (addonapi.WeatherToday{}) {
			w.Today = &today
		}
	}
	for _, e := range f.Hours {
		w.Hours = append(w.Hours, weatherHour(e, f.PrecipUnit))
	}
	return w
}

func weatherHour(e hass.Day, unit string) addonapi.WeatherHour {
	h := addonapi.WeatherHour{Time: e.When.Local().Format(time.RFC3339), Condition: e.Condition, RainChance: rainChance(e.Rain)}
	if e.HasHigh {
		h.Temperature = ptr(e.High)
	}
	if e.HasPrecip && unit != "" && !math.IsNaN(e.Precip) && !math.IsInf(e.Precip, 0) {
		h.Precipitation = &addonapi.Precipitation{Amount: math.Round(e.Precip*100) / 100, Unit: unit}
	}
	return h
}

// rainChance is a chance of rain in percent, nil where the source gave none (-1) or something that is not one.
func rainChance(p int) *int {
	if p < 0 || p > 100 {
		return nil
	}
	return &p
}

// num is a reading rounded to a tenth, nil where it is not known.
func num(v *float64) *float64 {
	if v == nil {
		return nil
	}
	return ptr(*v)
}

func ptr(v float64) *float64 {
	r := math.Round(v*10) / 10
	return &r
}
