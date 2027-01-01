//go:build !dot

package dashboard

import (
	"encoding/json"
	"maps"
	"testing"
)

// A card's action is called with its data and target, and on the card's entity when it names none;
// an ESPHome device's own action never gets the entity, which it refuses. A picture of a camera whose
// tap shows it on a device is the case that broke.
func TestAnESPHomeActionIsNotGivenTheCardsEntity(t *testing.T) {
	for _, c := range []struct {
		name, card string
		want       map[string]any
	}{
		{"an ESPHome action with data", `{"tap_action": {"action": "perform-action",
			"perform_action": "esphome.hall_home_show_camera_sound",
			"data": {"entity": "camera.porch", "seconds": 60, "sound": "off"}}}`,
			map[string]any{"entity": "camera.porch", "seconds": float64(60), "sound": "off"}},
		{"a target of its own", `{"tap_action": {"action": "perform-action", "perform_action": "scene.turn_on",
			"target": {"entity_id": "scene.movie"}}}`,
			map[string]any{"entity_id": "scene.movie"}},
		{"data for the card's entity", `{"tap_action": {"action": "call-service", "service": "light.turn_on",
			"service_data": {"brightness_pct": 40}}}`,
			map[string]any{"brightness_pct": float64(40), "entity_id": "camera.porch"}},
		{"nothing but the service", `{"tap_action": {"action": "perform-action", "perform_action": "light.toggle"}}`,
			map[string]any{"entity_id": "camera.porch"}},
		{"a toggle", `{"tap_action": {"action": "toggle"}}`,
			map[string]any{"entity_id": "camera.porch"}},
	} {
		var card raw
		if err := json.Unmarshal([]byte(c.card), &card); err != nil {
			t.Fatal(err)
		}
		a := actionOf(card, "camera.porch")
		if a == nil {
			t.Fatalf("%s: no action", c.name)
		}
		if got := serviceData(*a); !maps.Equal(got, c.want) {
			t.Errorf("%s: called with %v, want %v", c.name, got, c.want)
		}
	}
}

// A card's toggle on a scene turns it on, and on a button presses it, as Home Assistant's own frontend
// does: homeassistant.toggle looks for the domain's toggle, which neither has, and did nothing.
func TestAToggleOnASceneOrAButtonDoesWhatItCan(t *testing.T) {
	var card raw
	if err := json.Unmarshal([]byte(`{"tap_action": {"action": "toggle"}}`), &card); err != nil {
		t.Fatal(err)
	}
	for entity, want := range map[string]string{
		"scene.office_focus":     "scene.turn_on",
		"button.doorbell_chime":  "button.press",
		"input_button.feed_cat":  "input_button.press",
		"light.office_overhead":  "homeassistant.toggle",
		"switch.adaptive_office": "homeassistant.toggle",
	} {
		a := actionOf(card, entity)
		if a == nil || a.Service != want || a.Entity != entity {
			t.Errorf("a toggle on %s calls %+v, want %s", entity, a, want)
		}
	}
}
