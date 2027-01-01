//go:build !dot

package dashboard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// findAction locates an action by name on f.Actions.
func findAction(t *testing.T, f *Feature, name string) *esphome.Action {
	t.Helper()
	for _, a := range f.Actions() {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("action %q not found", name)
	return nil
}

// runShow calls the dashboard_show_view action with path and mode through esphome.NewCall.
func runShow(t *testing.T, f *Feature, path, mode string) error {
	t.Helper()
	c, err := esphome.NewCall(map[string]any{"path": path, "mode": mode})
	if err != nil {
		t.Fatal(err)
	}
	_, err = findAction(t, f, "dashboard_show_view").Run(c)
	return err
}

// Empty mode keeps today's behavior: refused when the saved mode is Off, otherwise opens the saved
// mode and path as a non-secondary view without touching config (#931).
func TestDashboardShowEmptyModeKeepsTodaysBehavior(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := pickerFeature()

	act := findAction(t, f, "dashboard_show_view")
	if len(act.Args) != 2 || act.Args[0].Name != "path" || act.Args[1].Name != "mode" {
		t.Fatalf("dashboard_show_view args = %+v, want path and mode", act.Args)
	}

	var asked []bool
	stop := f.Asked.Listen(func(up bool) { asked = append(asked, up) })
	t.Cleanup(stop)

	if err := runShow(t, f, "", ""); err == nil {
		t.Fatal("dashboard_show with saved mode Off succeeded, want error")
	}
	if len(asked) != 0 {
		t.Fatalf("refused dashboard_show emitted %v", asked)
	}

	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Path("home/main"); err != nil {
		t.Fatal(err)
	}
	if err := runShow(t, f, "", ""); err != nil {
		t.Fatalf("dashboard_show with empty mode failed: %v", err)
	}
	if len(asked) != 1 || !asked[0] {
		t.Fatalf("Asked = %v, want [true]", asked)
	}
	if f.ActiveMode() != config.DashboardDrawn || f.ActivePath() != "home/main" || f.Secondary() {
		t.Errorf("state = (%q, %q, secondary=%v), want (drawn, home/main, false)", f.ActiveMode(), f.ActivePath(), f.Secondary())
	}
}

// Opening a view with mode set uses that mode and path without changing the saved setting or
// writing the config file to flash (#931).
func TestDashboardShowModeDoesNotWriteConfig(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	config.Use(statePath)
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Path("home/main"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Server("198.51.100.10:9555", "secret"); err != nil {
		t.Fatal(err)
	}

	// Pin the file's mtime in the past so any accidental write to flash shows up immediately.
	sentinel := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(statePath, sentinel, sentinel); err != nil {
		t.Fatal(err)
	}
	beforeBytes, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}

	f := pickerFeature()
	if err := runShow(t, f, "/dashboard-example/second-view?edit=1#top", " Streamed "); err != nil {
		t.Fatalf("dashboard_show with mode failed: %v", err)
	}

	if got := config.Get().Dashboard.Mode; got != config.DashboardDrawn {
		t.Errorf("saved mode changed to %q, want %q", got, config.DashboardDrawn)
	}
	if got := config.Get().Dashboard.Path; got != "home/main" {
		t.Errorf("saved path changed to %q, want home/main", got)
	}
	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(sentinel) {
		t.Errorf("state.json was written (mtime %v, want %v)", info.ModTime(), sentinel)
	}
	afterBytes, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBytes) != string(beforeBytes) {
		t.Error("state.json contents changed")
	}

	if f.Mode() != config.DashboardDrawn {
		t.Errorf("Mode() = %q, want saved drawn", f.Mode())
	}
	if f.ActiveMode() != config.DashboardStreamed {
		t.Errorf("ActiveMode() = %q, want streamed", f.ActiveMode())
	}
	if f.ActivePath() != "dashboard-example/second-view" {
		t.Errorf("ActivePath() = %q, want dashboard-example/second-view", f.ActivePath())
	}
	if !f.Secondary() {
		t.Error("Secondary() = false, want true")
	}
}

// Only one renderer is open at a time: opening a mode-override view closes whatever renderer was
// open, and leaving it closes the temporary renderer and restores the saved mode's state (#931).
func TestDashboardShowClosesOpenRendererAndRestoresOnLeave(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Path("home/main"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Server("198.51.100.10:9555", "secret"); err != nil {
		t.Fatal(err)
	}
	was := runDrawn
	runDrawn = func(*session) {}
	t.Cleanup(func() { runDrawn = was })

	f := pickerFeature()
	f.Drawn(screenWidth)
	f.mu.Lock()
	firstDrawn := f.drawn
	f.mu.Unlock()
	if firstDrawn == nil {
		t.Fatal("expected an open drawn session")
	}

	if err := f.Show("dashboard-example/second-view", "streamed"); err != nil {
		t.Fatal(err)
	}
	firstDrawn.mu.Lock()
	drawnStopped := firstDrawn.stopped
	firstDrawn.mu.Unlock()
	f.mu.Lock()
	stillDrawn := f.drawn
	f.mu.Unlock()
	if !drawnStopped || stillDrawn != nil {
		t.Fatalf("opening streamed view left drawn session open (stopped=%v, f.drawn=%v)", drawnStopped, stillDrawn)
	}

	// Simulate an active stream for the secondary view, then leave it.
	secStream := &stream{f: f, w: 960, h: 480, path: "dashboard-example/second-view"}
	f.mu.Lock()
	f.stream = secStream
	f.mu.Unlock()

	if !f.ClearOverride() {
		t.Fatal("ClearOverride() = false, want true")
	}
	secStream.mu.Lock()
	streamStopped := secStream.stopped
	secStream.mu.Unlock()
	f.mu.Lock()
	stillStream := f.stream
	f.mu.Unlock()
	if !streamStopped || stillStream != nil {
		t.Fatalf("leaving secondary view left stream open (stopped=%v, f.stream=%v)", streamStopped, stillStream)
	}
	if f.ActiveMode() != config.DashboardDrawn || f.ActivePath() != "home/main" || f.Secondary() {
		t.Errorf("restored state = (%q, %q, secondary=%v), want (drawn, home/main, false)", f.ActiveMode(), f.ActivePath(), f.Secondary())
	}
}

// Unsupported modes (not in Modes), unknown modes, and streamed mode with no dashcast server are
// all refused with a clear error and leave the current state untouched (#931).
func TestDashboardShowRefusesUnsupportedModeAndMissingServer(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Path("home/main"); err != nil {
		t.Fatal(err)
	}
	was := runDrawn
	runDrawn = func(*session) {}
	t.Cleanup(func() { runDrawn = was })

	f := pickerFeature()
	f.Drawn(screenWidth)
	f.mu.Lock()
	openDrawn := f.drawn
	f.mu.Unlock()

	var asked []bool
	stop := f.Asked.Listen(func(up bool) { asked = append(asked, up) })
	t.Cleanup(stop)

	for _, bad := range []string{"bogus", "off", "hybrid"} {
		if err := f.Show("ex/v1", bad); err == nil {
			t.Errorf("Show with unknown mode %q succeeded, want error", bad)
		}
	}

	// Streamed with no server configured is refused and changes nothing.
	if err := f.Show("ex/v1", "streamed"); err == nil || !strings.Contains(err.Error(), "dashcast") {
		t.Errorf("streamed without server: err = %v, want clear dashcast error", err)
	}

	// Tessera follows Modes(): refused on devices without it (such as Spot), accepted where offered.
	if !slices.Contains(Modes(), config.DashboardTessera) {
		if err := f.Show("", "tessera"); err == nil || !strings.Contains(err.Error(), "tessera") {
			t.Errorf("tessera on device without it: err = %v, want clear error", err)
		}
		if len(asked) != 0 {
			t.Errorf("refused calls emitted %v", asked)
		}
		openDrawn.mu.Lock()
		stopped := openDrawn.stopped
		openDrawn.mu.Unlock()
		if stopped || f.ActiveMode() != config.DashboardDrawn || f.ActivePath() != "home/main" || f.Secondary() {
			t.Errorf("refused call changed state (stopped=%v, mode=%q, path=%q, secondary=%v)", stopped, f.ActiveMode(), f.ActivePath(), f.Secondary())
		}
	} else {
		if len(asked) != 0 {
			t.Errorf("refused calls emitted %v", asked)
		}
		openDrawn.mu.Lock()
		stopped := openDrawn.stopped
		openDrawn.mu.Unlock()
		if stopped || f.ActiveMode() != config.DashboardDrawn || f.ActivePath() != "home/main" {
			t.Fatalf("refused calls changed state before tessera check")
		}
		if err := f.Show("", "tessera"); err != nil {
			t.Fatalf("tessera on device that offers it failed: %v", err)
		}
		if f.ActiveMode() != config.DashboardTessera || !f.Secondary() {
			t.Errorf("tessera state = (%q, secondary=%v), want (tessera, true)", f.ActiveMode(), f.Secondary())
		}
	}
}

// A second dashboard_show with a mode while a secondary view is open replaces it (one level, never
// a stack) and closes the first view's renderer (#931).
func TestDashboardShowReplacesSecondaryViewWithoutStacking(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Path("home/main"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Server("198.51.100.10:9555", "secret"); err != nil {
		t.Fatal(err)
	}

	f := pickerFeature()
	if err := f.Show("ex/first", "streamed"); err != nil {
		t.Fatal(err)
	}
	s1 := &stream{f: f, w: 960, h: 480, path: "ex/first"}
	f.mu.Lock()
	f.stream = s1
	f.mu.Unlock()

	if err := f.Show("ex/second", "streamed"); err != nil {
		t.Fatal(err)
	}
	s1.mu.Lock()
	stopped := s1.stopped
	s1.mu.Unlock()
	if !stopped {
		t.Error("replacing secondary view did not close the previous stream")
	}
	if f.ActiveMode() != config.DashboardStreamed || f.ActivePath() != "ex/second" || !f.Secondary() {
		t.Fatalf("replaced state = (%q, %q, secondary=%v)", f.ActiveMode(), f.ActivePath(), f.Secondary())
	}

	// One ClearOverride goes straight back to the saved dashboard, never to ex/first.
	f.ClearOverride()
	if f.ActiveMode() != config.DashboardDrawn || f.ActivePath() != "home/main" || f.Secondary() {
		t.Errorf("after single leave: (%q, %q, secondary=%v), want (drawn, home/main, false)", f.ActiveMode(), f.ActivePath(), f.Secondary())
	}
}

// When the saved mode is Off, dashboard_show with a mode opens that view and it is not secondary
// (leaving goes straight to the clock) (#931).
func TestDashboardShowModeWhenSavedOff(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Server("198.51.100.10:9555", "secret"); err != nil {
		t.Fatal(err)
	}

	f := pickerFeature()
	if err := f.Show("ex/view", "streamed"); err != nil {
		t.Fatalf("Show with saved Off failed: %v", err)
	}
	if f.Mode() != config.DashboardOff {
		t.Errorf("saved Mode() = %q, want Off", f.Mode())
	}
	if f.ActiveMode() != config.DashboardStreamed || f.ActivePath() != "ex/view" {
		t.Errorf("active = (%q, %q), want (streamed, ex/view)", f.ActiveMode(), f.ActivePath())
	}
	if f.Secondary() {
		t.Error("Secondary() = true when saved mode is Off, want false")
	}

	f.Hide()
	if f.ActiveMode() != config.DashboardOff || f.ActivePath() != "" {
		t.Errorf("after Hide: (%q, %q), want (Off, empty)", f.ActiveMode(), f.ActivePath())
	}
}

// Navigating inside a temporary drawn view keeps the new path in memory without writing the saved
// config path (#931).
func TestNavigateInsideTemporaryDrawnViewDoesNotWriteConfig(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	config.Use(statePath)
	if err := config.Set().Dashboard().Mode(config.DashboardStreamed); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Path("home/stream"); err != nil {
		t.Fatal(err)
	}
	sentinel := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(statePath, sentinel, sentinel); err != nil {
		t.Fatal(err)
	}

	f := pickerFeature()
	if err := f.Show("home/drawn1", "drawn"); err != nil {
		t.Fatal(err)
	}
	f.Tap(Action{View: "/home/drawn2"})

	if f.ActivePath() != "home/drawn2" {
		t.Errorf("ActivePath() = %q, want home/drawn2", f.ActivePath())
	}
	if got := config.Get().Dashboard.Path; got != "home/stream" {
		t.Errorf("saved Path changed to %q, want home/stream", got)
	}
	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(sentinel) {
		t.Errorf("state.json was written by navigate in temporary view")
	}

	f.ClearOverride()
	if f.ActiveMode() != config.DashboardStreamed || f.ActivePath() != "home/stream" {
		t.Errorf("after leaving temporary drawn view: (%q, %q), want (streamed, home/stream)", f.ActiveMode(), f.ActivePath())
	}
}

// dashboard_show keeps no arguments for good: Home Assistant registers an action's arguments as all
// required, so adding one would break every automation already calling it (v1.6.68 and before).
// Opening one view in a mode is dashboard_show_view's.
func TestDashboardShowKeepsNoArguments(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := pickerFeature()
	if act := findAction(t, f, "dashboard_show"); len(act.Args) != 0 {
		t.Fatalf("dashboard_show args = %+v, want none", act.Args)
	}
}
