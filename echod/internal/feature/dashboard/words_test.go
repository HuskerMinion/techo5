//go:build !dot

package dashboard

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// inLanguage sets the screen's language for one test, and puts it back after.
func inLanguage(t *testing.T, lang string) {
	t.Helper()
	was := screenLang()
	screenLanguage.Store(&lang)
	t.Cleanup(func() { screenLanguage.Store(&was) })
}

// A tile says what its entity is doing in the screen's language, its numbers as they are (#1093): a
// cover open part way is "Offen · 60%" on a German screen, as Home Assistant says it, where it was
// "Open · 60%" whatever the language.
func TestTileWordsAreInTheScreensLanguage(t *testing.T) {
	inLanguage(t, "de")
	ent := func(id, state string, attrs map[string]any) hass.LiveEntity {
		if attrs == nil {
			attrs = map[string]any{}
		}
		return hass.LiveEntity{ID: id, State: state, Attrs: attrs}
	}
	for _, c := range []struct {
		e    hass.LiveEntity
		want string
	}{
		{ent("cover.patio_blind", "open", map[string]any{"current_position": 60.0}), "Offen · 60%"},
		{ent("cover.patio_blind", "open", map[string]any{"current_position": 100.0}), "Offen"},
		{ent("cover.patio_blind", "closed", nil), "Geschlossen"},
		{ent("cover.patio_blind", "opening", nil), "Öffnet"},
		{ent("fan.attic", "on", map[string]any{"percentage": 40.0, "supported_features": 1.0}), "An · 40%"},
		{ent("fan.attic", "off", nil), "Aus"},
		{ent("light.desk", "on", map[string]any{"brightness": 153.0}), "An · 60%"},
		{ent("light.desk", "on", nil), "An"},
		{ent("switch.kettle", "off", nil), "Aus"},
		{ent("media_player.den", "paused", nil), "Pausiert"},
		{ent("media_player.den", "playing", map[string]any{"media_title": "Blue Train"}), "Blue Train"},
		{ent("lock.side_gate", "locked", nil), "Abgesperrt"},
		{ent("climate.study", "heat", map[string]any{"current_temperature": 20.0, "temperature": 22.0}), "20° · Heizen auf 22°"},
		{ent("climate.study", "off", map[string]any{"current_temperature": 20.0, "temperature": 22.0}), "20° · Aus"},
		{ent("scene.movie_night", "2026-12-01T20:00:00", nil), "Szene"},
		{ent("binary_sensor.shed_door", "off", map[string]any{"device_class": "door"}), "Geschlossen"},
		{ent("binary_sensor.desk_plug", "on", map[string]any{"device_class": "plug"}), "Eingesteckt"},
		{ent("binary_sensor.hall", "on", map[string]any{"device_class": "presence"}), "Zu Hause"},
		{ent("weather.home", "partlycloudy", nil), "Teilweise bewölkt"},
		{ent("person.sam", "not_home", nil), "Abwesend"},
		{ent("switch.kettle", "unavailable", nil), "Nicht verfügbar"},
		{ent("cover.patio_blind", "unknown", nil), "Unbekannt"},
		// A state the catalog has no word for stays as Home Assistant sends it, made readable, and a
		// select's option is never taken for a state spelled the same.
		{ent("cover.patio_blind", "stuck_halfway", nil), "Stuck halfway"},
		{ent("input_select.mode", "away", nil), "Away"},
	} {
		if got := describe(c.e, "N", nil).Value; got != c.want {
			t.Errorf("%s %s: %q, want %q", c.e.ID, c.e.State, got, c.want)
		}
	}
}

// Home Assistant's own word for a state, in the screen's language, comes before the device's: it is
// what Home Assistant's own tile card says.
func TestHomeAssistantsStateWordsComeFirst(t *testing.T) {
	inLanguage(t, "de")
	ha := &haLook{words: map[string]string{
		"component.cover.entity_component._.state.open": "Geöffnet",
		"component.light.entity_component._.state.on":   "Ein",
		"component.light.entity_component._.state.off":  "Aus",
	}}
	blind := hass.LiveEntity{ID: "cover.patio_blind", State: "open", Attrs: map[string]any{"current_position": 30.0}}
	if got := describeIn(blind, "N", nil, ha).Value; got != "Geöffnet · 30%" {
		t.Errorf("cover: %q", got)
	}
	lamp := hass.LiveEntity{ID: "light.desk", State: "on", Attrs: map[string]any{"brightness": 255.0}}
	if got := describeIn(lamp, "N", nil, ha).Value; got != "Ein · 100%" {
		t.Errorf("light: %q", got)
	}
	// A tap waiting for Home Assistant shows the light the other way in the same words.
	s := &session{states: map[string]hass.LiveEntity{"light.desk": lamp}, ha: ha,
		pending: map[string]pending{"light.desk": {at: time.Now(), flip: true}}}
	tile := describeIn(lamp, "N", nil, ha)
	s.pendingOn(&tile)
	if tile.On || tile.Value != "Aus" {
		t.Errorf("flipped: on %v, %q; want off, Aus", tile.On, tile.Value)
	}
}

// An English screen says what it always has.
func TestTileWordsInEnglish(t *testing.T) {
	inLanguage(t, "")
	for _, c := range []struct {
		e    hass.LiveEntity
		want string
	}{
		{hass.LiveEntity{ID: "cover.patio_blind", State: "open", Attrs: map[string]any{"current_position": 60.0}}, "Open · 60%"},
		{hass.LiveEntity{ID: "fan.attic", State: "off", Attrs: map[string]any{}}, "Off"},
		{hass.LiveEntity{ID: "media_player.den", State: "idle", Attrs: map[string]any{}}, "Idle"},
		{hass.LiveEntity{ID: "climate.study", State: "cool", Attrs: map[string]any{"temperature": 24.0}}, "Cool to 24°"},
		{hass.LiveEntity{ID: "binary_sensor.desk_plug", State: "off", Attrs: map[string]any{"device_class": "plug"}}, "Unplugged"},
		{hass.LiveEntity{ID: "input_button.doorbell", State: "unknown", Attrs: map[string]any{}}, "Unknown"},
		{hass.LiveEntity{ID: "script.bedtime", State: "off", Attrs: map[string]any{}}, "Script"},
	} {
		if got := describe(c.e, "N", nil).Value; got != c.want {
			t.Errorf("%s %s: %q, want %q", c.e.ID, c.e.State, got, c.want)
		}
	}
}

// A row's switch is drawn for a toggle that says on or off in the screen's words.
func TestARowSwitchInTheScreensLanguage(t *testing.T) {
	inLanguage(t, "de")
	states := map[string]hass.LiveEntity{"switch.kettle": {ID: "switch.kettle", State: "on", Attrs: map[string]any{}}}
	n := rowsNode{items: []tileItem{{entity: "switch.kettle"}}}
	out := n.blocks(look{states: states})
	if len(out) != 1 || len(out[0].Rows) != 1 || !out[0].Rows[0].Switch || out[0].Rows[0].Value != "An" {
		t.Errorf("rows %+v", out)
	}
}

// A gauge with no number to show says its state in the screen's words.
func TestAGaugeWithNoNumberInTheScreensLanguage(t *testing.T) {
	inLanguage(t, "de")
	states := map[string]hass.LiveEntity{"sensor.tank_level": {ID: "sensor.tank_level", State: "unavailable", Attrs: map[string]any{}}}
	out := gaugeNode{entity: "sensor.tank_level", name: "Tank"}.blocks(look{states: states})
	if len(out) != 1 || out[0].Gauge == nil || out[0].Gauge.Value != "Nicht verfügbar" {
		t.Errorf("gauge %+v", out)
	}
}
