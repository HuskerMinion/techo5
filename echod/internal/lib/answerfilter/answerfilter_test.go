package answerfilter

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestWhatIsTold(t *testing.T) {
	class := func(c string) map[string]any { return map[string]any{"device_class": c} }
	for _, c := range []struct {
		id    string
		attrs map[string]any
		want  bool
	}{
		{"light.example", nil, true},
		{"lock.front_door", nil, true},
		{"climate.example", nil, true},
		{"sensor.hall_temperature", class("temperature"), true},
		{"binary_sensor.window", class("window"), true},

		// A sensor that says nothing of what it is, and what says whether somebody is there.
		{"sensor.example", nil, false},
		{"sensor.example", map[string]any{"device_class": 7}, false},
		{"sensor.example", class("timestamp"), false},
		{"binary_sensor.hall", class("motion"), false},
		{"binary_sensor.hall", class("occupancy"), false},
		{"binary_sensor.hall", class("presence"), false},
		{"binary_sensor.phone", class("connectivity"), false},

		// Never, whatever they say of themselves.
		{"camera.example", class("temperature"), false},
		{"person.example", nil, false},
		{"device_tracker.example", nil, false},
		{"zone.home", nil, false},
		{"calendar.example", nil, false},
		{"todo.example", nil, false},
		{"input_text.example", nil, false},
		{"assist_satellite.example", nil, false},
		{"weather.example", nil, false},
		{"something_new.example", nil, false},

		{"light", nil, false},
		{"light.", nil, false},
		{".example", nil, false},
		{"light.a.b", nil, false},
		{"Light.Example", nil, false},
		{"light.ex ample", nil, false},
		{"light." + strings.Repeat("a", 300), nil, false},
	} {
		if got := Allowed(c.id, c.attrs); got != c.want {
			t.Errorf("%s %v: told %v, want %v", c.id, c.attrs, got, c.want)
		}
	}
}

func TestOnlyTheListedAttributesAreTold(t *testing.T) {
	got := Attrs("media_player.example", map[string]any{
		"friendly_name": "Example", "volume_level": 0.4, "media_title": "A song", "entity_picture": "/api/x?token=1", "access_token": "x",
	})
	if want := map[string]any{"friendly_name": "Example", "volume_level": 0.4}; !reflect.DeepEqual(got, want) {
		t.Errorf("media player: %v", got)
	}
	got = Attrs("lock.example", map[string]any{"friendly_name": "Door", "changed_by": "Somebody", "code_format": "number"})
	if want := map[string]any{"friendly_name": "Door"}; !reflect.DeepEqual(got, want) {
		t.Errorf("lock: %v", got)
	}
	got = Attrs("climate.example", map[string]any{"hvac_modes": []any{"off", "heat"}, "temperature": math.NaN(),
		"min_temp": map[string]any{"x": 1}, "friendly_name": strings.Repeat("ä", 500)})
	if want := map[string]any{"hvac_modes": []string{"off", "heat"}, "friendly_name": strings.Repeat("ä", maxText)}; !reflect.DeepEqual(got, want) {
		t.Errorf("climate: %v", got)
	}
}
