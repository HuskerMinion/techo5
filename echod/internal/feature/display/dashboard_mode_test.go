//go:build !dot && !spot

package display

import (
	"image"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// closedDashcastAddr returns a loopback host:port that refuses connections immediately so stream
// goroutines started by dashScene never wait on a dial timeout in unit tests.
func closedDashcastAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// dashModeRig sets up a Show Display wired to dashboard.Get().Asked with clean teardown.
func dashModeRig(t *testing.T) (*Display, *dashboard.Feature) {
	t.Helper()
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	f := dashboard.Get()
	f.ClearOverride()
	f.Close()
	f.CloseDrawn()

	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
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

func swipeLeftEdge(d *Display) {
	d.dashGesture(touch.Gesture{Kind: touch.Hold, X: 2, Y: d.r.h / 2, Moved: true})
	d.dashGesture(touch.Gesture{Kind: touch.Release, X: 200, Y: d.r.h / 2})
}

func evalDashScene(d *Display) scene {
	s := scene{phase: "idle"}
	d.dashScene(&s, false)
	return s
}

// Opening a view in a mode different from the saved setting creates a secondary view: the first
// left-edge swipe (or handle tap) returns to the saved mode's dashboard, and the second swipe goes
// back to the clock (#931).
func TestSecondaryViewTwoLevelSwipe(t *testing.T) {
	d, f := dashModeRig(t)
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Path("home/main"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Server(closedDashcastAddr(t), "secret"); err != nil {
		t.Fatal(err)
	}

	if !d.openDashboard() {
		t.Fatal("openDashboard returned false")
	}
	if s := evalDashScene(d); !s.showDash || s.dashMode != config.DashboardDrawn {
		t.Fatalf("saved dashboard: showDash=%v mode=%q", s.showDash, s.dashMode)
	}

	if err := f.Show("dashboard-example/second-view", "streamed"); err != nil {
		t.Fatalf("Show secondary streamed failed: %v", err)
	}
	if s := evalDashScene(d); !s.showDash || s.dashMode != config.DashboardStreamed {
		t.Fatalf("secondary view: showDash=%v mode=%q, want streamed", s.showDash, s.dashMode)
	}
	if config.Get().Dashboard.Mode != config.DashboardDrawn || config.Get().Dashboard.Path != "home/main" {
		t.Fatal("secondary view changed saved config")
	}

	// First swipe: returns to the saved Drawn dashboard on home/main.
	swipeLeftEdge(d)
	if f.Secondary() || f.ActiveMode() != config.DashboardDrawn || f.ActivePath() != "home/main" {
		t.Fatalf("after first swipe: secondary=%v mode=%q path=%q", f.Secondary(), f.ActiveMode(), f.ActivePath())
	}
	if s := evalDashScene(d); !s.showDash || s.dashMode != config.DashboardDrawn {
		t.Fatalf("after first swipe scene: showDash=%v mode=%q, want drawn", s.showDash, s.dashMode)
	}

	// Second swipe: goes to the clock.
	swipeLeftEdge(d)
	if s := evalDashScene(d); s.showDash {
		t.Fatalf("after second swipe: showDash=true, want clock")
	}

	// Tapping the handle on a secondary view does the same two-level step back.
	if err := f.Show("dashboard-example/second-view", "streamed"); err != nil {
		t.Fatal(err)
	}
	evalDashScene(d)
	d.dashGesture(touch.Gesture{Kind: touch.Tap, X: 2, Y: d.r.h / 2})
	if s := evalDashScene(d); !s.showDash || s.dashMode != config.DashboardDrawn {
		t.Fatalf("after first handle tap: showDash=%v mode=%q, want drawn", s.showDash, s.dashMode)
	}
	d.dashGesture(touch.Gesture{Kind: touch.Tap, X: 2, Y: d.r.h / 2})
	if s := evalDashScene(d); s.showDash {
		t.Fatalf("after second handle tap: showDash=true, want clock")
	}
}

// A second dashboard_show with a mode replaces the current secondary view (one level, never a
// stack), and sheets() follows the active mode (#931).
func TestSecondaryViewReplacesWithoutStacking(t *testing.T) {
	d, f := dashModeRig(t)
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Path("home/main"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Server(closedDashcastAddr(t), "secret"); err != nil {
		t.Fatal(err)
	}

	if err := f.Show("ex/first", "streamed"); err != nil {
		t.Fatal(err)
	}
	evalDashScene(d)

	secondMode := "streamed"
	wantMode := config.DashboardStreamed
	if slices.Contains(dashboard.Modes(), config.DashboardTessera) {
		secondMode = "tessera"
		wantMode = config.DashboardTessera
	}
	if err := f.Show("ex/second", secondMode); err != nil {
		t.Fatal(err)
	}
	if s := evalDashScene(d); !s.showDash || s.dashMode != wantMode {
		t.Fatalf("replaced secondary: showDash=%v mode=%q, want %q", s.showDash, s.dashMode, wantMode)
	}
	if wantMode == config.DashboardTessera {
		if _, ok := sheets().(tessSheets); !ok {
			t.Errorf("sheets() returned %T in temporary Tessera mode, want tessSheets", sheets())
		}
	}

	// One swipe returns directly to the saved Drawn dashboard, never to ex/first.
	swipeLeftEdge(d)
	if s := evalDashScene(d); !s.showDash || s.dashMode != config.DashboardDrawn || f.ActivePath() != "home/main" {
		t.Fatalf("after one swipe: showDash=%v mode=%q path=%q, want drawn home/main", s.showDash, s.dashMode, f.ActivePath())
	}
	if _, ok := sheets().(tessSheets); ok {
		t.Error("sheets() stayed on tessSheets after leaving temporary Tessera view")
	}
}

// dashboard_hide ends a secondary view and goes straight back to the clock (#931).
func TestDashboardHideEndsSecondaryViewToClock(t *testing.T) {
	d, f := dashModeRig(t)
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Server(closedDashcastAddr(t), "secret"); err != nil {
		t.Fatal(err)
	}

	if err := f.Show("ex/second", "streamed"); err != nil {
		t.Fatal(err)
	}
	if s := evalDashScene(d); !s.showDash || s.dashMode != config.DashboardStreamed {
		t.Fatalf("secondary view not up: %+v", s.dashMode)
	}

	f.Hide()
	if f.Secondary() || f.ActiveMode() != config.DashboardDrawn {
		t.Fatalf("Hide did not clear secondary view: secondary=%v mode=%q", f.Secondary(), f.ActiveMode())
	}
	if s := evalDashScene(d); s.showDash {
		t.Fatal("Hide left the dashboard showing instead of going to the clock")
	}
}

// ReturnAfter (the Dashboard returns to the clock after select) ends a secondary view too and goes
// back to the clock (#931).
func TestReturnAfterTimeoutEndsSecondaryViewToClock(t *testing.T) {
	d, f := dashModeRig(t)
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().ReturnAfter(30); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Server(closedDashcastAddr(t), "secret"); err != nil {
		t.Fatal(err)
	}

	if err := f.Show("ex/second", "streamed"); err != nil {
		t.Fatal(err)
	}
	if s := evalDashScene(d); !s.showDash || s.dashMode != config.DashboardStreamed {
		t.Fatalf("secondary view not up: showDash=%v mode=%q", s.showDash, s.dashMode)
	}

	d.mu.Lock()
	d.dashTouched = time.Now().Add(-time.Minute)
	d.mu.Unlock()

	if s := evalDashScene(d); s.showDash {
		t.Fatal("ReturnAfter timeout left the secondary view showing")
	}
	if f.Secondary() || f.ActiveMode() != config.DashboardDrawn {
		t.Fatalf("after timeout: secondary=%v activeMode=%q, want false/drawn", f.Secondary(), f.ActiveMode())
	}
}

// When the saved mode is Off, dashboard_show with a mode opens that view and a single swipe goes
// straight to the clock (#931).
func TestDashboardShowModeWhenSavedOffSwipesToClock(t *testing.T) {
	d, f := dashModeRig(t)
	if err := config.Set().Dashboard().Server(closedDashcastAddr(t), "secret"); err != nil {
		t.Fatal(err)
	}

	if err := f.Show("ex/view", "streamed"); err != nil {
		t.Fatalf("Show with saved Off failed: %v", err)
	}
	if s := evalDashScene(d); !s.showDash || s.dashMode != config.DashboardStreamed {
		t.Fatalf("temporary view with saved Off: showDash=%v mode=%q", s.showDash, s.dashMode)
	}

	swipeLeftEdge(d)
	if s := evalDashScene(d); s.showDash {
		t.Fatal("single swipe did not go straight to the clock when saved mode is Off")
	}
	if f.ActiveMode() != config.DashboardOff {
		t.Errorf("ActiveMode() = %q after swipe, want Off", f.ActiveMode())
	}
}
