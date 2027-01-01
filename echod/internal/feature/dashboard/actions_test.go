//go:build !dot

package dashboard

import (
	"path/filepath"
	"strings"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

func TestDashboardShowActions(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := &Feature{}

	byName := make(map[string]*esphome.Action)
	for _, a := range f.Actions() {
		byName[a.Name] = a
	}

	show := byName["dashboard_show"]
	if show == nil {
		t.Fatal("missing dashboard_show action")
	}
	if len(show.Args) != 0 {
		t.Fatalf("dashboard_show must have no arguments (got %+v)", show.Args)
	}

	showView := byName["dashboard_show_view"]
	if showView == nil {
		t.Fatal("missing dashboard_show_view action")
	}
	if len(showView.Args) != 2 ||
		showView.Args[0].Name != "path" || showView.Args[0].Type != esphome.ArgString ||
		showView.Args[1].Name != "mode" || showView.Args[1].Type != esphome.ArgString {
		t.Fatalf("unexpected dashboard_show_view args: %+v", showView.Args)
	}

	// With Dashboard Off, dashboard_show refuses with the v1.6.68 error.
	var call esphome.Call
	if _, err := show.Run(call); err == nil || !strings.Contains(err.Error(), "dashboard is off") {
		t.Fatalf("dashboard_show while Off: got %v, want off error", err)
	}

	// Opening a view by mode works even while the saved setting is Off, without changing it.
	var asked []bool
	f.Asked.Listen(func(up bool) { asked = append(asked, up) })
	if err := f.Show("dashboard-example/second-view", "drawn"); err != nil {
		t.Fatalf("Show with mode while Off: %v", err)
	}
	if f.Mode() != config.DashboardOff {
		t.Fatalf("saved mode changed: got %q, want off", f.Mode())
	}
	if f.ActiveMode() != config.DashboardDrawn || f.ActivePath() != "dashboard-example/second-view" {
		t.Fatalf("active view = (%q, %q), want (drawn, dashboard-example/second-view)", f.ActiveMode(), f.ActivePath())
	}

	// With a saved mode, dashboard_show clears any temporary view and puts the saved dashboard up.
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatalf("set mode: %v", err)
	}
	if _, err := show.Run(call); err != nil {
		t.Fatalf("dashboard_show while Drawn: %v", err)
	}
	if f.ActivePath() != "" {
		t.Fatalf("dashboard_show did not clear temporary path: got %q", f.ActivePath())
	}
	if len(asked) != 2 || !asked[0] || !asked[1] {
		t.Fatalf("Asked events = %v, want [true true]", asked)
	}
}
