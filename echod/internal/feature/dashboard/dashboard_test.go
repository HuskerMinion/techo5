//go:build !dot

package dashboard

import (
	"net"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

type closeSpyConn struct {
	net.Conn
	onClose func()
}

func (c *closeSpyConn) Close() error {
	if c.onClose != nil {
		c.onClose()
	}
	return nil
}

// Show with an explicit mode updates the temporary mode and path before closing the old renderer,
// so a frame running concurrently cannot reopen the previous mode's renderer.
func TestShowSetsTempStateBeforeClosingRenderers(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardStreamed); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Path("saved/view"); err != nil {
		t.Fatal(err)
	}

	f := &Feature{}
	closed := false
	var seenMode config.DashboardMode
	var seenPath string
	f.stream = &stream{
		f: f,
		conn: &closeSpyConn{onClose: func() {
			closed = true
			seenMode = f.ActiveMode()
			seenPath = f.ActivePath()
		}},
	}

	if err := f.Show("temp/view", "drawn"); err != nil {
		t.Fatal(err)
	}
	if !closed {
		t.Fatal("Show did not close the existing stream")
	}
	if seenMode != config.DashboardDrawn || seenPath != "temp/view" {
		t.Fatalf("during Close: ActiveMode=%q ActivePath=%q, want %q %q",
			seenMode, seenPath, config.DashboardDrawn, "temp/view")
	}
}

// Navigating inside a temporary view to the default view ("") overrides a non-empty saved
// Dashboard.Path without modifying the saved setting, while Show("", mode) still falls back to it.
func TestTemporaryNavigateToDefaultOverridesSavedPath(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardDrawn); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Path("kitchen/lights"); err != nil {
		t.Fatal(err)
	}

	f := &Feature{}
	if err := f.Show("", "drawn"); err != nil {
		t.Fatal(err)
	}
	if got := f.ActivePath(); got != "kitchen/lights" {
		t.Fatalf("Show(\"\", \"drawn\") ActivePath = %q, want saved %q", got, "kitchen/lights")
	}

	f.Tap(Action{View: "/"})
	if got := f.ActivePath(); got != "" {
		t.Fatalf("after navigating to default view inside temporary view, ActivePath = %q, want empty", got)
	}
	if saved := config.Get().Dashboard.Path; saved != "kitchen/lights" {
		t.Fatalf("temporary navigation changed saved Dashboard.Path to %q", saved)
	}

	if err := f.Show("office/main", "drawn"); err != nil {
		t.Fatal(err)
	}
	if got := f.ActivePath(); got != "office/main" {
		t.Fatalf("Show(\"office/main\", \"drawn\") ActivePath = %q, want %q", got, "office/main")
	}
	f.Tap(Action{View: "/"})
	if got := f.ActivePath(); got != "" {
		t.Fatalf("after navigating from office/main to default view, ActivePath = %q, want empty", got)
	}

	f.ClearOverride()
	if got := f.ActivePath(); got != "kitchen/lights" {
		t.Fatalf("after ClearOverride, ActivePath = %q, want saved %q", got, "kitchen/lights")
	}
}
