//go:build spot

package display

import (
	"image"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

func closedDashcastAddrSpot(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func spotDashModeRig(t *testing.T) (*Display, *dashboard.Feature) {
	t.Helper()
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	f := dashboard.Get()
	f.ClearOverride()
	f.Close()
	f.CloseDrawn()

	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	stop := f.Asked.Listen(d.dashboardAsked)
	t.Cleanup(func() {
		stop()
		f.ClearOverride()
		f.Close()
		f.CloseDrawn()
	})
	return d, f
}

func evalSpotDashScene(d *Display) roundScene {
	s := roundScene{phase: "idle"}
	d.dashSceneSpot(&s)
	return s
}

// On the Spot, Tessera is refused, a secondary view returns to the saved dashboard on the first
// menu toggle and to the clock on the second, and dashboard_hide / ReturnAfter go straight to the
// clock (#931).
func TestSpotSecondaryDashboardNavigation(t *testing.T) {
	d, f := spotDashModeRig(t)
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Path("home/main"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Server(closedDashcastAddrSpot(t), "secret"); err != nil {
		t.Fatal(err)
	}

	if err := f.Show("", "tessera"); err == nil {
		t.Fatal("Tessera was accepted on the Spot, want error")
	}

	if err := f.Show("ex/second", "streamed"); err != nil {
		t.Fatalf("Show streamed on Spot failed: %v", err)
	}
	if s := evalSpotDashScene(d); !s.showDash || s.dashMode != config.DashboardStreamed {
		t.Fatalf("secondary view on Spot: showDash=%v mode=%q", s.showDash, s.dashMode)
	}

	// First toggle: returns to saved Drawn dashboard.
	d.toggleDashboard()
	if s := evalSpotDashScene(d); !s.showDash || s.dashMode != config.DashboardDrawn || f.ActivePath() != "home/main" {
		t.Fatalf("after first toggle: showDash=%v mode=%q path=%q", s.showDash, s.dashMode, f.ActivePath())
	}

	// Second toggle: goes back to the clock.
	d.toggleDashboard()
	if s := evalSpotDashScene(d); s.showDash {
		t.Fatal("after second toggle: still showing dashboard, want clock")
	}

	// dashboard_hide goes straight to the clock from a secondary view.
	if err := f.Show("ex/second", "streamed"); err != nil {
		t.Fatal(err)
	}
	evalSpotDashScene(d)
	f.Hide()
	if s := evalSpotDashScene(d); s.showDash || f.Secondary() {
		t.Fatalf("after Hide: showDash=%v secondary=%v", s.showDash, f.Secondary())
	}

	// ReturnAfter timeout ends the secondary view and goes to the clock.
	if err := config.Set().Dashboard().ReturnAfter(30); err != nil {
		t.Fatal(err)
	}
	if err := f.Show("ex/second", "streamed"); err != nil {
		t.Fatal(err)
	}
	evalSpotDashScene(d)
	d.mu.Lock()
	d.dashTouched = time.Now().Add(-time.Minute)
	d.mu.Unlock()
	if s := evalSpotDashScene(d); s.showDash || f.Secondary() {
		t.Fatalf("after timeout: showDash=%v secondary=%v", s.showDash, f.Secondary())
	}

	// Saved mode Off: opens temporary view, single toggle goes straight to clock.
	if err := config.Set().Dashboard().Mode(config.DashboardOff); err != nil {
		t.Fatal(err)
	}
	if err := f.Show("ex/off", "streamed"); err != nil {
		t.Fatal(err)
	}
	if s := evalSpotDashScene(d); !s.showDash || s.dashMode != config.DashboardStreamed {
		t.Fatalf("saved Off view: showDash=%v mode=%q", s.showDash, s.dashMode)
	}
	d.toggleDashboard()
	if s := evalSpotDashScene(d); s.showDash || f.ActiveMode() != config.DashboardOff {
		t.Fatalf("saved Off after toggle: showDash=%v mode=%q", s.showDash, f.ActiveMode())
	}
}
