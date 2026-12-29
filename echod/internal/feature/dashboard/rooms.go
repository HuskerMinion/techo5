//go:build !dot

package dashboard

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// The Rooms dashboard: every area in Home Assistant with the things in it that are worth a tap or a
// glance - lights, switches, fans, covers, thermostats, players, locks, doors and windows - and the
// room's temperature, the way Home Assistant's own areas dashboard lays a house out. It needs no
// dashboard to have been made, which makes it the one a new device can show at once.

// shown is which domains a room shows, in the order its tiles go.
var shown = []string{"light", "switch", "fan", "cover", "climate", "media_player", "lock", "input_boolean", "binary_sensor"}

// openings is the binary sensors worth a tile: whether something is open.
var openings = map[string]bool{"door": true, "window": true, "garage_door": true, "opening": true, "lock": true}

type plannedRoom struct {
	name, temp, humidity string
	entities             []string
}

// roomsSource is the Rooms dashboard: the rooms are read once a connection, their things followed.
type roomsSource struct {
	mu   sync.Mutex // plan is replaced whole when it is read again
	plan []plannedRoom
}

func (r *roomsSource) load(ctx context.Context, live *hass.Live) (needs, error) {
	areas, floors, devices, entities, err := live.Registries(ctx)
	if err != nil {
		return needs{}, onScreen("Home Assistant would not list its rooms.")
	}
	plan, ids := planRooms(areas, floors, devices, entities)
	r.mu.Lock()
	r.plan = plan
	r.mu.Unlock()
	return needs{entities: ids, precision: hass.Precisions(entities), listing: entities}, nil
}

// sections is a section a room: its name and climate over its tiles.
func (r *roomsSource) sections(l look) []Section {
	r.mu.Lock()
	plan := r.plan
	r.mu.Unlock()
	var out []Section
	for _, p := range plan {
		head := Block{Heading: p.name, Right: climateOf(l.states[p.temp], l.states[p.humidity])}
		var tiles []Tile
		for _, id := range p.entities {
			e, ok := l.states[id]
			if !ok {
				continue
			}
			if t, keep := tileOf(e, p.name, l.precision, l.ha); keep {
				tiles = append(tiles, t)
			}
		}
		if len(tiles) == 0 && head.Right == "" {
			continue
		}
		sec := Section{Blocks: []Block{head}}
		if len(tiles) > 0 {
			sec.Blocks = append(sec.Blocks, Block{Tiles: tiles})
		}
		out = append(out, sec)
	}
	return out
}

// planRooms decides which entities go in which room: an entity's own area, or else its device's.
// Rooms go by floor, top floor first as Home Assistant lists them, then by name.
func planRooms(areas []hass.Area, floors []hass.Floor, devices []hass.Device, entities []hass.Registered) ([]plannedRoom, []string) {
	deviceArea := map[string]string{}
	for _, d := range devices {
		deviceArea[d.ID] = d.Area
	}
	level := map[string]int{}
	for _, f := range floors {
		if f.Level != nil {
			level[f.ID] = *f.Level
		}
	}
	inArea := map[string][]string{}
	for _, e := range entities {
		if e.Hidden || e.Category != nil {
			continue
		}
		domain, _, _ := strings.Cut(e.ID, ".")
		if !slices.Contains(shown, domain) {
			continue
		}
		area := e.Area
		if area == "" {
			area = deviceArea[e.Device]
		}
		if area != "" {
			inArea[area] = append(inArea[area], e.ID)
		}
	}
	slices.SortFunc(areas, func(a, b hass.Area) int {
		if c := cmp.Compare(level[b.Floor], level[a.Floor]); c != 0 {
			return c
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	var plan []plannedRoom
	var ids []string
	for _, a := range areas {
		ents := inArea[a.ID]
		if len(ents) == 0 && a.Temp == "" {
			continue
		}
		slices.SortFunc(ents, func(x, y string) int {
			dx, _, _ := strings.Cut(x, ".")
			dy, _, _ := strings.Cut(y, ".")
			if c := cmp.Compare(slices.Index(shown, dx), slices.Index(shown, dy)); c != 0 {
				return c
			}
			return cmp.Compare(x, y)
		})
		plan = append(plan, plannedRoom{name: a.Name, temp: a.Temp, humidity: a.Humidity, entities: ents})
		ids = append(ids, ents...)
		for _, extra := range []string{a.Temp, a.Humidity} {
			if extra != "" {
				ids = append(ids, extra)
			}
		}
	}
	return plan, ids
}

// tileOf is how one entity looks as a tile, and whether it is worth one: a binary sensor only
// when it says whether something is open.
func tileOf(e hass.LiveEntity, room string, precision map[string]int, ha *haLook) (Tile, bool) {
	domain, _, _ := strings.Cut(e.ID, ".")
	class, _ := e.Attrs["device_class"].(string)
	if domain == "binary_sensor" && !openings[class] {
		return Tile{}, false
	}
	return describeIn(e, nameOf(e, room), precision, ha), true
}

// describe is how any entity looks as a tile: its icon, its name, and its state in words, with the
// tap that suits it. Locks and thermostats get none: a tap is too easy to make by accident for a
// front door, and a thermostat wants more than on and off (the screen opens its sheet instead).
// precision is each entity's display precision from Home Assistant's registry, nil when unknown.
func describe(e hass.LiveEntity, name string, precision map[string]int) Tile {
	return describeIn(e, name, precision, nil)
}

// describeIn is describe with Home Assistant's own icons and state words to take first, where it has
// them (haLook, #760); nil for the device's own alone.
func describeIn(e hass.LiveEntity, name string, precision map[string]int, ha *haLook) Tile {
	domain, _, _ := strings.Cut(e.ID, ".")
	class, _ := e.Attrs["device_class"].(string)
	t := Tile{Entity: e.ID, Name: name}
	on := e.State == "on" || e.State == "open" || e.State == "opening" || e.State == "playing" ||
		e.State == "unlocked" || e.State == "heat" || e.State == "cool" || e.State == "heat_cool" || e.State == "home"
	t.On = on
	toggle := func(service string) *Action { return &Action{Entity: e.ID, Service: service} }
	switch domain {
	case "light":
		t.Value, t.Tap = onOff(e, domain, class, ha), toggle("light.toggle")
		if on {
			if b, ok := e.Attrs["brightness"].(float64); ok {
				t.Value = fmt.Sprintf("%s · %d%%", t.Value, int(math.Round(b/255*100)))
			}
		}
	case "switch", "input_boolean", "siren", "automation":
		t.Value, t.Tap = onOff(e, domain, class, ha), toggle(domain+".toggle")
	case "fan":
		// Worded like a light's brightness: the speed is what a running fan's tile is looked at for,
		// and its bar already shows it. fanNow has a percentage only while the fan is on, so a fan
		// that is off reads "Off", and one with no speeds just "On".
		t.Value, t.Tap = onOff(e, domain, class, ha), toggle("fan.toggle")
		if n := fanNow(e); n.HasSpeed && n.Percentage > 0 {
			t.Value = fmt.Sprintf("%s · %d%%", t.Value, int(math.Round(n.Percentage)))
		}
	case "cover":
		t.Value, t.Tap = stateWord(e, domain, class, ha), toggle("cover.toggle")
		if p, ok := e.Attrs["current_position"].(float64); ok && e.State == "open" && p < 100 {
			t.Value = fmt.Sprintf("%s · %d%%", t.Value, int(p))
		}
	case "climate":
		t.Value = climateValue(e, ha)
	case "media_player":
		t.Value = stateWord(e, domain, class, ha)
		// Idle too: Music Assistant stops a group it cannot pause, and a play then takes its queue up
		// again (transportTo); a speaker with nothing to go on simply does nothing.
		if e.State == "playing" || e.State == "paused" || e.State == "idle" {
			t.Tap = toggle("media_player.media_play_pause")
		}
		t.On = e.State == "playing"
		if title, _ := e.Attrs["media_title"].(string); title != "" && e.State == "playing" {
			t.Value = title
		}
	case "lock":
		t.Value = stateWord(e, domain, class, ha)
		t.On = e.State != "locked"
	case "vacuum":
		// A tap opens the vacuum sheet rather than starting or docking the robot directly.
		t.Value = stateWord(e, domain, class, ha)
		t.On = e.State == "cleaning"
	case "binary_sensor":
		// Home Assistant's words for the class or the integration's key ("Not charging", "OK"), then the
		// device's own for the classes it knows.
		if w, ok := ha.word(e, domain, class); ok {
			t.Value = w
		} else {
			t.Value = binaryWords(class, e.State == "on")
		}
	case "scene", "script", "button", "input_button":
		t.Value = say(map[string]string{"scene": "tile_scene", "script": "tile_script", "button": "tile_button", "input_button": "tile_input_button"}[domain])
		service := map[string]string{"scene": "scene.turn_on", "script": "script.turn_on", "button": "button.press", "input_button": "input_button.press"}[domain]
		t.Tap, t.On = toggle(service), false
	case "weather":
		// As the clock says it: the words, and the temperature when there is one.
		cond, temp := weatherNow(e)
		t.Value = cond
		if temp != "" {
			if t.Value != "" {
				t.Value += " · " + temp
			} else {
				t.Value = temp
			}
		}
		t.On = false
	case "sensor", "input_number", "number", "counter":
		t.Value = e.State
		f, err := strconv.ParseFloat(e.State, 64)
		if w, ok := ha.word(e, domain, class); ok && err != nil {
			// A state in words, an enum sensor's option: as Home Assistant says it ("No risk", not
			// no_risk). A number is never looked up, and keeps its unit below.
			t.Value = w
		} else if dp, ok := precision[e.ID]; ok && err == nil {
			// The owner's precision, or the integration's, as Home Assistant's own cards show it:
			// a price to the tenth of a cent is no use rounded to the dime.
			t.Value = fixed(f, dp)
		} else if err == nil && strings.Contains(e.State, ".") {
			// With no precision set, two places are more than a glance wants; one is kept where the
			// number is small.
			t.Value = trimNumber(f)
		}
		if unit, _ := e.Attrs["unit_of_measurement"].(string); unit != "" {
			t.Value += " " + unit
		}
		t.On = false
	default:
		// A vacuum's "Docked", a person's "Away", a select's option: Home Assistant's words first (stateWord).
		t.Value = stateWord(e, domain, class, ha)
	}
	t.Adjust = adjustOf(e, domain)
	if e.State == "unavailable" || e.State == "unknown" {
		t.Value, t.Gone, t.On, t.Tap, t.Adjust = gone(e.State), true, false, nil, nil
	}
	// The state's own icon first, then Home Assistant's for the entity (haLook), then the device's table.
	if own, _ := e.Attrs["icon"].(string); own == "" {
		t.Icon = ha.icon(e, domain, class)
	}
	if t.Icon == "" {
		t.Icon = iconOf(e, domain, class, t.On)
	}
	return t
}

// binaryWords is a binary sensor's state as its kind says it, in the screen's language: the catalog's
// words for it, Tessera's where they mean the same.
func binaryWords(class string, on bool) string {
	words := map[string][2]string{
		"door": {"tessera_open", "tessera_closed"}, "window": {"tessera_open", "tessera_closed"},
		"garage_door": {"tessera_open", "tessera_closed"}, "opening": {"tessera_open", "tessera_closed"},
		"lock": {"tessera_unlocked", "tessera_locked"}, "motion": {"tessera_detected", "tessera_clear"},
		"occupancy": {"tessera_detected", "tessera_clear"}, "presence": {"tessera_home", "tessera_away"},
		"moisture": {"tessera_wet", "tessera_dry"}, "smoke": {"tessera_detected", "tessera_clear"},
		"battery": {"tessera_low", "tessera_normal"}, "connectivity": {"tessera_connected", "tessera_disconnected"},
		"problem": {"tessera_problem", "tessera_ok"}, "plug": {"tile_plugged_in", "tile_unplugged"},
		"power": {"tessera_on", "tessera_off"},
	}
	w, ok := words[class]
	if !ok {
		w = [2]string{"tessera_on", "tessera_off"}
	}
	if on {
		return say(w[0])
	}
	return say(w[1])
}

// shownNumber is a reading with the decimals Home Assistant shows the entity's number with, or as
// trimNumber has it when it has no display precision.
func shownNumber(f float64, precision map[string]int, id string) string {
	if dp, ok := precision[id]; ok {
		return fixed(f, dp)
	}
	return trimNumber(f)
}

// fixed is f with exactly dp decimals, rounded as Home Assistant's frontend rounds it
// (Intl.NumberFormat): to the nearest, and a value exactly halfway away from zero. strconv rounds
// the halfway value to even instead, so 2.5 with none would read 2 where the browser reads 3. Only a
// float that is exactly halfway is affected, and big.Float tells which is without rounding of its own.
func fixed(f float64, dp int) string {
	dp = min(dp, 15) // more than a float64 holds; Home Assistant offers no more than six
	s := strconv.FormatFloat(f, 'f', dp, 64)
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return s
	}
	scaled := new(big.Float).SetPrec(256).SetFloat64(math.Abs(f))
	scaled.Mul(scaled, new(big.Float).SetPrec(256).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(dp)), nil)))
	whole, _ := scaled.Int(nil)
	frac := new(big.Float).SetPrec(256).Sub(scaled, new(big.Float).SetPrec(256).SetInt(whole))
	if frac.Cmp(big.NewFloat(0.5)) != 0 {
		return s
	}
	digits := whole.Add(whole, big.NewInt(1)).String()
	if dp > 0 {
		if len(digits) <= dp {
			digits = strings.Repeat("0", dp-len(digits)+1) + digits
		}
		digits = digits[:len(digits)-dp] + "." + digits[len(digits)-dp:]
	}
	if f < 0 {
		digits = "-" + digits
	}
	return digits
}

func trimNumber(f float64) string {
	switch {
	case math.Abs(f) >= 100:
		return fmt.Sprintf("%.0f", f)
	default:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", f), "0"), ".")
	}
}

// nameOf is the entity's name without the room's in front of it: in the Kitchen, "Kitchen ceiling
// light" is the ceiling light.
func nameOf(e hass.LiveEntity, room string) string {
	name, _ := e.Attrs["friendly_name"].(string)
	if name == "" {
		_, name, _ = strings.Cut(e.ID, ".")
	}
	return withoutRoom(name, room)
}

// withoutRoom is name without room in front of it, its first letter made a capital: under Kitchen,
// "Kitchen ceiling light" is "Ceiling light". Only a whole word or words: "Kitchenette light" stays
// as it is, and so does a name that is nothing but the room.
func withoutRoom(name, room string) string {
	if room == "" || len(name) <= len(room)+1 || !strings.EqualFold(name[:len(room)], room) ||
		!strings.ContainsRune(" -:", rune(name[len(room)])) {
		return name
	}
	rest := strings.TrimLeft(name[len(room):], " -:")
	if rest == "" {
		return name
	}
	r, size := utf8.DecodeRuneInString(rest)
	return string(unicode.ToUpper(r)) + rest[size:]
}

// title is a name made readable: its underscores spaces, its first letter a capital, "heat_cool" as
// "Heat cool".
func title(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "_", " ")
	r, n := utf8.DecodeRuneInString(s) // the first letter, not the first byte: "été" is "Été"
	return string(unicode.ToUpper(r)) + s[n:]
}

// climateValue is a thermostat's tile in words: the temperature where it is, then what it does, as
// "21° · Heat to 22°". A preset it is on takes the mode's place, as it is what sets the target then:
// a Wiser room boosted reads "21° · Boost 42m to 23°", an eco one "21° · Eco to 18°". ha gives Home
// Assistant's own words for the preset where it has them; nil for the preset as it is named.
func climateValue(e hass.LiveEntity, ha *haLook) string {
	unit := "°"
	cur, hasCur := e.Attrs["current_temperature"].(float64)
	target, hasTarget := e.Attrs["temperature"].(float64)
	var parts []string
	if hasCur {
		parts = append(parts, fmt.Sprintf("%.0f%s", cur, unit))
	}
	what := climateWord(e, e.State, ha)
	if p, _ := e.Attrs["preset_mode"].(string); p != "" && p != "none" && e.State != "off" {
		what = title(p)
		if w, ok := ha.attrWord(e, "climate", "preset_mode", p); ok {
			what = w
		}
	}
	switch {
	case e.State == "off":
		parts = append(parts, climateWord(e, "off", ha))
	case hasTarget:
		parts = append(parts, fmt.Sprintf(say("tile_mode_to"), what, fmt.Sprintf("%.0f%s", target, unit)))
	default:
		parts = append(parts, what)
	}
	return strings.Join(parts, " · ")
}

// climateOf is a room's temperature and humidity, as its header shows them.
func climateOf(temp, humidity hass.LiveEntity) string {
	var parts []string
	if v := number(temp.State); v != "" {
		parts = append(parts, v+"°")
	}
	if v := number(humidity.State); v != "" {
		parts = append(parts, v+"%")
	}
	return strings.Join(parts, "  ")
}

// number is s as a whole number, or nothing when s is not a number from end to end: "192.168.1.20" and
// "2026.12.4" are text.
func number(s string) string {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%.0f", f)
}

// iconOf is the entity's own icon, or the one Home Assistant would pick for its kind and state.
func iconOf(e hass.LiveEntity, domain, class string, on bool) string {
	if icon, _ := e.Attrs["icon"].(string); icon != "" {
		return icon
	}
	pick := func(onIcon, offIcon string) string {
		if on {
			return onIcon
		}
		return offIcon
	}
	switch domain {
	case "light":
		return pick("lightbulb", "lightbulb-outline")
	case "switch", "input_boolean":
		if class == "outlet" {
			return pick("power-plug", "power-plug-off")
		}
		return pick("toggle-switch", "toggle-switch-off-outline")
	case "fan":
		return pick("fan", "fan-off")
	case "cover":
		switch class {
		case "garage":
			return pick("garage-open", "garage")
		case "door", "gate":
			return pick("door-open", "door-closed")
		case "blind", "shade", "curtain":
			return pick("blinds-open", "blinds")
		}
		return pick("window-shutter-open", "window-shutter")
	case "climate":
		return "thermostat"
	case "media_player":
		if class == "tv" {
			return "television"
		}
		return pick("speaker-play", "speaker")
	case "lock":
		return pick("lock-open-variant", "lock")
	case "binary_sensor":
		switch class {
		case "window":
			return pick("window-open", "window-closed")
		case "garage_door":
			return pick("garage-open", "garage")
		case "motion", "occupancy", "presence":
			return pick("motion-sensor", "motion-sensor-off")
		case "moisture":
			return pick("water", "water-off")
		case "smoke":
			return pick("smoke-detector-alert", "smoke-detector")
		case "door", "opening", "":
			return pick("door-open", "door-closed")
		}
		return pick("checkbox-marked-circle", "checkbox-blank-circle-outline")
	case "sensor":
		switch class {
		case "temperature":
			return "thermometer"
		case "humidity":
			return "water-percent"
		case "battery":
			return "battery"
		case "power", "energy":
			return "flash"
		case "illuminance":
			return "brightness-5"
		}
		return "eye"
	case "scene":
		return "palette"
	case "script":
		return "script-text"
	case "automation":
		return "robot"
	case "person":
		return "account"
	case "weather":
		return WeatherIcon(e.State)
	case "button", "input_button":
		return "gesture-tap-button"
	case "input_number", "number", "counter":
		return "ray-vertex"
	case "siren":
		return "bullhorn"
	}
	return "help-circle-outline"
}

// volumeSet is MediaPlayerEntityFeature.VOLUME_SET.
const volumeSet = 4

// adjustOf is the level a finger sliding along the entity's tile sets, if it has one: a light that
// dims, a cover that stops part way, a thermostat's temperature, a fan's speed, a media player's volume.
func adjustOf(e hass.LiveEntity, domain string) *Adjust {
	switch domain {
	case "light":
		modes, _ := e.Attrs["supported_color_modes"].([]any)
		dims := len(modes) == 0 && e.Attrs["brightness"] != nil
		for _, m := range modes {
			if m != "onoff" {
				dims = true
			}
		}
		if !dims {
			return nil
		}
		v := 0.0
		if b, ok := e.Attrs["brightness"].(float64); ok && e.State == "on" {
			v = b / 255 * 100
		}
		return &Adjust{Entity: e.ID, Kind: "brightness", Value: v, Min: 0, Max: 100, Step: 1}
	case "cover":
		p, ok := e.Attrs["current_position"].(float64)
		if !ok {
			return nil
		}
		return &Adjust{Entity: e.ID, Kind: "position", Value: p, Min: 0, Max: 100, Step: 1}
	case "climate":
		t, ok := e.Attrs["temperature"].(float64)
		if !ok {
			return nil
		}
		lo, hi, step := climateLimits(e, t)
		return &Adjust{Entity: e.ID, Kind: "temperature", Value: t, Min: lo, Max: hi, Step: step}
	case "fan":
		// A fan that takes a speed (set speed): a slide sets it, on the steps it says it takes.
		n := fanNow(e)
		if !n.HasSpeed {
			return nil
		}
		return &Adjust{Entity: e.ID, Kind: "speed", Value: n.Percentage, Min: 0, Max: 100, Step: n.Step}
	case "media_player":
		// Only a player that says its volume and takes one (MediaPlayerEntityFeature.VOLUME_SET): one
		// that is off says none, and a slide would set nothing anybody could see.
		vol, ok := e.Attrs["volume_level"].(float64)
		features, _ := e.Attrs["supported_features"].(float64)
		if !ok || int(features)&volumeSet == 0 {
			return nil
		}
		return &Adjust{Entity: e.ID, Kind: "volume", Value: vol * 100, Min: 0, Max: 100, Step: 1}
	}
	return nil
}
