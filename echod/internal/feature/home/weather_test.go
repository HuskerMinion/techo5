package home

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/openmeteo"
)

func TestWeatherOptions(t *testing.T) {
	h := config.Home{Weather: "weather.station", WeatherSources: []string{"weather.forecast_home", "weather.other", "weather.station"}}
	want := []string{weatherNone, config.DefaultWeather, "weather.station", "weather.other"}
	if got := weatherOptions(h); !slices.Equal(got, want) {
		t.Errorf("options = %v, want %v", got, want)
	}
	if got := weatherOptions(config.Home{}); !slices.Equal(got, []string{weatherNone, config.DefaultWeather}) {
		t.Errorf("a new device offers %v", got)
	}
	if chosenOption(config.Home{Weather: config.WeatherOff}) != weatherNone || optionEntity(weatherNone) != "" {
		t.Error("none does not round-trip")
	}
	if chosenOption(config.Home{}) != config.DefaultWeather {
		t.Error("a new device does not show Home Assistant's forecast")
	}
	// A Home Assistant without its own forecast: not offered, and the first listed shows instead.
	none := config.Home{WeatherSources: []string{"weather.a", "weather.b"}}
	if got := weatherOptions(none); !slices.Equal(got, []string{weatherNone, "weather.a", "weather.b"}) {
		t.Errorf("without its own forecast: options = %v", got)
	}
	if chosenOption(none) != "weather.a" {
		t.Errorf("without its own forecast: shows %q", chosenOption(none))
	}
	// An entity chosen by the action is offered even before Home Assistant lists it.
	if got := weatherOptions(config.Home{Weather: "weather.a"}); !slices.Contains(got, "weather.a") {
		t.Errorf("the chosen entity is not offered: %v", got)
	}
}

// Home Assistant's list in another order is the same list: the settings are not written again for it.
func TestWeatherSourceIDsIgnoreOrder(t *testing.T) {
	a := sourceIDs([]hass.Entity{{ID: "weather.home"}, {ID: "weather.dwd"}, {ID: "weather.backyard"}})
	b := sourceIDs([]hass.Entity{{ID: "weather.dwd"}, {ID: "weather.backyard"}, {ID: "weather.home"}})
	if !slices.Equal(a, b) {
		t.Errorf("one list in two orders is %v and %v", a, b)
	}
	if want := []string{"weather.backyard", "weather.dwd", "weather.home"}; !slices.Equal(a, want) {
		t.Errorf("ids %v, want %v", a, want)
	}
}

// When Home Assistant reports a weather entity whose state is "unknown" (for example NWS between
// observations, #1039) while still providing a usable temperature attribute, Weather keeps Home
// Assistant's temperature and humidity with an empty condition and prefers it over ownWeather.
// "unknown" without a usable temperature and "unavailable" keep the existing ownWeather fallback.
func TestWeatherUnknownCondition(t *testing.T) {
	restore := config.UseWithRestore(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(restore)
	if err := config.Set().Home().Units(config.UnitsF); err != nil {
		t.Fatal(err)
	}

	feed := func(entity, attr, val string) {
		t.Helper()
		if err := hastate.Get().Handle(context.Background(), nil, &api.HomeAssistantStateResponse{
			EntityId:  entity,
			Attribute: attr,
			State:     val,
		}); err != nil {
			t.Fatal(err)
		}
	}
	useEntity := func(entity string) {
		t.Helper()
		if err := config.Set().Home().Weather(entity); err != nil {
			t.Fatal(err)
		}
	}

	withOwn := &Feature{
		own:   openmeteo.Now{Condition: "rainy", Temp: 68},
		ownAt: time.Now(),
	}
	noOwn := &Feature{}
	ownWant := Weather{Condition: "rainy", Temp: "68°"}

	t.Run("unknown with temperature keeps HA values and prefers HA over ownWeather", func(t *testing.T) {
		entity := "weather.test_1039_unknown_temp"
		useEntity(entity)
		feed(entity, "", "unknown")
		feed(entity, "temperature", "72")
		feed(entity, "temperature_unit", "°F")
		feed(entity, "humidity", "64")

		want := Weather{Condition: "", Temp: "72°", Humidity: "64%"}
		if got := withOwn.Weather(); got != want {
			t.Errorf("withOwn.Weather() = %+v, want %+v", got, want)
		}
		if got := noOwn.Weather(); got != want {
			t.Errorf("noOwn.Weather() = %+v, want %+v", got, want)
		}
	})

	t.Run("unknown with Celsius temperature ignores unknown humidity", func(t *testing.T) {
		entity := "weather.test_1039_unknown_celsius"
		useEntity(entity)
		feed(entity, "", "unknown")
		feed(entity, "temperature", "21.4")
		feed(entity, "temperature_unit", "°C")
		feed(entity, "humidity", "unknown")

		want := Weather{Condition: "", Temp: "21.4°", Humidity: ""}
		if got := withOwn.Weather(); got != want {
			t.Errorf("withOwn.Weather() = %+v, want %+v", got, want)
		}
	})

	t.Run("unknown without temperature falls back to ownWeather", func(t *testing.T) {
		entity := "weather.test_1039_unknown_notemp"
		useEntity(entity)
		feed(entity, "", "unknown")

		if got := withOwn.Weather(); got != ownWant {
			t.Errorf("withOwn.Weather() = %+v, want %+v", got, ownWant)
		}
		if got := noOwn.Weather(); got != (Weather{}) {
			t.Errorf("noOwn.Weather() = %+v, want empty", got)
		}
	})

	t.Run("unknown with unusable temperature attribute falls back to ownWeather", func(t *testing.T) {
		for i, bad := range []string{"", "None", "unknown", "unavailable", "NaN", "null", "n/a", "Inf"} {
			entity := "weather.test_1039_unknown_bad_" + strconv.Itoa(i)
			useEntity(entity)
			feed(entity, "", "unknown")
			feed(entity, "temperature", bad)
			feed(entity, "temperature_unit", "°F")

			if got := withOwn.Weather(); got != ownWant {
				t.Errorf("temperature=%q: withOwn.Weather() = %+v, want %+v", bad, got, ownWant)
			}
			if got := noOwn.Weather(); got != (Weather{}) {
				t.Errorf("temperature=%q: noOwn.Weather() = %+v, want empty", bad, got)
			}
		}
	})

	t.Run("unavailable falls back even when temperature attribute is present", func(t *testing.T) {
		entity := "weather.test_1039_unavailable"
		useEntity(entity)
		feed(entity, "", "unavailable")
		feed(entity, "temperature", "72")
		feed(entity, "temperature_unit", "°F")
		feed(entity, "humidity", "64")

		if got := withOwn.Weather(); got != ownWant {
			t.Errorf("withOwn.Weather() = %+v, want %+v", got, ownWant)
		}
		if got := noOwn.Weather(); got != (Weather{}) {
			t.Errorf("noOwn.Weather() = %+v, want empty", got)
		}
	})

	t.Run("known condition keeps HA values", func(t *testing.T) {
		entity := "weather.test_1039_cloudy"
		useEntity(entity)
		feed(entity, "", "cloudy")
		feed(entity, "temperature", "72")
		feed(entity, "temperature_unit", "°F")
		feed(entity, "humidity", "64")

		want := Weather{Condition: "cloudy", Temp: "72°", Humidity: "64%"}
		if got := withOwn.Weather(); got != want {
			t.Errorf("withOwn.Weather() = %+v, want %+v", got, want)
		}
	})
}

// A reading with a temperature but no condition gets no sky: the forecast stands in for the sky only
// when there is no reading at all (#1039 review: an unknown observation at 72° with a rainy day
// forecast brought the rain art back).
func TestSkyNowForecastOnlyWithoutAReading(t *testing.T) {
	f := &Feature{}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	days := []hass.Day{{Condition: "rainy"}}
	if got := f.SkyNow(Weather{Temp: "72°"}, days, now); got != "" {
		t.Errorf("a reading with a temperature and no condition got the sky %q, want none", got)
	}
	if got := f.SkyNow(Weather{}, days, now); got == "" {
		t.Errorf("no reading at all: the forecast did not stand in")
	}
	if got := f.SkyNow(Weather{Condition: "sunny", Temp: "72°"}, days, now); got == "" || got == "rainy" {
		t.Errorf("a reading's own condition was replaced: %q", got)
	}
}
