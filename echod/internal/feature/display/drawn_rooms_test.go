//go:build !dot

package display

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// The page starts on the device's own room, stays on the room chosen from the list, and goes back to
// its own when the chosen one is gone from the dashboard.
func TestTheRoomUpIsTheOneChosenElseTheDevicesOwn(t *testing.T) {
	rooms := []dashboard.Room{{Name: "Office"}, {Name: "Living Room", Here: true}, {Name: "Kitchen"}}
	if i := roomCurrent(rooms, roomsView{}); i != 1 {
		t.Errorf("none chosen: room %d, want the device's own (1)", i)
	}
	if i := roomCurrent(rooms, roomsView{chosen: &roomChoice{name: "Kitchen"}}); i != 2 {
		t.Errorf("Kitchen chosen: room %d", i)
	}
	if i := roomCurrent(rooms, roomsView{chosen: &roomChoice{name: "Garage"}}); i != 1 {
		t.Errorf("a room gone: room %d, want the device's own", i)
	}
	if i := roomCurrent(rooms[:1], roomsView{}); i != 0 {
		t.Errorf("no room of its own: room %d, want the first", i)
	}
}

// Two rooms with the same name are two rooms to go to, and so are rooms whose headings have no words:
// each is chosen as which of the rooms with its name it is.
func TestRoomsWithTheSameNameCanEachBeChosen(t *testing.T) {
	rooms := []dashboard.Room{{Name: "Office"}, {Name: ""}, {Name: "Office"}, {Name: ""}, {Name: "Kitchen"}}
	var names []string
	for _, r := range rooms {
		names = append(names, r.Name)
	}
	for i := range rooms {
		c := roomChoiceAt(names, i)
		if got := roomCurrent(rooms, roomsView{chosen: &c}); got != i {
			t.Errorf("room %d (%q) chosen: room %d up", i, rooms[i].Name, got)
		}
	}
	// The second Office gone: the device's own room, not the first Office.
	c := roomChoiceAt(names, 2)
	rooms[4].Here = true
	if got := roomCurrent(rooms[:2], roomsView{chosen: &c}); got != 0 {
		t.Errorf("a room gone with none of its own left: room %d, want the first", got)
	}
	if got := roomCurrent(append(rooms[:2:2], rooms[4]), roomsView{chosen: &c}); got != 2 {
		t.Errorf("a room gone: room %d, want the device's own (2)", got)
	}
}
