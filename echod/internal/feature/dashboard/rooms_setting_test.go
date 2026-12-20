//go:build !dot

package dashboard

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// Dashboard as rooms is a switch on every screen: saved, from the setup page or from Home Assistant, and the page read again
// in its new form.
func TestDashboardAsRoomsIsASwitch(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := Get()
	found := false
	for _, e := range f.Entities() {
		if e == f.rooms {
			found = true
		}
	}
	if !found || f.rooms.ObjectID != "screen_dashboard_rooms" {
		t.Fatalf("no Dashboard as rooms switch among the entities")
	}
	if err := f.ChooseRooms(true); err != nil {
		t.Fatal(err)
	}
	if !config.Get().Dashboard.Rooms || !Rooms() {
		t.Fatal("on was not saved")
	}
	f.rooms.OnCommand(false)
	if config.Get().Dashboard.Rooms {
		t.Fatal("Home Assistant's off did not turn it off")
	}
}
