package home

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/openmeteo"
)

func TestForecastNow(t *testing.T) {
	restore := config.UseWithRestore(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(restore)
	if err := config.Set().Home().Units(config.UnitsF); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 14, 20, 0, 0, time.Local)
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, time.Local)
	hours := []hass.Day{}
	for i := 12; i < 24; i++ {
		hours = append(hours, hass.Day{When: day.Add(time.Duration(i) * time.Hour), High: float64(i), HasHigh: true, Rain: -1})
	}
	days := []hass.Day{{When: day.AddDate(0, 0, -1), High: 1, HasHigh: true}, {When: day, High: 70, Low: 50, HasHigh: true, HasLow: true, Rain: 20}}

	t.Run("none fetched", func(t *testing.T) {
		if _, ok := (&Feature{}).ForecastNow(now); ok {
			t.Error("a forecast with nothing fetched")
		}
	})
	t.Run("the device's own", func(t *testing.T) {
		f := &Feature{forecast: days, hourly: hours, fetched: now.Add(-time.Hour), fetchedOwn: true, ownF: true,
			own: openmeteo.Now{Condition: "rainy", Temp: 61.2, Humidity: 80, HasHumid: true}}
		got, ok := f.ForecastNow(now)
		if !ok || got.Source != SourceDevice || !got.Fahrenheit || got.PrecipUnit != "in" || got.Condition != "rainy" ||
			got.Temp == nil || *got.Temp != 61.2 || got.Humidity == nil || *got.Humidity != 80 {
			t.Fatalf("got %+v", got)
		}
		if got.Today == nil || got.Today.High != 70 {
			t.Errorf("today = %+v", got.Today)
		}
		if len(got.Hours) != HoursKept || got.Hours[0].High != 15 || got.Hours[2].High != 17 {
			t.Errorf("hours = %+v", got.Hours)
		}
	})
	t.Run("stale", func(t *testing.T) {
		f := &Feature{forecast: days, hourly: hours, fetched: now.Add(-ownStale - time.Minute), fetchedOwn: true}
		if _, ok := f.ForecastNow(now); ok {
			t.Error("a forecast older than three hours")
		}
	})
	t.Run("Home Assistant's", func(t *testing.T) {
		entity := "weather.test_973"
		if err := config.Set().Home().Weather(entity); err != nil {
			t.Fatal(err)
		}
		feed := func(attr, val string) {
			t.Helper()
			if err := hastate.Get().Handle(context.Background(), nil, &api.HomeAssistantStateResponse{EntityId: entity, Attribute: attr, State: val}); err != nil {
				t.Fatal(err)
			}
		}
		feed("", "partlycloudy")
		feed("temperature", "21.5")
		feed("temperature_unit", "°C")
		feed("precipitation_unit", "mm")
		f := &Feature{forecast: days, hourly: hours, fetched: now.Add(-time.Minute),
			own: openmeteo.Now{Condition: "snowy", Temp: 5}}
		got, ok := f.ForecastNow(now)
		if !ok || got.Source != SourceHomeAssistant || got.Fahrenheit || got.PrecipUnit != "mm" || got.Temp == nil || *got.Temp != 21.5 || got.Humidity != nil {
			t.Fatalf("got %+v", got)
		}
		if got.Condition == "snowy" || got.Condition == "" {
			t.Errorf("condition %q", got.Condition)
		}
	})
	t.Run("weather off", func(t *testing.T) {
		if err := config.Set().Home().Weather(config.WeatherOff); err != nil {
			t.Fatal(err)
		}
		f := &Feature{forecast: days, fetched: now}
		if _, ok := f.ForecastNow(now); ok {
			t.Error("a forecast with weather off")
		}
	})
}
