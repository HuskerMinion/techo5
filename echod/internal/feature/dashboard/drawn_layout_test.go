//go:build !dot

package dashboard

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// On-device dashboard layout is a select on the Spot, Cards or Rooms, and offered nowhere else: saved from
// the setup page or from Home Assistant, a layout it does not offer refused, and one saved by a later
// version read as Cards.
func TestTheDrawnLayoutIsASelect(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := Get()
	found := false
	for _, e := range f.Entities() {
		found = found || e == f.drawnLayout
	}
	if found != hasRooms || f.drawnLayout.ObjectID != "screen_dashboard_drawn_layout" {
		t.Fatalf("On-device dashboard layout among the entities: %v, on a screen with Rooms: %v", found, hasRooms)
	}
	if got := f.drawnLayout.Options; !slices.Equal(got, []string{"Cards", "Rooms"}) {
		t.Fatalf("options %v", got)
	}
	if DrawnLayout() != "Cards" || config.Get().Dashboard.AsRooms() {
		t.Fatal("not Cards to begin with")
	}
	if err := f.ChooseDrawnLayout("Rooms"); err != nil {
		t.Fatal(err)
	}
	if !config.Get().Dashboard.AsRooms() || DrawnLayout() != "Rooms" {
		t.Fatal("Rooms was not saved")
	}
	if err := f.ChooseDrawnLayout("Sideways"); err == nil || !config.Get().Dashboard.AsRooms() {
		t.Fatal("a layout it does not offer was taken")
	}
	f.drawnLayout.OnCommand("Cards")
	if config.Get().Dashboard.AsRooms() || config.Get().Dashboard.DrawnLayout != "" {
		t.Fatal("Home Assistant's Cards did not save")
	}
	if drawnLayoutLabel("spiral") != "Cards" {
		t.Error("an unknown saved layout is not Cards")
	}
}
