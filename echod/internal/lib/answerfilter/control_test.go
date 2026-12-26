package answerfilter

import (
	"fmt"
	"testing"
)

func TestWhatMayBeDone(t *testing.T) {
	type m = map[string]any
	stat := m{"min_temp": 7.0, "max_temp": 30.0, "hvac_modes": []any{"off", "heat"}}
	for _, c := range []struct {
		id, action  string
		data, attrs m
		want        string // "" is refused
	}{
		{"light.a", "turn_on", nil, nil, "map[]"},
		{"light.a", "turn_on", m{"brightness_pct": 40.4}, nil, "map[brightness_pct:40]"},
		{"switch.a", "turn_off", nil, nil, "map[]"},
		{"cover.a", "open_cover", nil, m{"device_class": "shutter"}, "map[]"},
		{"cover.a", "set_cover_position", m{"position": 30.0}, m{"device_class": "blind"}, "map[position:30]"},
		{"cover.a", "open_cover", nil, m{"device_class": "awning"}, "map[]"},
		{"cover.a", "open_cover", nil, m{"device_class": "blind"}, "map[]"},
		{"cover.a", "open_cover", nil, m{"device_class": "curtain"}, "map[]"},
		{"cover.a", "open_cover", nil, m{"device_class": "shade"}, "map[]"},
		{"cover.a", "open_cover", nil, m{"device_class": "damper"}, "map[]"},
		{"cover.a", "close_cover", nil, m{"device_class": "garage"}, "map[]"},
		// A cover that does not say it is harmless.
		{"cover.a", "close_cover", nil, nil, "map[]"},
		{"cover.a", "stop_cover", nil, m{"device_class": "new_kind"}, "map[]"},
		{"cover.a", "open_cover", nil, nil, ""},
		{"cover.a", "set_cover_position", m{"position": 30.0}, nil, ""},
		{"cover.a", "open_cover", nil, m{"device_class": ""}, ""},
		{"cover.a", "open_cover", nil, m{"device_class": "new_kind"}, ""},
		{"cover.a", "set_cover_position", m{"position": 30.0}, m{"device_class": "new_kind"}, ""},
		{"cover.a", "open_cover", nil, m{"device_class": 7}, ""},
		// A group of another kind: its members were not in the answer.
		{"light.a", "turn_on", nil, m{"entity_id": []any{"light.b"}}, ""},
		{"light.a", "turn_off", nil, m{"entity_id": []any{"light.b"}}, ""},
		{"switch.a", "turn_on", nil, m{"entity_id": []any{"switch.b"}}, ""},
		{"fan.a", "turn_on", nil, m{"entity_id": []any{"fan.b"}}, ""},
		{"media_player.a", "media_play", nil, m{"entity_id": []any{"media_player.b"}}, ""},
		{"input_boolean.a", "turn_on", nil, m{"entity_id": []any{"input_boolean.b"}}, ""},
		{"humidifier.a", "turn_on", nil, m{"entity_id": []any{"humidifier.b"}}, ""},
		{"climate.a", "set_hvac_mode", m{"hvac_mode": "heat"}, m{"entity_id": []any{"climate.b"}, "hvac_modes": []any{"heat"}}, ""},
		// Zigbee2MQTT and ZHA groups name theirs elsewhere.
		{"light.a", "turn_on", nil, m{"group_entities": []any{"light.b"}}, ""},
		{"light.a", "turn_off", nil, m{"group_entities": []any{"light.b"}}, ""},
		{"switch.a", "turn_on", nil, m{"group_entities": []any{"switch.b"}}, ""},
		{"cover.a", "close_cover", nil, m{"group_entities": []any{"cover.b"}}, "map[]"},
		{"cover.a", "open_cover", nil, m{"group_entities": []any{"cover.b"}, "device_class": "shutter"}, ""},
		// deCONZ, Homematic IP and Hue mark a group, and every other entity as none.
		{"light.a", "turn_on", nil, m{"is_deconz_group": true}, ""},
		{"light.a", "turn_on", nil, m{"is_deconz_group": false}, "map[]"},
		{"light.a", "turn_on", nil, m{"is_group": true}, ""},
		{"light.a", "turn_on", nil, m{"is_group": false}, "map[]"},
		{"light.a", "turn_on", nil, m{"is_hue_group": true}, ""},
		{"light.a", "turn_on", nil, m{"is_hue_group": false}, "map[]"},
		{"cover.a", "open_cover", nil, m{"is_group": true, "device_class": "shutter"}, ""},
		{"cover.a", "close_cover", nil, m{"is_group": true, "device_class": "shutter"}, "map[]"},
		{"climate.a", "set_temperature", m{"temperature": 21.5}, stat, "map[temperature:21.5]"},
		{"climate.a", "set_temperature", m{"target_temp_low": 19.0, "target_temp_high": 24.0}, stat, "map[target_temp_high:24 target_temp_low:19]"},
		{"climate.a", "set_hvac_mode", m{"hvac_mode": "heat"}, stat, "map[hvac_mode:heat]"},
		{"media_player.a", "volume_set", m{"volume_level": 0.3}, nil, "map[volume_level:0.3]"},

		// What lets somebody in, and what can do anything.
		{"lock.a", "unlock", nil, nil, ""},
		{"lock.a", "turn_on", nil, nil, ""},
		{"alarm_control_panel.a", "alarm_disarm", nil, nil, ""},
		{"valve.a", "open_valve", nil, nil, ""},
		{"scene.a", "turn_on", nil, nil, ""},
		{"script.a", "turn_on", nil, nil, ""},
		{"cover.a", "open_cover", nil, m{"device_class": "garage"}, ""},
		{"cover.a", "set_cover_position", m{"position": 100.0}, m{"device_class": "gate"}, ""},
		{"cover.a", "open_cover", nil, m{"device_class": "door"}, ""},
		{"cover.a", "open_cover", nil, m{"device_class": "window"}, ""},
		// A group of covers, which may have a garage door among them.
		{"cover.a", "close_cover", nil, m{"entity_id": []any{"cover.b"}}, "map[]"},
		{"cover.a", "stop_cover", nil, m{"entity_id": []any{"cover.b"}}, "map[]"},
		{"cover.a", "open_cover", nil, m{"entity_id": []any{"cover.b"}}, ""},
		{"cover.a", "set_cover_position", m{"position": 50.0}, m{"entity_id": []any{"cover.b"}, "device_class": "shutter"}, ""},
		{"camera.a", "turn_off", nil, nil, ""},
		{"homeassistant", "restart", nil, nil, ""},

		// What an action does not take, and values out of its range.
		{"light.a", "toggle", nil, nil, ""},
		{"light.a", "turn_on", m{"entity_id": "lock.a"}, nil, ""},
		{"light.a", "turn_on", m{"brightness_pct": "40"}, nil, ""},
		{"light.a", "turn_on", m{"brightness_pct": 101.0}, nil, ""},
		{"climate.a", "set_temperature", m{"temperature": 31.0}, stat, ""},
		{"climate.a", "set_temperature", m{"temperature": 20.0, "target_temp_low": 19.0, "target_temp_high": 24.0}, stat, ""},
		{"climate.a", "set_temperature", m{"target_temp_low": 19.0}, stat, ""},
		{"climate.a", "set_temperature", nil, stat, ""},
		{"climate.a", "set_hvac_mode", m{"hvac_mode": "cool"}, stat, ""},
		{"climate.a", "set_hvac_mode", m{"hvac_mode": "cool"}, nil, ""},
		{"climate.a", "set_hvac_mode", nil, stat, ""},
		{"fan.a", "set_percentage", nil, nil, ""},
	} {
		got, err := Control(c.id, c.action, c.data, c.attrs)
		if (err != nil) != (c.want == "") || err == nil && fmt.Sprint(got) != c.want {
			t.Errorf("%s %s %v: %v, %v; want %q", c.id, c.action, c.data, got, err, c.want)
		}
	}
}
