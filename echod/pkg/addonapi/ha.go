package addonapi

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Stage 3's Home Assistant ("voice1"): ha.read and ha.call.
//
// An add-on with ha.read lists, in addon.json's "ha_read", the Home Assistant entities it reads, each by
// its entity id ("light.example") or one attribute of one ("weather.example:temperature"). The daemon
// follows them over its own ESPHome link, the way it follows the weather for the clock, and sends
// ha.state as each changes; ha.get answers the last state it has. Nothing else in Home Assistant is
// read, and the add-on never sees the device's Home Assistant sign-in, token or link: what reaches it is
// the values, as text.
//
// An add-on with ha.call lists, in "ha_call", the actions it may ask Home Assistant to run
// ("light.turn_on"). Each call goes through the device's own action path, as a camera button's does, and
// so runs only where Home Assistant lets the device perform actions. Its targets are only entities the
// add-on reads, by entity id: never an area, a device, a floor, a label or "all", which would reach what
// the owner was never shown.

// Limits of Home Assistant reads and calls.
const (
	// MaxHARead is how many entities and attributes an add-on may read; MaxHACall how many actions it
	// may call.
	MaxHARead = 32
	MaxHACall = 16
	// HAStateEvery is the most often a ha.state event is sent for one entity or attribute: a sensor that
	// changes faster has its changes gathered, and the latest sent.
	HAStateEvery = 200 * time.Millisecond
	// MaxHAValue is the most of a state or an attribute sent as one value, in bytes; a longer one (a long
	// list in an attribute) is cut on a character's boundary and marked Cut.
	MaxHAValue = 4096
	// HACallBurst and HACallEvery bound ha.call: that many at once, then one every HACallEvery.
	HACallBurst = 5
	HACallEvery = time.Second
	// MaxHACallsWaiting is how many of an add-on's calls may wait for Home Assistant's answer at once.
	MaxHACallsWaiting = 4
	// HACallWait is how long a call waits for Home Assistant to say it ran.
	HACallWait = 5 * time.Second
	// MaxHAData is the most a call's data may come to, as JSON; MaxHADataKeys its keys, and
	// MaxHADataValue the longest of its values, in characters.
	MaxHAData      = 1024
	MaxHADataKeys  = 16
	MaxHADataValue = 256
)

// haEntityPattern is a Home Assistant entity id as an add-on may list one; haPartPattern an attribute's
// name, and a domain's or a service's.
var (
	haEntityPattern = regexp.MustCompile(`^[a-z0-9_]+\.[a-z0-9_]+$`)
	haPartPattern   = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
)

// haUnreadable are attributes never read: Home Assistant puts an access token in them (a camera's, an
// image's, a media player's picture), which would let an add-on fetch what Home Assistant guards.
var haUnreadable = []string{"access_token", "entity_picture", "entity_picture_local"}

// haUncallable are the domains none of whose actions an add-on may call, whatever it lists: Home
// Assistant itself and its add-ons, users and sign-ins, backups, logs and the recorder, actions that
// run code or send raw commands to a network of devices, actions that read or write files, the ESPHome
// actions of this device and every other (this device's own settings, and an add-on's own commands),
// firmware updates, and the voice pipeline and satellites (announcements on every speaker).
var haUncallable = []string{
	"homeassistant", "hassio", "backup", "recorder", "logger", "system_log", "auth", "person", "cloud",
	"shell_command", "python_script", "pyscript", "command_line", "downloader", "file",
	"mqtt", "zha", "zwave_js", "knx", "modbus", "matter", "esphome", "update",
	"conversation", "assist_satellite", "assist_pipeline", "intent_script",
}

// haUncallableActions are single actions refused in a domain otherwise callable: ones that set entities
// named in their data rather than their target (a scene made or applied on the spot, a group's
// members), or write a file on Home Assistant's host.
var haUncallableActions = []string{"scene.apply", "scene.create", "scene.delete", "group.set", "group.remove",
	"camera.snapshot", "camera.record", "media_player.join"}

// haTargetKeys are the data keys a call may not use: its targets are its entity ids, held to the ones the
// add-on reads, and any other way of naming them would reach past that list.
var haTargetKeys = []string{"entity_id", "device_id", "area_id", "floor_id", "label_id", "target", "entities",
	"group_members", "source_player", "player", "players"}

// haTargetSuffixes end data keys that name a target as well, under another action's own name for it
// (tts.speak's media_player_entity_id).
var haTargetSuffixes = []string{"_entity_id", "_device_id", "_area_id", "_floor_id", "_label_id", "_player", "_players"}

// haEntityValue is a value shaped as an entity id: whatever key it comes under, a call may name only the
// entities the add-on reads, so a field Home Assistant adds later reaches no further than its list.
var haEntityValue = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z0-9_]+$`)

// ParseHARead is one entry of ha_read: an entity id, and an attribute's name after a colon when it reads
// that attribute rather than the state.
func ParseHARead(ref string) (entity, attribute string, err error) {
	entity, attribute, has := strings.Cut(ref, ":")
	switch {
	case len(entity) > 255 || !haEntityPattern.MatchString(entity):
		return "", "", fmt.Errorf("%q is not a Home Assistant entity id (domain.name, lowercase)", ref)
	case has && !haPartPattern.MatchString(attribute):
		return "", "", fmt.Errorf("%q names an attribute that is not lowercase letters, digits and underscores", ref)
	case has && slices.Contains(haUnreadable, attribute):
		return "", "", fmt.Errorf("%q: the attribute %s carries an access token, and is never read", ref, attribute)
	}
	return entity, attribute, nil
}

// HARef is an entity and attribute as ha_read lists it.
func HARef(entity, attribute string) string {
	if attribute == "" {
		return entity
	}
	return entity + ":" + attribute
}

// ValidHARead checks a manifest's or a catalog entry's ha_read.
func ValidHARead(refs []string) error {
	if len(refs) > MaxHARead {
		return fmt.Errorf("it reads %d from Home Assistant, more than %d", len(refs), MaxHARead)
	}
	for i, r := range refs {
		if _, _, err := ParseHARead(r); err != nil {
			return err
		}
		if slices.Contains(refs[:i], r) {
			return fmt.Errorf("it reads %s twice", r)
		}
	}
	return nil
}

// ValidHAAction is whether an add-on may list the action: domain.action, outside the domains and actions
// no add-on may call.
func ValidHAAction(action string) error {
	domain, name, ok := strings.Cut(action, ".")
	switch {
	case !ok || !haPartPattern.MatchString(domain) || !haPartPattern.MatchString(name):
		return fmt.Errorf("%q is not a Home Assistant action (domain.action, lowercase)", action)
	case slices.Contains(haUncallable, domain):
		return fmt.Errorf("%s: no add-on may call the actions of %s", action, domain)
	case slices.Contains(haUncallableActions, action):
		return fmt.Errorf("%s is an action no add-on may call", action)
	}
	return nil
}

// ValidHACall checks a manifest's or a catalog entry's ha_call.
func ValidHACall(actions []string) error {
	if len(actions) > MaxHACall {
		return fmt.Errorf("it calls %d Home Assistant actions, more than %d", len(actions), MaxHACall)
	}
	for i, a := range actions {
		if err := ValidHAAction(a); err != nil {
			return err
		}
		if slices.Contains(actions[:i], a) {
			return fmt.Errorf("it lists the action %s twice", a)
		}
	}
	return nil
}

// HAEntities is the entity ids of ha_read, each once: what a call may target.
func HAEntities(refs []string) []string {
	var out []string
	for _, r := range refs {
		e, _, err := ParseHARead(r)
		if err == nil && !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}

// HAGet is ha.get: one entity's state, or one attribute of it, as ha_read lists it.
type HAGet struct {
	Entity    string `json:"entity"`
	Attribute string `json:"attribute,omitempty"`
}

// HAState is ha.get's answer and a ha.state event's data: the last value Home Assistant sent of the
// entity's state (or of the attribute), as text. Known is false while none has arrived since the device
// connected to Home Assistant, and State is then empty. Cut is a value longer than MaxHAValue, cut short.
type HAState struct {
	Entity    string `json:"entity"`
	Attribute string `json:"attribute,omitempty"`
	State     string `json:"state"`
	Known     bool   `json:"known"`
	Cut       bool   `json:"cut,omitempty"`
}

// HAStateOf is an event's HAState, when it is a ha.state event.
func HAStateOf(e Event) (HAState, bool) {
	if e.Event != EventHAState {
		return HAState{}, false
	}
	var st HAState
	if err := json.Unmarshal(e.Data, &st); err != nil {
		return HAState{}, false
	}
	return st, true
}

// CutHAValue is v held to MaxHAValue bytes, on a character's boundary, and whether it was cut.
func CutHAValue(v string) (string, bool) {
	if len(v) <= MaxHAValue {
		return v, false
	}
	cut := v[:MaxHAValue]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut, true
}

// HACall is ha.call: one of the add-on's listed actions, on entities it reads (none for an action that
// takes no target: a script, a notification), with data, each value a string, a number or true or false.
type HACall struct {
	Action   string         `json:"action"`
	EntityID []string       `json:"entity_id,omitempty"`
	Data     map[string]any `json:"data,omitempty"`
}

// HAData is a call's data as Home Assistant is sent it: text by key, numbers and true or false as their
// text, which Home Assistant's actions read as it reads a YAML automation's. A value of another kind, a
// key that names a target, an entity id the add-on does not read (readable, HAEntities of its ha_read), one
// past the limits or one with a control character is refused.
func HAData(data map[string]any, readable []string) (map[string]string, error) {
	if len(data) > MaxHADataKeys {
		return nil, fmt.Errorf("a call's data has at most %d keys", MaxHADataKeys)
	}
	if b, _ := json.Marshal(data); len(b) > MaxHAData {
		return nil, fmt.Errorf("a call's data is at most %d bytes", MaxHAData)
	}
	out := make(map[string]string, len(data))
	for k, v := range data {
		if !haPartPattern.MatchString(k) {
			return nil, fmt.Errorf("the data key %q is not lowercase letters, digits and underscores", k)
		}
		if slices.Contains(haTargetKeys, k) || slices.ContainsFunc(haTargetSuffixes, func(x string) bool { return strings.HasSuffix(k, x) }) {
			return nil, fmt.Errorf("the data may not name %s: a call's targets are its entity_id, among the entities the add-on reads", k)
		}
		var s string
		switch x := v.(type) {
		case string:
			s = x
		case float64:
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return nil, fmt.Errorf("%s is not a number Home Assistant can take", k)
			}
			s = strconv.FormatFloat(x, 'f', -1, 64)
		case bool:
			s = strconv.FormatBool(x)
		default:
			return nil, fmt.Errorf("%s is a string, a number or true or false", k)
		}
		if haEntityValue.MatchString(s) && !slices.Contains(readable, s) {
			return nil, fmt.Errorf("%s names %s, which is not among the entities the add-on reads", k, s)
		}
		if utf8.RuneCountInString(s) > MaxHADataValue || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return nil, fmt.Errorf("%s is at most %d characters, without control characters", k, MaxHADataValue)
		}
		out[k] = s
	}
	return out, nil
}
