//go:build !dot

package dashboard

import (
	"encoding/json"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// compileRooms compiles a sections view's sections as rooms, as load does with Dashboard as Rooms.
func compileRooms(t *testing.T, view string) *lovelaceSource {
	t.Helper()
	var v raw
	if err := json.Unmarshal([]byte(view), &v); err != nil {
		t.Fatal(err)
	}
	l := &lovelaceSource{}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	for _, s := range v["sections"].([]any) {
		if _, r := c.section(s.(raw), true); r != nil {
			l.roomNodes = append(l.roomNodes, *r)
		}
	}
	return l
}

const officeView = `{"sections": [
  {"type": "grid", "cards": [
    {"type": "markdown", "content": "Only for the browser"},
    {"type": "heading", "heading": "Office", "badges": [
      {"type": "entity", "entity": "sensor.env_office_temperature"},
      {"type": "entity", "entity": "sensor.env_office_humidity"},
      {"type": "entity", "entity": "binary_sensor.occupied_office_desk"},
      {"type": "entity", "entity": "scene.office_workbench_light", "icon": "mdi:theme-light-dark", "tap_action": {"action": "toggle"}},
      {"type": "entity", "entity": "scene.office_picture_accent", "icon": "mdi:account-outline", "tap_action": {"action": "toggle"}}
    ]},
    {"type": "tile", "entity": "light.overhead_office"},
    {"type": "tile", "entity": "light.office_desk", "name": "Desk"},
    {"type": "sensor", "entity": "sensor.env_office_temperature"},
    {"type": "grid", "cards": [
      {"type": "tile", "entity": "scene.office_workbench_light"},
      {"type": "tile", "entity": "light.overhead_office"},
      {"type": "markdown", "content": "left out"}
    ]},
    {"type": "grid", "cards": [{"type": "tile", "entity": "light.office_desk"}]}
  ]},
  {"type": "grid", "cards": [{"type": "tile", "entity": "light.overhead_office"}]},
  {"type": "grid", "cards": [{"type": "heading", "heading": "Bedroom"}]}
]}`

var officeStates = map[string]hass.LiveEntity{
	"sensor.env_office_temperature": {ID: "sensor.env_office_temperature", State: "19.9",
		Attrs: map[string]any{"unit_of_measurement": "°C", "device_class": "temperature", "friendly_name": "Office temperature"}},
	"sensor.env_office_humidity": {ID: "sensor.env_office_humidity", State: "54",
		Attrs: map[string]any{"unit_of_measurement": "%", "device_class": "humidity"}},
	"binary_sensor.occupied_office_desk": {ID: "binary_sensor.occupied_office_desk", State: "off",
		Attrs: map[string]any{"device_class": "occupancy"}},
	"scene.office_workbench_light": {ID: "scene.office_workbench_light", State: "2026-12-19T08:00:00+00:00",
		Attrs: map[string]any{"friendly_name": "Workbench light"}},
	"scene.office_picture_accent": {ID: "scene.office_picture_accent", State: "unknown", Attrs: map[string]any{}},
	"light.overhead_office": {ID: "light.overhead_office", State: "on",
		Attrs: map[string]any{"friendly_name": "Office Overhead", "brightness": 166.0, "supported_color_modes": []any{"brightness"}}},
	"light.office_desk": {ID: "light.office_desk", State: "off", Attrs: map[string]any{"friendly_name": "Office desk lamp"}},
}

func officeLook() look {
	return look{states: officeStates, rendered: map[int]string{}, history: map[string][]point{}, pictures: map[string]shot{}}
}

// A section with a heading is a room: its badges split into sensors and modes by whether they do
// anything, its own tiles are the big ones, its first grid the small ones, and the rest (a markdown
// card, a graph, a second grid) is left out. A section with no heading is no room; one with nothing
// but a heading is an empty room.
func TestASectionWithAHeadingIsARoom(t *testing.T) {
	rooms := compileRooms(t, officeView).rooms(officeLook())
	if len(rooms) != 2 || rooms[0].Name != "Office" || rooms[1].Name != "Bedroom" {
		t.Fatalf("rooms %+v", rooms)
	}
	r := rooms[0]
	if len(r.Sensors) != 3 || len(r.Modes) != 2 {
		t.Fatalf("sensors %+v modes %+v", r.Sensors, r.Modes)
	}
	if v := r.Sensors[0].Value; !strings.Contains(v, "19.9") {
		t.Errorf("the temperature reads %q", v)
	}
	for _, s := range r.Sensors {
		if s.Tap != nil || s.Icon == "" || s.Value == "" {
			t.Errorf("sensor %+v: wants an icon and words, and no tap", s)
		}
	}
	// The scenes: a toggle turns a scene on, the badge's own icon shown.
	if m := r.Modes[0]; m.Tap == nil || m.Tap.Service != "scene.turn_on" || m.Tap.Entity != "scene.office_workbench_light" ||
		m.Icon != "mdi:theme-light-dark" || m.On {
		t.Errorf("first mode %+v (tap %+v)", m, m.Tap)
	}
	if len(r.Big) != 2 || r.Big[0].Name != "Overhead" || r.Big[0].Adjust == nil || r.Big[1].Name != "Desk" {
		t.Fatalf("big %+v", r.Big)
	}
	if len(r.Small) != 2 || r.Small[0].Entity != "scene.office_workbench_light" || r.Small[1].Entity != "light.overhead_office" {
		t.Fatalf("small %+v", r.Small)
	}
	if b := rooms[1]; len(b.Sensors)+len(b.Modes)+len(b.Big)+len(b.Small) != 0 {
		t.Errorf("an empty room has %+v", b)
	}
}

// A badge is a mode when any of its tap, hold or double tap does something, as Home Assistant draws
// it as a button then; the default for all three is none. Only a tap does anything here yet, and
// more-info, which has no sheet here, does nothing. Badges under the older entities key come after
// the badges, as Home Assistant moves them.
func TestABadgeIsAModeWhenItDoesSomething(t *testing.T) {
	l := compileRooms(t, `{"sections": [{"cards": [{"type": "heading", "heading": "Office",
	  "badges": [
	    {"type": "entity", "entity": "light.office_desk"},
	    {"type": "entity", "entity": "light.office_desk", "tap_action": {"action": "none"}},
	    {"type": "entity", "entity": "light.office_desk", "hold_action": {"action": "toggle"}},
	    {"type": "entity", "entity": "light.office_desk", "tap_action": {"action": "more-info"}},
	    {"type": "button", "icon": "mdi:power", "tap_action": {"action": "perform-action", "perform_action": "script.all_off"}}
	  ],
	  "entities": ["sensor.env_office_humidity"]}]}]}`)
	r := l.rooms(officeLook())[0]
	if len(r.Sensors) != 3 || r.Sensors[2].Entity != "sensor.env_office_humidity" {
		t.Fatalf("sensors %+v", r.Sensors)
	}
	if len(r.Modes) != 3 {
		t.Fatalf("modes %+v", r.Modes)
	}
	if r.Modes[0].Tap != nil || r.Modes[1].Tap != nil {
		t.Errorf("a hold alone, or more-info, is a mode with no tap: %+v %+v", r.Modes[0].Tap, r.Modes[1].Tap)
	}
	if b := r.Modes[2]; b.Tap == nil || b.Tap.Service != "script.all_off" || b.Icon != "mdi:power" {
		t.Errorf("a button %+v (tap %+v)", b, b.Tap)
	}
}

// A badge shows what Home Assistant's would: its state unless its content (or, before content,
// show_state and state_content) says otherwise, and its icon unless show_icon is false. A button
// shows its text, and an icon only when it has one.
func TestABadgeShowsItsWords(t *testing.T) {
	l := compileRooms(t, `{"sections": [{"cards": [{"type": "heading", "heading": "Office",
	  "badges": [
	    {"type": "entity", "entity": "light.office_desk", "show_state": false},
	    {"type": "entity", "entity": "light.office_desk", "content": "name"},
	    {"type": "entity", "entity": "light.office_desk", "content": ["name", "state"], "name": "Lamp"},
	    {"type": "entity", "entity": "light.office_desk", "state_content": ["name"], "show_icon": false},
	    {"type": "entity", "entity": "light.office_desk", "content": []},
	    {"type": "button", "text": "Away"}
	  ]}]}]}`)
	r := l.rooms(officeLook())[0]
	var got []string
	for _, s := range r.Sensors {
		got = append(got, s.Value+"|"+s.Icon)
	}
	want := []string{"|lightbulb-outline", "Office desk lamp|lightbulb-outline", "Lamp · Off|lightbulb-outline", "Office desk lamp|",
		"|lightbulb-outline", "Away|"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("badges show %q, want %q", got, want)
	}
}

// A badge's visibility hides it, and a section's hides its room, as in Home Assistant: a CO₂ level
// shown only while it is high, a room shown only to some screens.
func TestRoomAndBadgeVisibility(t *testing.T) {
	l := compileRooms(t, `{"sections": [
	  {"cards": [{"type": "heading", "heading": "Office", "badges": [
	    {"type": "entity", "entity": "sensor.env_office_humidity",
	     "visibility": [{"condition": "numeric_state", "entity": "sensor.env_office_humidity", "above": 60}]},
	    {"type": "entity", "entity": "sensor.env_office_temperature"}]}]},
	  {"visibility": [{"condition": "state", "entity": "light.office_desk", "state": "on"}],
	   "cards": [{"type": "heading", "heading": "Desk"}]}]}`)
	rooms := l.rooms(officeLook())
	if len(rooms) != 1 || len(rooms[0].Sensors) != 1 || rooms[0].Sensors[0].Entity != "sensor.env_office_temperature" {
		t.Fatalf("rooms %+v", rooms)
	}
	states := map[string]hass.LiveEntity{}
	for k, v := range officeStates {
		states[k] = v
	}
	states["sensor.env_office_humidity"] = hass.LiveEntity{ID: "sensor.env_office_humidity", State: "64", Attrs: map[string]any{}}
	states["light.office_desk"] = hass.LiveEntity{ID: "light.office_desk", State: "on", Attrs: map[string]any{}}
	lk := officeLook()
	lk.states = states
	rooms = l.rooms(lk)
	if len(rooms) != 2 || len(rooms[0].Sensors) != 2 {
		t.Fatalf("with the humidity high and the desk lamp on: %+v", rooms)
	}
}

// A section's background comes with its room: its color and opacity, the opacity 50% when not given,
// none for one without, and the theme's color for primary or accent; one it cannot read is none.
func TestASectionsBackgroundComesWithItsRoom(t *testing.T) {
	l := compileRooms(t, `{"sections": [
	  {"background": {"color": "deep-orange", "opacity": 30}, "cards": [{"type": "heading", "heading": "Orange"}]},
	  {"background": {"color": "#204060"}, "cards": [{"type": "heading", "heading": "Hex"}]},
	  {"background": true, "cards": [{"type": "heading", "heading": "Plain"}]},
	  {"background": {"color": "primary"}, "cards": [{"type": "heading", "heading": "Theme"}]},
	  {"background": {"color": "nonsense"}, "cards": [{"type": "heading", "heading": "Unread"}]},
	  {"cards": [{"type": "heading", "heading": "None"}]}]}`)
	rooms := l.rooms(officeLook())
	want := []RoomBackground{
		{Set: true, Color: haColors["deep-orange"], Opacity: 0.3},
		{Set: true, Color: color.RGBA{0x20, 0x40, 0x60, 255}, Opacity: 0.5},
		{Set: true, Opacity: 0.5},
		{Set: true, Accent: true, Opacity: 0.5},
		{}, {},
	}
	if len(rooms) != len(want) {
		t.Fatalf("rooms %d, want %d", len(rooms), len(want))
	}
	for i, w := range want {
		if rooms[i].Background != w {
			t.Errorf("%s: %+v, want %+v", rooms[i].Name, rooms[i].Background, w)
		}
	}
}

// A tile Home Assistant hides is not there on the device either, among the big tiles or the small
// ones: by an entity's state, or by the time of day.
func TestAHiddenTileIsNotThere(t *testing.T) {
	l := compileRooms(t, `{"sections": [{"cards": [
	  {"type": "heading", "heading": "Living Room"},
	  {"type": "tile", "entity": "light.overhead_office"},
	  {"type": "tile", "entity": "light.office_desk",
	   "visibility": [{"condition": "state", "entity": "light.office_desk", "state": "on"}]},
	  {"type": "grid", "cards": [
	    {"type": "tile", "entity": "scene.office_workbench_light"},
	    {"type": "button", "entity": "script.bedtime_snack", "name": "Bedtime Snack",
	     "visibility": [{"condition": "time", "after": "19:00", "before": "23:00"}]}]}]}]}`)
	lk := officeLook()
	lk.now = time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	rooms := l.rooms(lk)
	if len(rooms) != 1 || len(rooms[0].Big) != 1 || len(rooms[0].Small) != 1 {
		t.Fatalf("at noon with the desk lamp off: %+v", rooms)
	}
	states := map[string]hass.LiveEntity{}
	for k, v := range officeStates {
		states[k] = v
	}
	states["light.office_desk"] = hass.LiveEntity{ID: "light.office_desk", State: "on", Attrs: map[string]any{}}
	lk.states = states
	lk.now = time.Date(2026, 12, 20, 20, 0, 0, 0, time.Local)
	rooms = l.rooms(lk)
	if len(rooms[0].Big) != 2 || len(rooms[0].Small) != 2 || rooms[0].Small[1].Name != "Bedtime Snack" {
		t.Fatalf("in the evening with the desk lamp on: big %+v small %+v", rooms[0].Big, rooms[0].Small)
	}
}

// The room the page starts on is the device's own: the area Home Assistant has the device with this
// device's address in, matched to a heading ignoring case and punctuation. A stale entry with the same
// address and no area does not hide the real one.
func TestTheDevicesOwnRoomIsHere(t *testing.T) {
	areas := []hass.Area{{ID: "office", Name: "Office"}, {ID: "living_room", Name: "Living-room"}}
	devices := []hass.Device{
		{ID: "stale", Connections: [][]string{{"mac", "aa:bb:cc:00:11:22"}}},
		{ID: "other", Area: "office", Connections: [][]string{{"mac", "11:11:11:11:11:11"}}},
		{ID: "spot", Area: "living_room", Connections: [][]string{{"mac", "AA:BB:CC:00:11:22"}}},
	}
	here := areaOf(areas, devices, "aa:bb:cc:00:11:22")
	if here != "Living-room" {
		t.Fatalf("this device is in %q", here)
	}
	if areaOf(areas, devices, "") != "" || areaOf(areas, devices, "99:99:99:99:99:99") != "" {
		t.Error("an unknown address has an area")
	}
	l := compileRooms(t, `{"sections": [
	  {"cards": [{"type": "heading", "heading": "Office"}]},
	  {"cards": [{"type": "heading", "heading": "Living Room"}]}]}`)
	l.here = here
	rooms := l.rooms(officeLook())
	if rooms[0].Here || !rooms[1].Here {
		t.Errorf("here: %v %v", rooms[0].Here, rooms[1].Here)
	}
	if sameName("", "") || !sameName("Living Room", "living_room") || sameName("Office", "Office 2") {
		t.Error("sameName")
	}
}

// A section read as a room is compiled once: what its cards ask of Home Assistant (a template, a
// forecast, a picture) is asked once, as it is with the cards layout alone.
func TestASectionReadAsARoomAsksOnce(t *testing.T) {
	var sm raw
	if err := json.Unmarshal([]byte(`{"type": "grid", "cards": [
	  {"type": "heading", "heading": "{{ 'Office' }}"},
	  {"type": "tile", "entity": "light.desk"},
	  {"type": "grid", "cards": [
	    {"type": "tile", "entity": "light.lamp"},
	    {"type": "weather-forecast", "entity": "weather.home", "forecast_type": "daily"},
	    {"type": "picture", "image": "/local/office.jpg"}
	  ]}
	]}`), &sm); err != nil {
		t.Fatal(err)
	}
	asked := func(asRooms bool) needs {
		c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
		nodes, r := c.section(sm, asRooms)
		if len(nodes) == 0 || (r != nil) != asRooms {
			t.Fatalf("asRooms %v: %d cards, room %v", asRooms, len(nodes), r)
		}
		return c.need
	}
	cards, rooms := asked(false), asked(true)
	if len(rooms.templates) != len(cards.templates) || len(rooms.forecasts) != len(cards.forecasts) ||
		len(rooms.pictures) != len(cards.pictures) {
		t.Errorf("as rooms: %d templates, %d forecasts, %d pictures; as cards %d, %d, %d",
			len(rooms.templates), len(rooms.forecasts), len(rooms.pictures),
			len(cards.templates), len(cards.forecasts), len(cards.pictures))
	}
	if len(cards.templates) != 1 || len(cards.forecasts) != 1 || len(cards.pictures) != 1 {
		t.Errorf("as cards: %d templates, %d forecasts, %d pictures, want one of each",
			len(cards.templates), len(cards.forecasts), len(cards.pictures))
	}
}
