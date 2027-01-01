//go:build !dot

package dashboard

import (
	"encoding/json"
	"image/color"
	"reflect"
	"strconv"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

const sampleView = `{
  "badges": ["person.alex"],
  "sections": [
    {"type": "grid", "cards": [
      {"type": "heading", "heading": "Kitchen"},
      {"type": "tile", "entity": "light.counter", "name": "Counter"},
      {"type": "tile", "entity": "switch.kettle", "tap_action": {"action": "none"}}
    ]},
    {"type": "grid", "cards": [
      {"type": "entities", "title": "Doors", "entities": ["binary_sensor.back_door", {"type": "section", "label": "Garage"}, {"entity": "cover.garage", "name": "Big door"}, "switch.kettle"]},
      {"type": "conditional", "conditions": [{"entity": "light.counter", "state": "on"}], "card": {"type": "markdown", "content": "The counter is **on**"}}
    ]},
    {"type": "grid", "cards": [
      {"type": "custom:mushroom-template-card", "entity": "light.counter", "primary": "{{ states('sensor.temp') }}°", "secondary": "Inside"},
      {"type": "button", "name": "Movie", "icon": "mdi:movie", "tap_action": {"action": "perform-action", "perform_action": "scene.turn_on", "target": {"entity_id": "scene.movie"}}},
      {"type": "custom:weather-radar-card"},
      {"type": "sensor", "entity": "sensor.temp", "hours_to_show": 12},
      {"type": "gauge", "entity": "sensor.cpu", "severity": {"green": 0, "yellow": 50, "red": 80}},
      {"type": "picture-entity", "entity": "camera.porch"}
    ]}
  ]}`

func compileSample(t *testing.T) (*lovelaceSource, needs) {
	var view raw
	if err := json.Unmarshal([]byte(sampleView), &view); err != nil {
		t.Fatal(err)
	}
	l := &lovelaceSource{}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	if b := c.badges(view["badges"]); b != nil {
		l.sects = append(l.sects, []node{b})
	}
	for _, s := range view["sections"].([]any) {
		l.sects = append(l.sects, c.cards(s.(raw)["cards"]))
	}
	return l, c.need
}

func TestADashboardBecomesSections(t *testing.T) {
	l, need := compileSample(t)
	if len(need.templates) != 1 || need.templates[0].vars["entity"] != "light.counter" {
		t.Fatalf("templates %+v", need.templates)
	}
	if need.graphs["sensor.temp"] != 12 || len(need.pictures) != 1 || need.pictures[0].camera != "camera.porch" {
		t.Fatalf("graphs %v pictures %+v", need.graphs, need.pictures)
	}
	states := map[string]hass.LiveEntity{
		"person.alex":             {ID: "person.alex", State: "home", Attrs: map[string]any{"friendly_name": "Alex"}},
		"light.counter":           {ID: "light.counter", State: "on", Attrs: map[string]any{}},
		"switch.kettle":           {ID: "switch.kettle", State: "off", Attrs: map[string]any{"friendly_name": "Kettle"}},
		"binary_sensor.back_door": {ID: "binary_sensor.back_door", State: "off", Attrs: map[string]any{"device_class": "door", "friendly_name": "Back door"}},
		"cover.garage":            {ID: "cover.garage", State: "closed", Attrs: map[string]any{"device_class": "garage"}},
		"sensor.temp":             {ID: "sensor.temp", State: "71.4", Attrs: map[string]any{"unit_of_measurement": "°F"}},
		"sensor.cpu":              {ID: "sensor.cpu", State: "62", Attrs: map[string]any{"unit_of_measurement": "%"}},
	}
	lk := look{states: states, rendered: map[int]string{need.templates[0].id: "71°"},
		history: map[string][]point{}, pictures: map[string]shot{}}
	secs := l.sections(lk)
	if len(secs) != 4 {
		t.Fatalf("%d sections, want 4", len(secs))
	}
	if b := secs[0].Blocks; len(b) != 1 || len(b[0].Tiles) != 1 {
		t.Errorf("badges %+v", b)
	}
	kitchen := secs[1].Blocks
	if len(kitchen) != 2 || kitchen[0].Heading != "Kitchen" || len(kitchen[1].Tiles) != 2 || kitchen[1].Tiles[1].Tap != nil {
		t.Errorf("kitchen %+v", kitchen)
	}
	doors := secs[2].Blocks
	if len(doors) != 3 || doors[0].Title != "Doors" || len(doors[0].Rows) != 1 || doors[1].Title != "Garage" ||
		len(doors[1].Rows) != 2 || !doors[1].Rows[1].Switch || doors[2].Text[0] != "The counter is on" {
		t.Errorf("doors %+v", doors)
	}
	last := secs[3].Blocks
	if len(last) != 4 {
		t.Fatalf("last section %+v", last)
	}
	tiles := last[0].Tiles
	if len(tiles) != 3 || tiles[0].Name != "71°" || tiles[1].Tap == nil || tiles[1].Tap.Data["entity_id"] != "scene.movie" ||
		tiles[2].Name != "Weather radar card" {
		t.Errorf("tiles %+v", tiles)
	}
	if g := last[1].Graph; g == nil || g.Value != "71.4 °F" || len(g.Points) != 0 {
		t.Errorf("graph %+v", g)
	}
	if g := last[2].Gauge; g == nil || g.Severity != "yellow" || g.Frac != 0.62 {
		t.Errorf("gauge %+v", g)
	}
	if p := last[3].Picture; p == nil || p.Image != nil {
		t.Errorf("picture %+v", p)
	}

	// With the light off, the conditional card goes.
	off := states["light.counter"]
	off.State = "off"
	states["light.counter"] = off
	for _, b := range l.sections(lk)[2].Blocks {
		if len(b.Text) > 0 {
			t.Error("a conditional card showed with its condition false")
		}
	}
}

func TestThemeColors(t *testing.T) {
	vars := map[string]string{}
	for k, v := range haDefault {
		vars[k] = v
	}
	for k, v := range map[string]string{
		"primary-background-color": "var(--catppuccin-mantle)", "catppuccin-mantle": "#241c17",
		"card-background-color": "rgb(42, 33, 28)", "primary-color": "var(--ha-color-primary-40)",
		"ha-color-primary-40": "rgb(214, 158, 110)", "ha-card-border-radius": "16px",
	} {
		vars[k] = v
	}
	th := themeOf(vars)
	if !th.Set || th.Background.R != 0x24 || th.Card.G != 33 || th.Accent.R != 214 || th.Radius != 16 {
		t.Errorf("theme %+v", th)
	}
}

func TestBuckets(t *testing.T) {
	if got := buckets(nil, 24, 10); got != nil {
		t.Errorf("no history: %v", got)
	}
}

// A card's visibility hides it as Home Assistant would: by state, by number, and by screen width,
// which on the device is the device's own.
func TestVisibility(t *testing.T) {
	var cards []any
	if err := json.Unmarshal([]byte(`[
	  {"type": "tile", "entity": "light.a", "visibility": [{"condition": "state", "entity": "light.a", "state": "on"}]},
	  {"type": "tile", "entity": "sensor.t", "visibility": [{"condition": "numeric_state", "entity": "sensor.t", "above": 70}]},
	  {"type": "tile", "entity": "switch.wide", "visibility": [{"condition": "screen", "media_query": "(min-width: 1024px)"}]},
	  {"type": "tile", "entity": "switch.who", "visibility": [{"condition": "user", "users": ["abc"]}]},
	  {"type": "tile", "entity": "switch.either", "visibility": [{"condition": "or", "conditions": [
	    {"condition": "state", "entity": "light.a", "state": "on"}, {"condition": "state", "entity": "switch.who", "state": "on"}]}]}
	]`), &cards); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	l := &lovelaceSource{sects: [][]node{c.cards(cards)}}
	lk := look{states: map[string]hass.LiveEntity{
		"light.a":  {ID: "light.a", State: "off", Attrs: map[string]any{}},
		"sensor.t": {ID: "sensor.t", State: "72", Attrs: map[string]any{}},
	}, width: 960}
	names := func() []string {
		var out []string
		for _, s := range l.sections(lk) {
			for _, b := range s.Blocks {
				for _, t := range b.Tiles {
					out = append(out, t.Name)
				}
			}
		}
		return out
	}
	if got := names(); len(got) != 2 || got[0] != "sensor.t" || got[1] != "switch.who" {
		t.Errorf("light off, 960 wide: %v", got)
	}
	lk.states["light.a"] = hass.LiveEntity{ID: "light.a", State: "on", Attrs: map[string]any{}}
	lk.width = 1280
	if got := names(); len(got) != 5 {
		t.Errorf("light on, 1280 wide: %v", got)
	}
}

// A state condition may name its entity as entity_id, the way automations write it and Home
// Assistant's own frontend reads it; an empty entity_id falls back to entity. One whose entity_id
// lists two entities names none to hold the card against, and is never met.
func TestVisibilityByEntityID(t *testing.T) {
	var cards []any
	if err := json.Unmarshal([]byte(`[
	  {"type": "tile", "entity": "switch.by_id", "visibility": [{"condition": "state", "entity_id": "light.a", "state": "on"}]},
	  {"type": "tile", "entity": "switch.by_number", "visibility": [{"condition": "numeric_state", "entity_id": ["sensor.t"], "above": 70}]},
	  {"type": "tile", "entity": "switch.empty_id", "visibility": [{"condition": "state", "entity_id": "", "entity": "light.a", "state": "on"}]},
	  {"type": "tile", "entity": "switch.two", "visibility": [{"condition": "state", "entity_id": ["light.a", "sensor.t"], "state": "on"}]}
	]`), &cards); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	l := &lovelaceSource{sects: [][]node{c.cards(cards)}}
	if !c.seen["light.a"] || !c.seen["sensor.t"] {
		t.Errorf("the entities named by entity_id are not followed: %v", c.need.entities)
	}
	lk := look{states: map[string]hass.LiveEntity{
		"light.a":  {ID: "light.a", State: "off", Attrs: map[string]any{}},
		"sensor.t": {ID: "sensor.t", State: "60", Attrs: map[string]any{}},
	}, width: 960}
	if got := tileNames(l, lk); len(got) != 0 {
		t.Errorf("light off, 60 degrees: %v, want nothing shown", got)
	}
	lk.states["light.a"] = hass.LiveEntity{ID: "light.a", State: "on", Attrs: map[string]any{}}
	lk.states["sensor.t"] = hass.LiveEntity{ID: "sensor.t", State: "72", Attrs: map[string]any{}}
	if got := tileNames(l, lk); len(got) != 3 || got[0] != "switch.by_id" || got[1] != "switch.by_number" || got[2] != "switch.empty_id" {
		t.Errorf("light on, 72 degrees: %v, want all but the one naming two entities", got)
	}
}

// A visibility condition that names no entity is about the card's own, as in Home Assistant, inside
// and/or/not too. A card with no entity of its own, a conditional card and a section have nothing to
// fall back to: their condition is never met, and what it hides stays hidden.
func TestVisibilityWithNoEntityIsTheCardsOwn(t *testing.T) {
	var cards []any
	if err := json.Unmarshal([]byte(`[
	  {"type": "tile", "entity": "switch.self", "visibility": [{"condition": "state", "state": "on"}]},
	  {"type": "tile", "entity": "sensor.self", "visibility": [{"condition": "numeric_state", "above": 70}]},
	  {"type": "tile", "entity": "switch.nested", "visibility": [{"condition": "and", "conditions": [{"condition": "state", "state": "on"}]}]},
	  {"type": "vertical-stack", "visibility": [{"condition": "state", "state": "on"}], "cards": [{"type": "tile", "entity": "switch.inner"}]},
	  {"type": "conditional", "conditions": [{"state": "on"}], "card": {"type": "tile", "entity": "switch.legacy"}}
	]`), &cards); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	l := &lovelaceSource{sects: [][]node{c.cards(cards)}}
	if !c.seen["switch.self"] || !c.seen["sensor.self"] || !c.seen["switch.nested"] {
		t.Errorf("the cards' own entities are not followed: %v", c.need.entities)
	}
	on := func(id, state string) hass.LiveEntity {
		return hass.LiveEntity{ID: id, State: state, Attrs: map[string]any{}}
	}
	lk := look{states: map[string]hass.LiveEntity{
		"switch.self": on("switch.self", "off"), "sensor.self": on("sensor.self", "60"), "switch.nested": on("switch.nested", "off"),
		"switch.inner": on("switch.inner", "on"), "switch.legacy": on("switch.legacy", "on"),
	}, width: 960}
	if got := tileNames(l, lk); len(got) != 0 {
		t.Errorf("own entities off: %v, want nothing shown", got)
	}
	lk.states["switch.self"] = on("switch.self", "on")
	lk.states["sensor.self"] = on("sensor.self", "72")
	lk.states["switch.nested"] = on("switch.nested", "on")
	if got := tileNames(l, lk); len(got) != 3 || got[0] != "switch.self" || got[1] != "sensor.self" || got[2] != "switch.nested" {
		t.Errorf("own entities on: %v, want the three with an entity of their own", got)
	}
	// A section's visibility has no card's entity to fall back to.
	var vis []any
	if err := json.Unmarshal([]byte(`[{"condition": "state", "state": "on"}, {"condition": "numeric_state", "above": 1}]`), &vis); err != nil {
		t.Fatal(err)
	}
	for _, cd := range c.conditions(vis, "") {
		if cd.kind != "never" {
			t.Errorf("a section's condition with no entity is %q, want never", cd.kind)
		}
	}
}

// tileNames is the tiles a compiled dashboard shows as things stand, by name.
func tileNames(l *lovelaceSource, lk look) []string {
	var out []string
	for _, s := range l.sections(lk) {
		for _, b := range s.Blocks {
			for _, t := range b.Tiles {
				out = append(out, t.Name)
			}
		}
	}
	return out
}

// A state condition with neither state nor state_not says nothing to hold the entity against.
// Home Assistant's frontend does not meet it, so the card stays hidden here too.
func TestVisibilityWithNoStateToMatch(t *testing.T) {
	var cards []any
	if err := json.Unmarshal([]byte(`[
	  {"type": "tile", "entity": "switch.no_state", "visibility": [{"condition": "state", "entity": "light.a"}]},
	  {"type": "tile", "entity": "switch.not_off", "visibility": [{"condition": "state", "entity": "light.a", "state_not": "off"}]}
	]`), &cards); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	l := &lovelaceSource{sects: [][]node{c.cards(cards)}}
	lk := look{states: map[string]hass.LiveEntity{
		"light.a": {ID: "light.a", State: "on", Attrs: map[string]any{}},
	}, width: 960}
	var got []string
	for _, s := range l.sections(lk) {
		for _, b := range s.Blocks {
			for _, t := range b.Tiles {
				got = append(got, t.Name)
			}
		}
	}
	if len(got) != 1 || got[0] != "switch.not_off" {
		t.Errorf("light on: %v, want only the card with state_not", got)
	}
}

// A grid of nothing but pictures, with columns, is a gallery: abreast, each picture a tap of its own.
// A picture without a tap_action, or with "none", stays something to look at, and a grid with
// anything else in it stays its cards in turn.
func TestPicturesInAGridBecomeAGallery(t *testing.T) {
	var cards []any
	if err := json.Unmarshal([]byte(`[
	  {"type": "grid", "columns": 2, "cards": [
	    {"type": "picture", "image": "/local/kitchen.png", "name": "Kitchen", "tap_action": {"action": "navigate", "navigation_path": "/rooms/kitchen"}},
	    {"type": "picture", "image": "/local/garden.png", "name": "Garden", "tap_action": {"action": "none"}}
	  ]},
	  {"type": "grid", "columns": 2, "cards": [
	    {"type": "picture", "image": "/local/hall.png"},
	    {"type": "tile", "entity": "light.hall"}
	  ]},
	  {"type": "picture", "image": "/local/porch.png", "tap_action": {"action": "navigate", "navigation_path": "/rooms/porch"}}
	]`), &cards); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	nodes := c.cards(cards)
	if len(c.need.pictures) != 4 {
		t.Fatalf("pictures %+v", c.need.pictures)
	}
	lk := look{states: map[string]hass.LiveEntity{"light.hall": {ID: "light.hall", State: "off", Attrs: map[string]any{}}},
		history: map[string][]point{}, pictures: map[string]shot{}}
	blocks := group(nodes).blocks(lk)
	if len(blocks) != 4 {
		t.Fatalf("%d blocks, want 4: %+v", len(blocks), blocks)
	}
	g := blocks[0]
	if g.Columns != 2 || len(g.Pictures) != 2 || g.Picture != nil || onlyTiles(g) {
		t.Fatalf("gallery %+v", g)
	}
	if p := g.Pictures[0]; p.Name != "Kitchen" || p.Tap == nil || p.Tap.View != "rooms/kitchen" {
		t.Errorf("kitchen %+v", p)
	}
	if p := g.Pictures[1]; p.Name != "Garden" || p.Tap != nil {
		t.Errorf("garden %+v", p)
	}
	if p := blocks[1].Picture; p == nil || p.Tap != nil || len(blocks[2].Tiles) != 1 {
		t.Errorf("mixed grid %+v %+v", blocks[1], blocks[2])
	}
	if p := blocks[3].Picture; p == nil || p.Tap == nil || p.Tap.View != "rooms/porch" {
		t.Errorf("porch %+v", blocks[3])
	}
}

// A tap_action with a confirmation is one Home Assistant asks about first. There is nothing here to
// ask with, so the card does nothing on a tap rather than doing it at once.
func TestATapThatAsksFirstDoesNothing(t *testing.T) {
	var cards []any
	if err := json.Unmarshal([]byte(`[
	  {"type": "button", "name": "Asks", "tap_action": {"action": "perform-action", "perform_action": "lock.unlock", "target": {"entity_id": "lock.front"}, "confirmation": true}},
	  {"type": "button", "name": "Asks in words", "tap_action": {"action": "perform-action", "perform_action": "script.leave", "confirmation": {"text": "Leave the house?"}}},
	  {"type": "tile", "entity": "switch.kettle", "tap_action": {"action": "toggle", "confirmation": {}}},
	  {"type": "button", "name": "Does not ask", "tap_action": {"action": "perform-action", "perform_action": "scene.turn_on", "confirmation": false}}
	]`), &cards); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	lk := look{states: map[string]hass.LiveEntity{"switch.kettle": {ID: "switch.kettle", State: "off", Attrs: map[string]any{}}},
		history: map[string][]point{}, pictures: map[string]shot{}}
	var tiles []Tile
	for _, b := range group(c.cards(cards)).blocks(lk) {
		tiles = append(tiles, b.Tiles...)
	}
	if len(tiles) != 4 {
		t.Fatalf("%d tiles, want 4: %+v", len(tiles), tiles)
	}
	for _, tl := range tiles[:3] {
		if tl.Tap != nil {
			t.Errorf("%q runs %+v on one tap, though it asks first in Home Assistant", tl.Name, tl.Tap)
		}
	}
	if tl := tiles[3]; tl.Tap == nil || tl.Tap.Service != "scene.turn_on" {
		t.Errorf("%q, with confirmation false, lost its tap: %+v", tl.Name, tl.Tap)
	}
}

// grid_options on a tile card: 12 columns (or "full") is the whole width and rows is the height in
// tiles. Anything narrower, or no grid_options at all, is a normal tile.
func TestTileGridOptions(t *testing.T) {
	var cards []any
	if err := json.Unmarshal([]byte(`[
		{"type": "tile", "entity": "light.all", "grid_options": {"columns": 12, "rows": 2}},
		{"type": "tile", "entity": "light.a", "grid_options": {"columns": "full"}},
		{"type": "tile", "entity": "light.b", "grid_options": {"columns": 6, "rows": 1}},
		{"type": "tile", "entity": "light.c", "grid_options": {"rows": 9}},
		{"type": "tile", "entity": "light.d"},
		{"type": "button", "name": "Go", "tap_action": {"action": "navigate", "navigation_path": "/x/y"},
		 "grid_options": {"columns": 12}}
	]`), &cards); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	l := &lovelaceSource{sects: [][]node{c.cards(cards)}}
	secs := l.sections(look{states: map[string]hass.LiveEntity{}})
	if len(secs) != 1 || len(secs[0].Blocks) != 1 {
		t.Fatalf("sections %+v", secs)
	}
	tiles := secs[0].Blocks[0].Tiles
	want := []struct {
		wide bool
		high int
	}{{true, 2}, {true, 0}, {false, 0}, {false, 4}, {false, 0}, {true, 0}}
	if len(tiles) != len(want) {
		t.Fatalf("%d tiles, want %d", len(tiles), len(want))
	}
	for i, w := range want {
		if tiles[i].Wide != w.wide || tiles[i].High != w.high {
			t.Errorf("tile %d (%s): wide %v high %d, want %v %d", i, tiles[i].Name, tiles[i].Wide, tiles[i].High, w.wide, w.high)
		}
	}
}

// A Mushroom template card is laid out as a tile card with the same YAML is: grid_options set its
// width and height, and its icon_color shows even while its light is off, as Mushroom shows it.
// With neither, it stays a plain half-width tile (#665).
func TestATemplateCardTakesItsGridOptionsAndColor(t *testing.T) {
	var cards []any
	if err := json.Unmarshal([]byte(`[
		{"type": "custom:mushroom-template-card", "entity": "weather.home", "primary": "Weather",
		 "tap_action": {"action": "navigate", "navigation_path": "/kitchen/weather"}, "grid_options": {"columns": 12}},
		{"type": "custom:mushroom-template-card", "entity": "light.porch", "primary": "Porch", "icon_color": "amber",
		 "grid_options": {"columns": "full", "rows": 2}},
		{"type": "custom:mushroom-template-card", "primary": "Note", "secondary": "No entity"}
	]`), &cards); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	l := &lovelaceSource{sects: [][]node{c.cards(cards)}}
	states := map[string]hass.LiveEntity{
		"weather.home": {ID: "weather.home", State: "sunny", Attrs: map[string]any{}},
		"light.porch":  {ID: "light.porch", State: "off", Attrs: map[string]any{}},
	}
	secs := l.sections(look{states: states})
	var tiles []Tile
	for _, s := range secs {
		for _, b := range s.Blocks {
			tiles = append(tiles, b.Tiles...)
		}
	}
	if len(tiles) != 3 {
		t.Fatalf("%d tiles, want 3: %+v", len(tiles), secs)
	}
	if w := tiles[0]; !w.Wide || w.High != 0 || w.Tap == nil || w.Tap.View == "" {
		t.Errorf("columns 12: wide %v high %d tap %+v, want the whole width and its own tap", w.Wide, w.High, w.Tap)
	}
	if p := tiles[1]; !p.Wide || p.High != 2 || p.Color.A == 0 {
		t.Errorf("full, 2 rows, amber: wide %v high %d color %v", p.Wide, p.High, p.Color)
	}
	if n := tiles[2]; n.Wide || n.High != 0 || n.Color.A != 0 {
		t.Errorf("no grid_options or color: wide %v high %d color %v, want a plain tile", n.Wide, n.High, n.Color)
	}
}

// A template card's color may be a template, as its words and icon are: it is rendered with them,
// and its result read as any color is. A fixed color is drawn as before and asks for no template; a
// result that is empty or not a color leaves the tile its usual color (#788).
func TestATemplateCardsColorMayBeATemplate(t *testing.T) {
	uv := `{% set u = states('sensor.uv_index') | float(0) %}{{ 'green' if u < 2.5 else 'red' }}`
	var cards []any
	if err := json.Unmarshal([]byte(`[
		{"type": "custom:mushroom-template-card", "entity": "sensor.uv_index", "primary": "UV now", "color": `+strconv.Quote(uv)+`},
		{"type": "custom:mushroom-template-card", "primary": "Old style", "icon_color": "{{ 'deep-orange' }}"},
		{"type": "custom:mushroom-template-card", "primary": "Fixed", "icon_color": "amber"},
		{"type": "custom:mushroom-template-card", "primary": "Not a color", "color": "{{ 'sparkly' }}"},
		{"type": "custom:mushroom-template-card", "primary": "Empty", "color": "{{ '' }}", "icon_color": "blue"}
	]`), &cards); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	l := &lovelaceSource{sects: [][]node{c.cards(cards)}}
	if len(c.need.templates) != 4 {
		t.Fatalf("%d templates, want 4, one for each templated color: %+v", len(c.need.templates), c.need.templates)
	}
	if v := c.need.templates[0].vars["entity"]; v != "sensor.uv_index" {
		t.Errorf("the color template's entity is %v, want the card's", v)
	}
	rendered := map[int]string{1: " green\n", 2: "deep-orange", 3: "sparkly", 4: ""}
	states := map[string]hass.LiveEntity{"sensor.uv_index": {ID: "sensor.uv_index", State: "1.2", Attrs: map[string]any{}}}
	tilesNow := func() []Tile {
		var tiles []Tile
		for _, s := range l.sections(look{states: states, rendered: rendered}) {
			for _, b := range s.Blocks {
				tiles = append(tiles, b.Tiles...)
			}
		}
		return tiles
	}
	tiles := tilesNow()
	if len(tiles) != 5 {
		t.Fatalf("%d tiles, want 5", len(tiles))
	}
	want := []color.RGBA{haColors["green"], haColors["deep-orange"], haColors["amber"], {}, haColors["blue"]}
	for i, w := range want {
		if tiles[i].Color != w {
			t.Errorf("%s: color %v, want %v", tiles[i].Name, tiles[i].Color, w)
		}
	}

	// The UV reading moves on, and the template's new result is drawn.
	rendered[1] = "red"
	if got := tilesNow()[0].Color; got != haColors["red"] {
		t.Errorf("after the reading changed: %v, want red", got)
	}
}

// A card that hides its state (a tile's hide_state, a button's show_state: false) shows the name and
// the icon only, the icon still lit by the state; one that doesn't keeps its value (#821).
func TestHiddenState(t *testing.T) {
	var cards []any
	if err := json.Unmarshal([]byte(`[
	  {"type": "tile", "entity": "light.hidden", "hide_state": true},
	  {"type": "button", "entity": "light.button", "show_state": false},
	  {"type": "tile", "entity": "light.shown"}
	]`), &cards); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	l := &lovelaceSource{sects: [][]node{c.cards(cards)}}
	on := func(id string) hass.LiveEntity {
		return hass.LiveEntity{ID: id, State: "on", Attrs: map[string]any{"friendly_name": id}}
	}
	lk := look{states: map[string]hass.LiveEntity{"light.hidden": on("light.hidden"), "light.button": on("light.button"),
		"light.shown": on("light.shown")}, width: 960}
	got := map[string]Tile{}
	for _, s := range l.sections(lk) {
		for _, b := range s.Blocks {
			for _, tl := range b.Tiles {
				got[tl.Name] = tl
			}
		}
	}
	for _, id := range []string{"light.hidden", "light.button"} {
		if tl, ok := got[id]; !ok || tl.Value != "" || !tl.On {
			t.Errorf("%s: %+v, want no value and still on", id, tl)
		}
	}
	if tl := got["light.shown"]; tl.Value == "" {
		t.Errorf("light.shown lost its value: %+v", tl)
	}
}

// An apexcharts-card names its entities under series, its time as graph_span and its title in its
// header. A series drawn at another time (offset) is left out, the device having only the history up to
// now, and a card with nothing left to draw is a tile that names it.
func TestAnApexchartsCardIsItsSeriesGraphs(t *testing.T) {
	for _, c := range []struct {
		card    string
		heading string
		graphs  []Graph
		hours   map[string]int
		tile    string
	}{
		{card: `{"type": "custom:apexcharts-card", "series": [{"entity": "sensor.room"}]}`,
			graphs: []Graph{{Name: "Room"}}, hours: map[string]int{"sensor.room": 24}},
		{card: `{"type": "custom:apexcharts-card", "graph_span": "7d", "header": {"show": true, "title": "Warmth"}, "grid_options": {"rows": 4},
			"series": [{"entity": "sensor.room", "name": "Inside", "color": "blue"}, {"entity": "sensor.attic"}, {"entity": "sensor.room", "name": "Yesterday", "offset": "-1d"}]}`,
			heading: "Warmth", graphs: []Graph{{Name: "Inside", Color: haColors["blue"], High: 2}, {Name: "Attic", High: 2}},
			hours: map[string]int{"sensor.room": 48, "sensor.attic": 48}},
		{card: `{"type": "custom:apexcharts-card", "header": {"show": false, "title": "Hidden"}, "series": [{"entity": "sensor.room"}]}`,
			graphs: []Graph{{Name: "Room"}}, hours: map[string]int{"sensor.room": 24}},
		{card: `{"type": "custom:apexcharts-card", "header": {"title": "Not asked for"}, "series": [{"entity": "sensor.room"}]}`,
			graphs: []Graph{{Name: "Room"}}, hours: map[string]int{"sensor.room": 24}},
		{card: `{"type": "custom:apexcharts-card", "series": [{"entity": "sensor.room", "offset": "-1d"}]}`, tile: "Apexcharts card"},
		{card: `{"type": "custom:apexcharts-card"}`, tile: "Apexcharts card"},
	} {
		var card raw
		if err := json.Unmarshal([]byte(c.card), &card); err != nil {
			t.Fatal(err)
		}
		cc := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
		l := &lovelaceSource{sects: [][]node{cc.cards([]any{card})}}
		states := map[string]hass.LiveEntity{
			"sensor.room":  {ID: "sensor.room", State: "21", Attrs: map[string]any{"friendly_name": "Room"}},
			"sensor.attic": {ID: "sensor.attic", State: "25", Attrs: map[string]any{"friendly_name": "Attic"}},
		}
		heading, tile := "", ""
		var graphs []Graph
		for _, s := range l.sections(look{states: states}) {
			for _, b := range s.Blocks {
				heading += b.Heading
				if b.Graph != nil {
					graphs = append(graphs, Graph{Name: b.Graph.Name, Color: b.Graph.Color, High: b.Graph.High})
				}
				for _, tl := range b.Tiles {
					tile += tl.Name
				}
			}
		}
		if heading != c.heading || tile != c.tile || !reflect.DeepEqual(graphs, c.graphs) {
			t.Errorf("%s: heading %q, tile %q, graphs %+v", c.card, heading, tile, graphs)
		}
		if len(c.hours) != len(cc.need.graphs) || (len(c.hours) > 0 && !reflect.DeepEqual(cc.need.graphs, c.hours)) {
			t.Errorf("%s: hours %v, want %v", c.card, cc.need.graphs, c.hours)
		}
	}
}

func TestAGraphSpanIsReadInHours(t *testing.T) {
	for span, want := range map[string]int{
		"24h": 24, "2d": 48, "1h30min": 2, "1d12h": 36, "90 min": 2, "1.5 days": 36, "3600s": 1,
		"500ms": 1, "7200000 milliseconds": 2, "2h500ms": 3,
		"7d": 48, "2 Weeks": 48, "1month": 48, "1y": 48, "": 24, "soon": 24, "0h": 24,
	} {
		if got := hoursOf(raw{"graph_span": span}, 24); got != want {
			t.Errorf("%q: %d hours, want %d", span, got, want)
		}
	}
}

// Sensor and history-graph cards read grid_options.rows (capped at four) and color the same way tiles
// do. In a history-graph card each entity entry may set its own color, falling back to the card's
// color and then to the theme's accent (zero color), and the card's rows are shared across its graphs.
func TestGraphGridOptionsAndColor(t *testing.T) {
	var cards []any
	if err := json.Unmarshal([]byte(`[
	  {"type": "sensor", "entity": "sensor.room", "name": "Room", "color": "teal", "grid_options": {"rows": 2}},
	  {"type": "sensor", "entity": "sensor.attic", "name": "Attic", "color": "#22aa66", "grid_options": {"rows": 9}},
	  {"type": "sensor", "entity": "sensor.plain", "name": "Plain"},
	  {"type": "history-graph", "color": "amber", "grid_options": {"rows": 3}, "entities": [
	    {"entity": "sensor.room", "name": "Custom", "color": "blue"},
	    {"entity": "sensor.attic", "name": "Inherited"},
	    "sensor.plain"
	  ]},
	  {"type": "history-graph", "grid_options": {"rows": 4}, "entities": [
	    {"entity": "sensor.room", "name": "Pair A"},
	    {"entity": "sensor.attic", "name": "Pair B"}
	  ]},
	  {"type": "history-graph", "entities": ["sensor.plain"]}
	]`), &cards); err != nil {
		t.Fatal(err)
	}
	c := &compiler{seen: map[string]bool{}, need: needs{graphs: map[string]int{}}}
	l := &lovelaceSource{sects: [][]node{c.cards(cards)}}
	states := map[string]hass.LiveEntity{
		"sensor.room":  {ID: "sensor.room", State: "72", Attrs: map[string]any{"friendly_name": "Room", "unit_of_measurement": "°F"}},
		"sensor.attic": {ID: "sensor.attic", State: "85", Attrs: map[string]any{"friendly_name": "Attic", "unit_of_measurement": "°F"}},
		"sensor.plain": {ID: "sensor.plain", State: "45", Attrs: map[string]any{"friendly_name": "Plain", "unit_of_measurement": "%"}},
	}
	var graphs []Graph
	for _, s := range l.sections(look{states: states}) {
		for _, b := range s.Blocks {
			if b.Graph != nil {
				graphs = append(graphs, *b.Graph)
			}
		}
	}
	if len(graphs) != 9 {
		t.Fatalf("got %d graphs, want 9", len(graphs))
	}
	want := []struct {
		name  string
		high  int
		color color.RGBA
	}{
		{"Room", 2, haColors["teal"]},
		{"Attic", 4, color.RGBA{0x22, 0xaa, 0x66, 255}},
		{"Plain", 0, color.RGBA{}},
		{"Custom", 1, haColors["blue"]},
		{"Inherited", 1, haColors["amber"]},
		{"Plain", 1, haColors["amber"]},
		{"Pair A", 2, color.RGBA{}},
		{"Pair B", 2, color.RGBA{}},
		{"Plain", 0, color.RGBA{}},
	}
	for i, w := range want {
		g := graphs[i]
		if g.Name != w.name || g.High != w.high || g.Color != w.color {
			t.Errorf("graph %d (%s): high %d color %v, want name %s high %d color %v",
				i, g.Name, g.High, g.Color, w.name, w.high, w.color)
		}
	}
}
