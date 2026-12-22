// Package answerfilter is what an add-on may be told of the Home Assistant entities an answer is about
// (answer.entities): which ones at all, and which of their attributes. It is a list of what is allowed,
// so a kind of entity nobody thought of is left out. Where people are, what a camera sees and what is on
// a calendar are never told, whoever asked to show them.
package answerfilter

import (
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// domains are the kinds of entity told, with the attributes each has beside common.
var domains = map[string][]string{
	"light":               {"brightness", "supported_color_modes"},
	"switch":              nil,
	"input_boolean":       nil,
	"fan":                 {"percentage", "percentage_step"},
	"humidifier":          {"humidity", "current_humidity"},
	"valve":               {"current_position"},
	"scene":               nil,
	"script":              nil,
	"cover":               {"current_position"},
	"climate":             {"current_temperature", "temperature", "target_temp_low", "target_temp_high", "hvac_mode", "hvac_action", "hvac_modes", "min_temp", "max_temp", "target_temp_step"},
	"water_heater":        {"current_temperature", "temperature", "min_temp", "max_temp"},
	"lock":                nil,
	"alarm_control_panel": nil,
	"media_player":        {"volume_level"},
	"sensor":              {"state_class"},
	"binary_sensor":       nil,
}

// common are the attributes told of every kind.
var common = []string{"friendly_name", "unit_of_measurement", "device_class"}

// classes are the device classes told of the two kinds that can hold anything. A sensor without a class,
// or with another one, is left out: it may be a place, a person's name or a message. So is everything
// that says whether somebody is there.
var classes = map[string][]string{
	"sensor": {"temperature", "humidity", "pressure", "atmospheric_pressure", "power", "energy", "battery", "voltage",
		"current", "illuminance", "carbon_dioxide", "carbon_monoxide", "pm25", "pm10", "aqi",
		"volatile_organic_compounds", "volatile_organic_compounds_parts", "gas", "water", "wind_speed",
		"precipitation", "precipitation_intensity", "signal_strength"},
	"binary_sensor": {"door", "window", "garage_door", "opening", "lock", "smoke", "gas", "carbon_monoxide", "moisture",
		"plug", "battery", "cold", "heat", "connectivity"},
}

// Limits on what is told of one entity.
const (
	maxText = 200 // characters of a state or an attribute
	maxList = 16  // values of an attribute that is a list
)

// Domain is an entity id's domain: "light" of "light.kitchen", or nothing for what is not an entity id.
func Domain(id string) string {
	d, name, ok := strings.Cut(id, ".")
	if !ok || !idPart(d) || !idPart(name) || len(id) > 255 {
		return ""
	}
	return d
}

func idPart(s string) bool {
	for _, r := range s {
		if r != '_' && (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return s != ""
}

// Known is whether an entity may be told, as far as its id says: enough to ask Home Assistant about it.
func Known(id string) bool {
	_, ok := domains[Domain(id)]
	return ok
}

// Allowed is whether an entity with these attributes is told.
func Allowed(id string, attrs map[string]any) bool {
	if !Known(id) {
		return false
	}
	want, ok := classes[Domain(id)]
	if !ok {
		return true
	}
	c, _ := attrs["device_class"].(string)
	return slices.Contains(want, c)
}

// Attrs is what is told of an entity's attributes.
func Attrs(id string, attrs map[string]any) map[string]any {
	out := map[string]any{}
	for _, keys := range [][]string{common, domains[Domain(id)]} {
		for _, k := range keys {
			if v, ok := value(attrs[k]); ok {
				out[k] = v
			}
		}
	}
	return out
}

// value is an attribute's value where it is of a kind that is told: a text, a number, yes or no, or a
// short list of texts.
func value(v any) (any, bool) {
	switch v := v.(type) {
	case string:
		return Text(v), true
	case bool:
		return v, true
	case float64:
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	case []any:
		out := []string{}
		for _, x := range v {
			s, ok := x.(string)
			if !ok {
				return nil, false
			}
			if len(out) < maxList {
				out = append(out, Text(s))
			}
		}
		return out, true
	}
	return nil, false
}

// Text is a state or an attribute held to its longest length.
func Text(s string) string {
	if utf8.RuneCountInString(s) <= maxText {
		return s
	}
	return string([]rune(s)[:maxText])
}
