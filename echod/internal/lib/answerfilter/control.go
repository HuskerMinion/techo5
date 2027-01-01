package answerfilter

import (
	"fmt"
	"math"
	"slices"
)

// What an add-on may do with the entities of an answer (answer.control): a list of what is allowed, as what
// is told is. Nothing Home Assistant has as a lock, a valve, a door, a gate or a window is opened, no alarm
// is disarmed, and no scene or script is started, which can do any of that; what a switch is wired to is
// not known.

// want is one value an action takes: a number in a range, or one of a list of words the entity names.
type want struct {
	from, to      float64
	lowest, most  string // the attributes that hold the range narrower, where the entity has them
	oneOf         string // the attribute that lists the words
	needed, whole bool
}

// controls are the actions of each kind of entity, and what each takes.
var controls = map[string]map[string]map[string]want{
	"light": {
		"turn_on":  {"brightness_pct": {from: 1, to: 100, whole: true}},
		"turn_off": nil,
	},
	"switch":        {"turn_on": nil, "turn_off": nil},
	"input_boolean": {"turn_on": nil, "turn_off": nil},
	"fan": {
		"turn_on": nil, "turn_off": nil,
		"set_percentage": {"percentage": {from: 0, to: 100, whole: true, needed: true}},
	},
	"humidifier": {
		"turn_on": nil, "turn_off": nil,
		"set_humidity": {"humidity": {from: 0, to: 100, whole: true, needed: true}},
	},
	"cover": {
		"open_cover": nil, "close_cover": nil, "stop_cover": nil,
		"set_cover_position": {"position": {from: 0, to: 100, whole: true, needed: true}},
	},
	"climate": {
		"set_temperature": {
			"temperature":      {from: -50, to: 250, lowest: "min_temp", most: "max_temp"},
			"target_temp_low":  {from: -50, to: 250, lowest: "min_temp", most: "max_temp"},
			"target_temp_high": {from: -50, to: 250, lowest: "min_temp", most: "max_temp"},
		},
		"set_hvac_mode": {"hvac_mode": {oneOf: "hvac_modes", needed: true}},
	},
	"media_player": {
		"media_play": nil, "media_pause": nil,
		"volume_set": {"volume_level": {from: 0, to: 1, needed: true}},
	},
}

// openable are the classes of cover that let nobody in. Every other cover, with another class or none,
// may only be closed and stopped.
var openable = []string{"awning", "blind", "curtain", "shade", "shutter", "damper"}

// group is whether an entity stands for others. It names them in entity_id, or in group_entities for
// Zigbee2MQTT and ZHA groups and for a light made of segments. deCONZ, Homematic IP and an older Hue bridge
// name none and mark it true, and mark every other entity false.
func group(attrs map[string]any) bool {
	for _, k := range []string{"is_deconz_group", "is_group", "is_hue_group"} {
		if marked, _ := attrs[k].(bool); marked {
			return true
		}
	}
	return attrs["entity_id"] != nil || attrs["group_entities"] != nil
}

// Control is what of data goes with an action on an entity with these attributes, or why the action may not
// be run.
func Control(id, action string, data, attrs map[string]any) (map[string]any, error) {
	domain := Domain(id)
	takes, ok := controls[domain][action]
	if !ok {
		return nil, fmt.Errorf("%q is not an action an add-on may run on %q", action, id)
	}
	// Closing and stopping a cover lets nobody in, so it is all a group or an unknown cover is given.
	shuts := domain == "cover" && (action == "close_cover" || action == "stop_cover")
	// A group's members were not in the answer: a garage door may be among them.
	if !shuts && group(attrs) {
		return nil, fmt.Errorf("%q is a group whose members were not in the answer", id)
	}
	if domain == "cover" && !shuts {
		switch class, _ := attrs["device_class"].(string); {
		case class == "":
			return nil, fmt.Errorf("a cover without a device class may only be closed and stopped")
		case !slices.Contains(openable, class):
			return nil, fmt.Errorf("a cover of the class %q may only be closed and stopped", class)
		}
	}
	out := map[string]any{}
	for k, v := range data {
		w, ok := takes[k]
		if !ok {
			return nil, fmt.Errorf("%s takes no %q", action, k)
		}
		if w.oneOf != "" {
			s, _ := v.(string)
			list, _ := attrs[w.oneOf].([]any)
			if s == "" || !slices.Contains(list, any(s)) {
				return nil, fmt.Errorf("%s is one of the entity's %s", k, w.oneOf)
			}
			out[k] = s
			continue
		}
		n, ok := v.(float64)
		from, to := w.from, w.to
		if x, ok := attrs[w.lowest].(float64); ok {
			from = max(from, x)
		}
		if x, ok := attrs[w.most].(float64); ok {
			to = min(to, x)
		}
		if !ok || math.IsNaN(n) || n < from || n > to {
			return nil, fmt.Errorf("%s is a number from %g to %g", k, from, to)
		}
		if w.whole {
			out[k] = int(math.Round(n))
		} else {
			out[k] = n
		}
	}
	for k, w := range takes {
		if _, ok := out[k]; w.needed && !ok {
			return nil, fmt.Errorf("%s needs %s", action, k)
		}
	}
	if action == "set_temperature" {
		_, one := out["temperature"]
		_, low := out["target_temp_low"]
		_, high := out["target_temp_high"]
		if one == (low || high) || low != high {
			return nil, fmt.Errorf("%s needs temperature, or target_temp_low and target_temp_high", action)
		}
	}
	return out, nil
}
