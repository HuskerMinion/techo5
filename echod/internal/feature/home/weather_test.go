package home

import (
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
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
