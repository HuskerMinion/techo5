//go:build !dot && !spot && !panel

package tessera

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The editor parses the Screen layout sensor as "<w>x<h> <c>x<r>", then an optional density and look.
func TestScreenLayouts(t *testing.T) {
	was := layout.Board
	defer func() { layout.Board = was }()
	for _, c := range []struct{ board, want string }{
		{"cronos", "960x480 4x2 195dpi standard"},
		{"checkers", "960x480 4x2 195dpi standard"},
		{"crown", "1280x800 4x3 189dpi standard"},
		{"athena", "1280x800 4x3 189dpi standard"},
		{"skylight", "1920x1080 5x3 standard"},
	} {
		layout.Board = c.board
		if got := screenGrid().String(); got != c.want {
			t.Errorf("%s: %q, want %q", c.board, got, c.want)
		}
	}
}

// useTemp keeps the settings and the layout in a test's own folder.
func useTemp(t *testing.T) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	was := path
	path = filepath.Join(t.TempDir(), "tessera-layout.json")
	t.Cleanup(func() { path = was })
}

// ids is the object ids of entities.
func ids(ents []esphome.Entity) []string {
	var out []string
	for _, e := range ents {
		out = append(out, e.Object())
	}
	return out
}

// Off, there is only the switch: no inbox, so the add-on does not take the device for a screen, no action
// and no sub-device. On, the add-on finds everything it looks for, on the screen's own sub-device.
func TestEntitiesFollowTheSwitch(t *testing.T) {
	useTemp(t)
	tt := build()

	tt.Restore(config.Get())
	if got := ids(tt.Entities()); len(got) != 1 || got[0] != "tessera_screen" {
		t.Errorf("off: entities %v", got)
	}
	if len(tt.Actions()) != 0 {
		t.Errorf("off: %d actions", len(tt.Actions()))
	}
	for _, d := range component.OfferedDevices("Kitchen") {
		if d.ID == component.DeviceTessera {
			t.Error("off: the sub-device is offered")
		}
	}

	if err := config.Set().Tessera().On(true); err != nil {
		t.Fatal(err)
	}
	tt.Restore(config.Get())
	want := []string{"tessera_screen", "tessera_grid", "tessera_tile_settings", "tessera_screen_firmware", "tessera_device_name", "tessera_screen_layout", "tessera_screen_features"}
	got := ids(tt.Entities())
	if len(got) != len(want) {
		t.Fatalf("on: entities %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("on: entities %v, want %v", got, want)
		}
	}
	if tt.inbox.Name != "Tile settings" || tt.inbox.DeviceID != component.DeviceTessera || tt.inbox.Get() != StatusReady {
		t.Errorf("inbox %q on device %d says %q", tt.inbox.Name, tt.inbox.DeviceID, tt.inbox.Get())
	}
	if tt.firmware.Get() != firmwareClaim || tt.shape.Get() == "" {
		t.Errorf("firmware %q layout %q", tt.firmware.Get(), tt.shape.Get())
	}
	// The add-on reads the Screen features by that name, as words it takes (core.FEATURES_TEXT); own_pictures is what
	// lets a layout have camera tiles.
	words := regexp.MustCompile(`^[a-z][a-z0-9_]{0,15}(?: [a-z][a-z0-9_]{0,15}){0,7}$`)
	if f := tt.features.Get(); tt.features.Name != "Screen features" || !words.MatchString(f) || !slices.Contains(strings.Fields(f), "own_pictures") {
		t.Errorf("features %q named %q", f, tt.features.Name)
	}
	acts := tt.Actions()
	if len(acts) != 1 || acts[0].Name != "screen_message" || !acts[0].Answers || len(acts[0].Args) != 1 || acts[0].Args[0].Name != "message" {
		t.Fatalf("on: actions %+v", acts)
	}
	offered := false
	for _, d := range component.OfferedDevices("Kitchen") {
		if d.ID == component.DeviceTessera && d.Name == "Kitchen tessera" {
			offered = true
		}
	}
	if !offered {
		t.Error("on: the sub-device is not offered")
	}
}

// Turning it on saves it and restarts; the same again does neither.
func TestTheSwitchRestarts(t *testing.T) {
	useTemp(t)
	var restarts []string
	was := restart
	restart = func(why string) { restarts = append(restarts, why) }
	t.Cleanup(func() { restart = was })
	tt := build()
	tt.Restore(config.Get())

	tt.set(true)
	if !config.Get().Tessera.On || len(restarts) != 1 || !tt.on.Get() {
		t.Errorf("on: saved %v, %d restarts", config.Get().Tessera.On, len(restarts))
	}
	tt.set(true)
	if len(restarts) != 1 {
		t.Errorf("on again: %d restarts", len(restarts))
	}
}

// The sizes a hello names are every rectangle the grid has room for: the five names where they fit,
// then the spans past two by two, short of the whole page, which is "full".
func TestSizesFollowTheGrid(t *testing.T) {
	for _, c := range []struct {
		g    grid
		want string
	}{
		{grid{960, 480, 4, 2}, "single wide full tall square 3x1 3x2 4x1"},
		{grid{1280, 800, 4, 3}, "single wide full tall square 1x3 2x3 3x1 3x2 3x3 4x1 4x2"},
		{grid{1920, 1080, 5, 3}, "single wide full tall square 1x3 2x3 3x1 3x2 3x3 4x1 4x2 4x3 5x1 5x2"},
	} {
		if got := strings.Join(sizes(c.g), " "); got != c.want {
			t.Errorf("%v: %s, want %s", c.g, got, c.want)
		}
	}
	if caps := capabilities(gridFor(false, false)); strings.Join(caps.TileSizes, " ") != "single wide full tall square 3x1 3x2 4x1" {
		t.Errorf("the Show 5 says it takes %v", caps.TileSizes)
	}
	// A layout with an entity on two tiles is refused by the add-on before it sends anything, unless the
	// screen says it takes one (#387).
	if !capabilities(gridFor(false, false)).TileRepeats {
		t.Error("the screen does not say it takes an entity on more than one tile")
	}
}

// Off a TECHO5 Panel, screenGrid follows the fixed board geometry, SetPanelSize is a no-op, and
// landscape grid choices stay unchanged.
func TestNonPanelLayoutUnchanged(t *testing.T) {
	useTemp(t)
	before := screenGrid()
	beforeChoices := gridChoices(before)

	SetPanelSize(800, 1280)
	SetPanelSize(768, 1280)

	if got := screenGrid(); got != before {
		t.Errorf("SetPanelSize changed non-panel screenGrid from %v to %v", before, got)
	}
	if got := gridChoices(screenGrid()); !slices.Equal(got, beforeChoices) {
		t.Errorf("SetPanelSize changed non-panel gridChoices from %v to %v", beforeChoices, got)
	}
	for _, tc := range []struct {
		name            string
		show8, skylight bool
		want            grid
		offer, reject   string
	}{
		{"Show 5", false, false, grid{960, 480, 4, 2}, "6x3", "3x6"},
		{"Show 8", true, false, grid{1280, 800, 4, 3}, "6x3", "3x6"},
		{"Skylight", false, true, grid{1920, 1080, 5, 3}, "8x4", "3x6"},
	} {
		g := gridFor(tc.show8, tc.skylight)
		if g != tc.want {
			t.Errorf("%s: gridFor = %v, want %v", tc.name, g, tc.want)
		}
		opts := gridChoices(g)
		if !slices.Contains(opts, tc.offer) {
			t.Errorf("%s: %s missing from %v", tc.name, tc.offer, opts)
		}
		if slices.Contains(opts, tc.reject) {
			t.Errorf("%s: portrait choice %s unexpectedly offered in %v", tc.name, tc.reject, opts)
		}
	}
}
