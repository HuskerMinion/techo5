package tessera

import (
	"encoding/json"
	"testing"
)

// The second line the editor chose for a tile is the one the tile shows (#1048): Nothing an empty line,
// words of the owner's own those words, a value of the entity the line the add-on sends in the extras.
// Auto keeps the line worked out here, and so does a moment in time; a reading keeps its reading, and a
// tile whose entity is unavailable says Unavailable.
func TestTheChosenSecondLineIsShown(t *testing.T) {
	for _, c := range []struct {
		entity, state, o, x, want string
	}{
		{"script.lock_office", "off", `{}`, ``, "Tap to run"},
		{"script.lock_office", "off", `{"sub":"auto"}`, ``, "Tap to run"},
		{"script.lock_office", "off", `{"sub":"none"}`, ``, ""},
		{"script.lock_office", "off", `{"sub":"text:Locks the screen"}`, ``, "Locks the screen"},
		{"light.desk", "on", `{"sub":"attr:color_mode"}`, `{"s":"Color temperature"}`, "Color temperature"},
		{"light.desk", "on", `{"sub":"attr:color_mode"}`, ``, ""},
		{"script.lock_office", "off", `{"sub":"attr:last_triggered"}`, `{"sm":1797400000}`, "Tap to run"},
		{"sensor.outside", "12.5", `{"sub":"none"}`, ``, "12.5"},
		// An entity that is unavailable says so, whatever line was chosen.
		{"lock.front_door", "unavailable", `{"sub":"none"}`, ``, "Unavailable"},
		{"lock.front_door", "unavailable", `{"sub":"text:Front door locked"}`, ``, "Unavailable"},
		{"light.desk", "unavailable", `{"sub":"attr:color_mode"}`, `{"s":"Color temperature"}`, "Unavailable"},
	} {
		tile := Tile{Entity: c.entity, Name: "N", State: c.state, A: json.RawMessage(`{}`), O: json.RawMessage(c.o)}
		if c.x != "" {
			tile.X = json.RawMessage(c.x)
		}
		if got := describe(tile, tileOptions(tile), "").Value; got != c.want {
			t.Errorf("%s %s: got %q, want %q", c.entity, c.o, got, c.want)
		}
	}
}
