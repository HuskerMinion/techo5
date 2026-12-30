//go:build !dot

package dashboard

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// A thermostat's tile has no tap of its own (the screen opens its sheet), and a level to slide only
// when it holds to one temperature; the sheet reads the one temperature, or the range it keeps
// between, its limits and its modes.
func TestAThermostatIsReadForItsSheet(t *testing.T) {
	modes := []any{"off", "heat", "cool", "heat_cool"}
	one := hass.LiveEntity{ID: "climate.hall", State: "heat", Attrs: map[string]any{"friendly_name": "Hall",
		"current_temperature": 68.0, "temperature": 70.0, "min_temp": 45.0, "max_temp": 95.0, "hvac_modes": modes}}
	tile := describe(one, "Hall", nil)
	if tile.Tap != nil || tile.Adjust == nil || tile.Adjust.Value != 70 || tile.Adjust.Step != 1 || tile.Entity != "climate.hall" {
		t.Errorf("one target: tile %+v, level %+v", tile, tile.Adjust)
	}
	c := climateNow(one)
	if !c.HasTarget || c.Target != 70 || c.HasRange || !c.HasCurrent || c.Current != 68 || c.Min != 45 || c.Max != 95 || c.Step != 1 ||
		!reflect.DeepEqual(c.Modes, []string{"off", "heat", "cool", "heat_cool"}) {
		t.Errorf("one target: %+v", c)
	}
	if v := c.Stepped(70, 1); v != 71 {
		t.Errorf("a step up from 70 is %v", v)
	}
	if v := c.Stepped(95, 1); v != 95 {
		t.Errorf("a step up from the top is %v", v)
	}

	both := hass.LiveEntity{ID: "climate.den", State: "heat_cool", Attrs: map[string]any{
		"target_temp_low": 20.0, "target_temp_high": 24.0, "min_temp": 7.0, "max_temp": 35.0, "target_temp_step": 0.5, "hvac_modes": modes}}
	if tile := describe(both, "Den", nil); tile.Tap != nil || tile.Adjust != nil {
		t.Errorf("a range: tile %+v has a tap or a level", tile)
	}
	c = climateNow(both)
	if c.HasTarget || !c.HasRange || c.Low != 20 || c.High != 24 || c.Step != 0.5 {
		t.Errorf("a range: %+v", c)
	}
	if v := c.Stepped(20, -1); v != 19.5 {
		t.Errorf("a step down from 20 is %v", v)
	}

	off := hass.LiveEntity{ID: "climate.attic", State: "off", Attrs: map[string]any{"hvac_modes": modes}}
	if c := climateNow(off); c.HasTarget || c.HasRange {
		t.Errorf("off: %+v", c)
	}
}

// The sheet sets a thermostat through Home Assistant: one temperature, a range, a mode; and its tile
// shows what was asked at once, a thermostat that has no level to slide included.
func TestTheThermostatSheetSetsThroughHomeAssistant(t *testing.T) {
	type call struct {
		service string
		data    map[string]any
	}
	var mu sync.Mutex
	var calls []call
	prev := callService
	callService = func(_ *hass.Live, _ context.Context, domain, service string, data map[string]any) error {
		mu.Lock()
		calls = append(calls, call{domain + "." + service, data})
		mu.Unlock()
		return nil
	}
	t.Cleanup(func() { callService = prev })

	f := &Feature{}
	s := &session{f: f, src: noSource{}, live: &hass.Live{}, states: map[string]hass.LiveEntity{}, pending: map[string]pending{}}
	f.drawn = s
	f.SetClimate("climate.hall", 71, 0)
	f.SetClimate("climate.den", 19.5, 24)
	f.SetHVACMode("climate.attic", "heat")

	want := []call{
		{"climate.set_temperature", map[string]any{"entity_id": "climate.hall", "temperature": 71.0}},
		{"climate.set_temperature", map[string]any{"entity_id": "climate.den", "target_temp_low": 19.5, "target_temp_high": 24.0}},
		{"climate.set_hvac_mode", map[string]any{"entity_id": "climate.attic", "hvac_mode": "heat"}},
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(calls)
		mu.Unlock()
		if n >= len(want) || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, w := range want {
		found := false
		for _, c := range calls {
			found = found || reflect.DeepEqual(c, w)
		}
		if !found {
			t.Errorf("no call %+v in %+v", w, calls)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	attic := Tile{Entity: "climate.attic", Value: "Off"}
	s.pendingOn(&attic)
	if attic.Value != "Heat" || !attic.On {
		t.Errorf("the attic's tile shows %+v, want Heat, lit", attic)
	}
	den := Tile{Entity: "climate.den", Value: "Heat cool"}
	s.pendingOn(&den)
	if den.Value != "19.5–24°" {
		t.Errorf("the den's tile shows %q", den.Value)
	}
}

// wiserRoom is a Wiser room as its integration says it: in manual (heat), on a 1-hour boost with 42
// minutes left, its presets the room's own boosts and cancel.
func wiserRoom() hass.LiveEntity {
	return hass.LiveEntity{ID: "climate.wiser_study", State: "heat", Attrs: map[string]any{
		"friendly_name": "Wiser Room Heating", "current_temperature": 20.6, "temperature": 22.5,
		"min_temp": 5.0, "max_temp": 30.0, "target_temp_step": 0.5, "hvac_modes": []any{"auto", "heat", "off"},
		"preset_modes": []any{"advance_schedule", "cancel_overrides", "boost_30m", "boost_1h", "boost_2h", "boost_3h"},
		"preset_mode":  "Boost 42m", "is_boosted": true, "boost_time_remaining": 42.0}}
}

// wiserLook is Home Assistant's words for a Wiser room's presets, as it serves them, and the
// domain's own for the presets every thermostat may have.
func wiserLook() *haLook {
	return &haLook{
		entities: byID([]hass.Registered{{ID: "climate.wiser_study", Platform: "wiser", TranslationKey: "heating"}}),
		words: map[string]string{
			"component.wiser.entity.climate.heating.state_attributes.preset_mode.state.boost_1h":         "Boost 1h",
			"component.wiser.entity.climate.heating.state_attributes.preset_mode.state.cancel_overrides": "Cancel Overrides",
			"component.climate.entity_component._.state_attributes.preset_mode.state.eco":                "Eco",
		},
	}
}

// A thermostat's presets are read for its sheet, with the one it is on, even one its list does not
// hold (a Wiser boost's "Boost 42m"); Home Assistant's words name them where it has some, and the
// name made readable where it has none.
func TestAThermostatsPresetsAreReadForItsSheet(t *testing.T) {
	c := climateNow(wiserRoom())
	if !reflect.DeepEqual(c.Presets, []string{"advance_schedule", "cancel_overrides", "boost_30m", "boost_1h", "boost_2h", "boost_3h"}) ||
		c.PresetOn() != "Boost 42m" {
		t.Errorf("presets %v, on %q", c.Presets, c.PresetOn())
	}
	if w := c.PresetWord("boost_2h"); w != "Boost 2h" {
		t.Errorf("with no words, boost_2h reads %q", w)
	}

	f := &Feature{}
	f.drawn = &session{f: f, src: noSource{}, states: map[string]hass.LiveEntity{"climate.wiser_study": wiserRoom()},
		pending: map[string]pending{}, ha: wiserLook()}
	c, ok := f.ClimateNow("climate.wiser_study")
	if !ok {
		t.Fatal("the room is not a thermostat on the page")
	}
	for p, want := range map[string]string{"boost_1h": "Boost 1h", "cancel_overrides": "Cancel Overrides",
		"advance_schedule": "Advance schedule", "Boost 42m": "Boost 42m"} {
		if w := c.PresetWord(p); w != want {
			t.Errorf("%s reads %q, want %q", p, w, want)
		}
	}

	none := climateNow(hass.LiveEntity{ID: "climate.hall", State: "heat", Attrs: map[string]any{"preset_mode": "none"}})
	if none.PresetOn() != "" || len(none.Presets) != 0 {
		t.Errorf("no presets: %+v", none)
	}
}

// A thermostat on a preset says so on its tile in the mode's place, as the preset is what set its
// target: a boosted Wiser room with its minutes left, an eco one in Home Assistant's word. One off,
// or on no preset, reads as before.
func TestAThermostatsTileSaysItsPreset(t *testing.T) {
	ha := wiserLook()
	eco := hass.LiveEntity{ID: "climate.hall", State: "heat", Attrs: map[string]any{
		"current_temperature": 20.0, "temperature": 18.0, "preset_mode": "eco"}}
	plain := hass.LiveEntity{ID: "climate.den", State: "heat", Attrs: map[string]any{
		"current_temperature": 20.0, "temperature": 20.5, "preset_mode": "none"}}
	off := hass.LiveEntity{ID: "climate.attic", State: "off", Attrs: map[string]any{
		"current_temperature": 12.0, "preset_mode": "away"}}
	for _, c := range []struct {
		e    hass.LiveEntity
		want string
	}{
		{wiserRoom(), "21° · Boost 42m to 22.5°"},
		{eco, "20° · Eco to 18°"},
		{plain, "20° · Heat to 20.5°"},
		{off, "12° · Off"},
	} {
		if got := describeIn(c.e, "x", nil, ha).Value; got != c.want {
			t.Errorf("%s: %q, want %q", c.e.ID, got, c.want)
		}
	}
}

// A preset is set through Home Assistant, and the tile waits for what it says rather than guessing
// what the preset did to the target.
func TestAPresetIsSetThroughHomeAssistant(t *testing.T) {
	got := make(chan map[string]any, 1)
	prev := callService
	callService = func(_ *hass.Live, _ context.Context, domain, service string, data map[string]any) error {
		if domain+"."+service == "climate.set_preset_mode" {
			got <- data
		}
		return nil
	}
	t.Cleanup(func() { callService = prev })

	f := &Feature{}
	s := &session{f: f, src: noSource{}, live: &hass.Live{}, states: map[string]hass.LiveEntity{}, pending: map[string]pending{}}
	f.drawn = s
	f.SetPresetMode("climate.wiser_study", "boost_1h")
	select {
	case data := <-got:
		want := map[string]any{"entity_id": "climate.wiser_study", "preset_mode": "boost_1h"}
		if !reflect.DeepEqual(data, want) {
			t.Errorf("asked %v, want %v", data, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no climate.set_preset_mode")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.pending["climate.wiser_study"]; ok {
		t.Error("the tile shows a guess at what the preset did")
	}
}

// A name is made readable by its first letter, not its first byte, so one that starts with a letter
// outside ASCII keeps it whole.
func TestTitleCapitalizesTheFirstLetter(t *testing.T) {
	for in, want := range map[string]string{
		"heat_cool": "Heat cool", "boost_1h": "Boost 1h", "été": "Été", "ökonomie": "Ökonomie",
		"экономия": "Экономия", "": "", "1h": "1h",
	} {
		if got := title(in); got != want {
			t.Errorf("title(%q) = %q, want %q", in, got, want)
		}
	}
}

// The mode a thermostat tile shows while it waits for Home Assistant is in Home Assistant's word for it
// when it has one, so it does not change word when the state comes back.
func TestThePendingThermostatModeUsesHomeAssistantsWord(t *testing.T) {
	prev := callService
	done := make(chan struct{})
	callService = func(_ *hass.Live, _ context.Context, _, _ string, _ map[string]any) error { close(done); return nil }
	t.Cleanup(func() { callService = prev })

	f := &Feature{}
	s := &session{f: f, src: noSource{}, live: &hass.Live{}, states: map[string]hass.LiveEntity{}, pending: map[string]pending{},
		ha: &haLook{words: map[string]string{"component.climate.entity_component._.state.heat": "Heating (HA)"}}}
	f.drawn = s
	f.SetHVACMode("climate.attic", "heat")
	<-done
	s.mu.Lock()
	p, ok := s.pending["climate.attic"]
	s.mu.Unlock()
	if !ok || p.value != "Heating (HA)" {
		t.Fatalf("pending = %+v, %v; want Home Assistant's word", p, ok)
	}
}
