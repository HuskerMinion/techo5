package addonapi

import (
	"strings"
	"testing"
)

func TestHARead(t *testing.T) {
	for _, ok := range []string{"light.example", "sensor.example_power_2", "weather.example:temperature"} {
		if err := ValidHARead([]string{ok}); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "light", "Light.Example", "light.example:", "light.example:Brightness", "light.*",
		"camera.example:access_token", "media_player.example:entity_picture", "light.example ", "light.example:a:b"} {
		if err := ValidHARead([]string{bad}); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	if err := ValidHARead([]string{"light.example", "light.example"}); err == nil {
		t.Error("one listed twice was taken")
	}
	many := make([]string, MaxHARead+1)
	for i := range many {
		many[i] = "sensor.s" + strings.Repeat("x", i)
	}
	if err := ValidHARead(many); err == nil {
		t.Error("more than MaxHARead was taken")
	}
	if got := HAEntities([]string{"light.example", "weather.example:temperature", "weather.example"}); strings.Join(got, ",") != "light.example,weather.example" {
		t.Errorf("entities %v", got)
	}
}

// What no add-on may call is refused in a manifest and a catalog entry alike.
func TestHACallList(t *testing.T) {
	for _, ok := range []string{"light.turn_on", "script.example", "notify.mobile_app_example", "scene.turn_on"} {
		if err := ValidHACall([]string{ok}); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"light", "light.*", "*.turn_on", "Light.turn_on", "homeassistant.turn_on", "homeassistant.restart",
		"hassio.addon_stdin", "shell_command.example", "esphome.kitchen_addon_command", "mqtt.publish", "scene.apply",
		"camera.snapshot", "update.install", "conversation.process", "assist_satellite.announce", "backup.create"} {
		if err := ValidHACall([]string{bad}); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	if err := ValidHACall([]string{"light.turn_on", "light.turn_on"}); err == nil {
		t.Error("one listed twice was taken")
	}
}

func TestHAData(t *testing.T) {
	got, err := HAData(map[string]any{"brightness_pct": 40.0, "transition": 0.5, "flash": false, "effect": "rainbow", "source": "media_player.den"}, []string{"media_player.den"})
	if err != nil || got["brightness_pct"] != "40" || got["transition"] != "0.5" || got["flash"] != "false" || got["effect"] != "rainbow" {
		t.Errorf("%v %v", got, err)
	}
	for _, bad := range []map[string]any{
		{"entity_id": "light.other"}, {"device_id": "x"}, {"area_id": "x"}, {"floor_id": "x"}, {"label_id": "x"},
		{"target": "x"}, {"entities": "x"}, {"group_members": "x"},
		// Another action's own name for a target, and an entity named under any key, past what it reads.
		{"media_player_entity_id": "media_player.den"}, {"source_player": "x"}, {"players": "x"},
		{"message": "media_player.kitchen"},
		{"a": map[string]any{}}, {"a": []any{}}, {"a": nil}, {"Key": "x"}, {"a": "line\nbreak"},
		{"a": strings.Repeat("x", MaxHADataValue+1)},
	} {
		if _, err := HAData(bad, []string{"media_player.den"}); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
	big := map[string]any{}
	for i := range MaxHADataKeys + 1 {
		big[string(rune('a'+i))] = "x"
	}
	if _, err := HAData(big, nil); err == nil {
		t.Error("more than MaxHADataKeys was taken")
	}
}

func TestCutHAValue(t *testing.T) {
	if v, cut := CutHAValue("on"); v != "on" || cut {
		t.Error(v, cut)
	}
	v, cut := CutHAValue(strings.Repeat("€", MaxHAValue))
	if !cut || len(v) > MaxHAValue || !strings.HasSuffix(v, "€") {
		t.Errorf("cut %v, %d bytes", cut, len(v))
	}
}
