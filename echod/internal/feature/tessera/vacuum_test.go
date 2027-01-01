package tessera

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/mdi"
)

// A vacuum's sheet reads from Entity what the add-on sends its tile beyond its attributes: the suction
// speeds with their words, and the rooms linked to its segments with their icons (sent as their place in
// the icon font) and floors; a room without an id is left out, one without a name is named by its id.
func TestEntityCarriesAVacuumsRoomsAndSpeeds(t *testing.T) {
	sofa, ok := mdi.Rune("sofa")
	if !ok {
		t.Fatal("no sofa icon")
	}
	x, _ := json.Marshal(map[string]any{
		"fan": map[string]any{"o": []string{"quiet", "max"}, "l": []string{"Quiet", "Max"}},
		"vc": map[string]any{
			"rooms": []any{
				[]any{"living", "Living room", jsonNumber(int(sofa)), 0},
				[]any{"", "No id", "", 0},
				[]any{"attic", "", "", 1},
			},
			"floors": []string{"Ground floor", "Attic"},
		},
	})
	slot := 0
	Preview(&Layout{
		Rev:   "0123456789abcdef",
		Begin: Begin{Pages: 1, Tiles: 1},
		Pages: []Page{{P: 0, Title: "Home", Items: json.RawMessage(`[]`)}},
		Tiles: []Tile{{I: 0, Slot: &slot, Entity: "vacuum.robot", Name: "Robot", State: "docked",
			A: json.RawMessage(`{"supported_features":16416}`), O: json.RawMessage(`{}`), X: x}},
	}, 4, 2)
	t.Cleanup(func() { Preview(nil, 0, 0) })

	_, a, ok := Entity("vacuum.robot")
	if !ok {
		t.Fatal("no vacuum")
	}
	want := map[string]any{
		"techo5_fan_speeds": []any{"quiet", "max"},
		"techo5_fan_words":  []any{"Quiet", "Max"},
		"techo5_rooms":      []any{[]any{"living", "Living room", "sofa", 0.0}, []any{"attic", "attic", "", 1.0}},
		"techo5_floors":     []any{"Ground floor", "Attic"},
	}
	for k, v := range want {
		if !reflect.DeepEqual(a[k], v) {
			t.Errorf("%s: %#v, want %#v", k, a[k], v)
		}
	}
	if _, ok := a["techo5_unmapped"]; ok {
		t.Error("unmapped without the add-on saying so")
	}

	// A robot that cleans by area with nothing linked: the add-on says unmapped, and no rooms.
	x, _ = json.Marshal(map[string]any{"vc": map[string]any{"unmapped": 1}})
	Preview(&Layout{
		Rev:   "0123456789abcdef",
		Begin: Begin{Pages: 1, Tiles: 1},
		Pages: []Page{{P: 0, Title: "Home", Items: json.RawMessage(`[]`)}},
		Tiles: []Tile{{I: 0, Slot: &slot, Entity: "vacuum.robot", Name: "Robot", State: "docked",
			A: json.RawMessage(`{"supported_features":16384}`), O: json.RawMessage(`{}`), X: x}},
	}, 4, 2)
	_, a, _ = Entity("vacuum.robot")
	if a["techo5_unmapped"] != true || a["techo5_rooms"] != nil || a["techo5_fan_speeds"] != nil {
		t.Errorf("unmapped robot: %#v", a)
	}
}

// jsonNumber is an icon's place in the font as the add-on writes it: a number, as text.
func jsonNumber(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
