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
	if i := roomCurrent(rooms, roomsView{name: "Kitchen"}); i != 2 {
		t.Errorf("Kitchen chosen: room %d", i)
	}
	if i := roomCurrent(rooms, roomsView{name: "Garage"}); i != 1 {
		t.Errorf("a room gone: room %d, want the device's own", i)
	}
	if i := roomCurrent(rooms[:1], roomsView{}); i != 0 {
		t.Errorf("no room of its own: room %d, want the first", i)
	}
}
