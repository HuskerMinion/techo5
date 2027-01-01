//go:build !dot

package setup

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// The On-device dashboard layout select is on the Spot's setup page and saves from it; a Show's page has
// none, and a form that sends one anyway (a page saved from a Spot) leaves the layout as Cards.
func TestTheDrawnLayoutIsOnTheSpotsPageAlone(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := dashboard.Get()
	rec := httptest.NewRecorder()
	dashboardPanelSection(rec, "")
	if shown := strings.Contains(rec.Body.String(), `name="drawn_layout"`); shown != dashboard.HasRooms() {
		t.Fatalf("the select on the page: %v, on a screen with Rooms: %v", shown, dashboard.HasRooms())
	}
	form := url.Values{"mode": {string(f.Mode())}, "back": {dashboard.Back()}, "drawn_layout": {"Rooms"}}
	if dashboard.HasTiles() {
		form.Set("tiles", dashboard.Tiles())
	}
	r := httptest.NewRequest(http.MethodPost, "/setup/save", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if p := saveDashboardPanel(r); p != "" {
		t.Fatalf("saving: %q", p)
	}
	if got := config.Get().Dashboard.AsRooms(); got != dashboard.HasRooms() {
		t.Errorf("Rooms saved: %v, on a screen with Rooms: %v", got, dashboard.HasRooms())
	}
	// The form above had no box for the menu button, and left it on; one with the box clear turns it off.
	if !dashboard.RoomsMenu() {
		t.Error("a form without the menu button's box turned it off")
	}
	form.Set("has_rooms_menu", "yes")
	r = httptest.NewRequest(http.MethodPost, "/setup/save", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if p := saveDashboardPanel(r); p != "" {
		t.Fatalf("saving: %q", p)
	}
	if off := !dashboard.RoomsMenu(); off != dashboard.HasRooms() {
		t.Errorf("the menu button off: %v, on a screen with Rooms: %v", off, dashboard.HasRooms())
	}
}
