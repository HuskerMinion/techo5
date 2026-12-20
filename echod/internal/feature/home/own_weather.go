package home

import (
	"context"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/openmeteo"
)

// The device's own weather, for a device with no Home Assistant: Open-Meteo at the place kept on the
// device (config.Home.Place). Home Assistant's weather entity wins whenever it has something to say, so
// a device that has one never sees this.

// ownDays is how many days the forecast covers: the page shows five.
const ownDays = 6

// ownStale is how old the device's own reading may be before it is not shown: a device that has lost
// its network should not go on showing the morning's sunshine at night.
const ownStale = 3 * time.Hour

func (f *Feature) refreshOwnWeather() {
	h := config.Get().Home
	if !h.Place.Set() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	now, days, err := openmeteo.Forecast(ctx, h.Place.Lat, h.Place.Lon, h.Fahrenheit(), ownDays)
	if err != nil {
		slog.Warn("home: the device's own weather", "err", err)
		return
	}
	out := make([]hass.Day, len(days))
	for i, d := range days {
		out[i] = hass.Day{When: d.When, Condition: d.Condition, High: d.High, Low: d.Low, HasHigh: true, HasLow: true, Rain: d.Rain}
	}
	hours := make([]hass.Day, len(now.Hours))
	for i, h := range now.Hours {
		hours[i] = hass.Day{When: h.When, Condition: h.Condition, High: h.Temp, HasHigh: true, Rain: h.Rain, Precip: h.Precip, HasPrecip: h.HasPrecip}
	}
	f.mu.Lock()
	f.own, f.ownAt = now, time.Now()
	f.forecast, f.hourly, f.fetched, f.fetchedOwn = out, hours, time.Now(), true
	f.ownF = h.Fahrenheit()
	f.mu.Unlock()
	f.Changed.Emit(struct{}{})
}

func (f *Feature) ownWeather() Weather {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ownAt.IsZero() || time.Since(f.ownAt) > ownStale || f.own.Condition == "" {
		return Weather{}
	}
	return Weather{Condition: f.own.Condition, Temp: tempText(f.own.Temp, config.Get().Home.Fahrenheit())}
}
