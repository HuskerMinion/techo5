//go:build panel

package tessera

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
)

func isolatePanelState(t *testing.T) {
	t.Helper()
	wasSizePath := sizePath
	wasPath := path
	sizeMu.Lock()
	wasSizeKnown := sizeKnown
	sizeKnown = grid{}
	sizeMu.Unlock()
	wasCurrent := current.Load()
	tt := Get()
	wasEnabled := tt.enabled.Load()
	wasShape := tt.shape.Get()
	wasOpts := slices.Clone(component.OptionsOf(tt.gridSel))

	dir := t.TempDir()
	sizePath = filepath.Join(dir, "tessera-screen")
	path = filepath.Join(dir, "tessera-layout.json")
	config.Use(filepath.Join(dir, "state.json"))

	t.Cleanup(func() {
		sizePath = wasSizePath
		path = wasPath
		sizeMu.Lock()
		sizeKnown = wasSizeKnown
		sizeMu.Unlock()
		current.Store(wasCurrent)
		tt.enabled.Store(wasEnabled)
		tt.shape.Set(wasShape)
		if wasOpts != nil {
			component.SetOptionsOf(tt.gridSel, wasOpts)
		}
	})
}

// The size a panel's screen says is kept, and is the grid at the next start before the screen opens.
func TestPanelSizeIsKept(t *testing.T) {
	isolatePanelState(t)
	if got := screenGrid(); got != gridFor(true, false) {
		t.Fatalf("before any size: %v, want a Show 8's", got)
	}
	SetPanelSize(2560, 1600)
	if b, _ := os.ReadFile(sizePath); string(b) != "2560x1600" {
		t.Fatalf("kept %q", b)
	}
	sizeMu.Lock()
	sizeKnown = grid{} // the next start
	sizeMu.Unlock()
	if got, want := screenGrid(), (grid{2560, 1600, 4, 3}); got != want {
		t.Fatalf("after a restart: %v, want %v", got, want)
	}
}

// When a 1920x1080 panel starts with Tessera on, SetPanelSize updates the Screen layout sensor, the
// Tessera grid select, the hello capabilities, and the persisted tessera-screen file—both from the
// initial Show 8 fallback and when upgrading from an older 1280x720 canvas.
func TestSetPanelSizeUpdatesScreenLayout(t *testing.T) {
	for _, tc := range []struct {
		name        string
		savedSize   string
		wantInitial string
	}{
		{name: "from Show 8 default", savedSize: "", wantInitial: "1280x800 4x3 standard"},
		{name: "from legacy 1280x720 cap", savedSize: "1280x720", wantInitial: "1280x720 5x3 standard"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolatePanelState(t)
			if tc.savedSize != "" {
				if err := os.WriteFile(sizePath, []byte(tc.savedSize), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := config.Set().Tessera().On(true); err != nil {
				t.Fatal(err)
			}
			tt := Get()
			tt.Restore(config.Get())
			if got := tt.shape.Get(); got != tc.wantInitial {
				t.Fatalf("before SetPanelSize: Screen layout = %q, want %q", got, tc.wantInitial)
			}

			SetPanelSize(1920, 1080)

			if got, want := tt.shape.Get(), "1920x1080 5x3 standard"; got != want {
				t.Errorf("Screen layout = %q, want %q", got, want)
			}
			if b, err := os.ReadFile(sizePath); err != nil || string(b) != "1920x1080" {
				t.Errorf("persisted size = %q (err %v), want %q", b, err, "1920x1080")
			}
			opts := component.OptionsOf(tt.gridSel)
			if len(opts) == 0 || opts[0] != "Automatic (5x3)" {
				t.Errorf("Tessera grid options = %v, want first %q", opts, "Automatic (5x3)")
			}
			ans := hello(t, tt.recv)
			wantSizes := sizes(grid{1920, 1080, 5, 3})
			if !slices.Equal(ans.TileSizes, wantSizes) {
				t.Errorf("hello TileSizes = %v, want %v", ans.TileSizes, wantSizes)
			}
			v, on := Current()
			if !on || v.Columns != 5 || v.Rows != 3 {
				t.Errorf("Current() = (%dx%d, on=%v), want (5x3, on=true)", v.Columns, v.Rows, on)
			}
		})
	}
}

// Portrait and landscape panels both get grids with sensible cell proportions: tall screens get more
// rows than columns, and landscape screens keep their existing grids.
func TestGridForSizePortraitAndLandscape(t *testing.T) {
	for _, tc := range []struct {
		w, h, cols, rows int
	}{
		{800, 1280, 3, 4},
		{768, 1280, 3, 5},
		{1280, 800, 4, 3},
		{1280, 768, 5, 3},
		{1080, 1920, 3, 5},
		{1920, 1080, 5, 3},
		{1600, 2560, 3, 4},
		{2560, 1600, 4, 3},
		{600, 1024, 3, 5},
		{1024, 600, 5, 3},
		{480, 800, 2, 3},
		{960, 480, 4, 2},
	} {
		got := gridForSize(tc.w, tc.h)
		want := grid{tc.w, tc.h, tc.cols, tc.rows}
		if got != want {
			t.Errorf("gridForSize(%d, %d) = %v, want %v", tc.w, tc.h, got, want)
			continue
		}
		cw, ch := tc.w/got.columns, tc.h/got.rows
		if cw < minCell || ch < minCell || cw > maxCellShape*ch || ch > maxCellShape*cw {
			t.Errorf("%dx%d (%dx%d): cell %dx%d is out of bounds", tc.w, tc.h, got.columns, got.rows, cw, ch)
		}
		if name := fmt.Sprintf("%dx%d", got.columns, got.rows); !offered(got, name) {
			t.Errorf("%dx%d: automatic grid %s is not in gridChoices(%v)", tc.w, tc.h, name, gridChoices(got))
		}
	}
}

// Turning a Panel at runtime updates the Screen layout sensor, the Tessera grid select, the hello
// capabilities, the persisted size, and the current View; a saved landscape-only grid override falls
// back to the portrait automatic grid while vertical and returns when turned back.
func TestSetPanelSizeFollowsRotation(t *testing.T) {
	isolatePanelState(t)
	if err := config.Set().Tessera().On(true); err != nil {
		t.Fatal(err)
	}
	tt := Get()
	tt.Restore(config.Get())

	changes := 0
	t.Cleanup(Changed.Listen(func(struct{}) { changes++ }))

	SetPanelSize(1280, 800)
	if got := tt.shape.Get(); got != "1280x800 4x3 standard" {
		t.Fatalf("landscape start: Screen layout = %q", got)
	}

	// Turn to portrait 800x1280.
	before := changes
	SetPanelSize(800, 1280)
	if changes <= before {
		t.Error("turning to portrait did not emit Changed")
	}
	if got, want := tt.shape.Get(), "800x1280 3x4 standard"; got != want {
		t.Errorf("portrait 800x1280: Screen layout = %q, want %q", got, want)
	}
	if b, err := os.ReadFile(sizePath); err != nil || string(b) != "800x1280" {
		t.Errorf("persisted size = %q (err %v), want %q", b, err, "800x1280")
	}
	opts := component.OptionsOf(tt.gridSel)
	if len(opts) == 0 || opts[0] != "Automatic (3x4)" || !slices.Contains(opts, "3x6") || slices.Contains(opts, "6x3") {
		t.Errorf("portrait 800x1280 grid options = %v", opts)
	}
	if ans := hello(t, tt.recv); !slices.Equal(ans.TileSizes, sizes(grid{800, 1280, 3, 4})) {
		t.Errorf("portrait 800x1280 TileSizes = %v, want %v", ans.TileSizes, sizes(grid{800, 1280, 3, 4}))
	}
	if v, on := Current(); !on || v.Columns != 3 || v.Rows != 4 {
		t.Errorf("portrait 800x1280 Current() = (%dx%d, on=%v), want (3x4, on=true)", v.Columns, v.Rows, on)
	}

	// Turn to portrait 768x1280.
	SetPanelSize(768, 1280)
	if got, want := tt.shape.Get(), "768x1280 3x5 standard"; got != want {
		t.Errorf("portrait 768x1280: Screen layout = %q, want %q", got, want)
	}
	if v, on := Current(); !on || v.Columns != 3 || v.Rows != 5 {
		t.Errorf("portrait 768x1280 Current() = (%dx%d, on=%v), want (3x5, on=true)", v.Columns, v.Rows, on)
	}

	// Turn back to landscape 1280x800.
	SetPanelSize(1280, 800)
	if got, want := tt.shape.Get(), "1280x800 4x3 standard"; got != want {
		t.Errorf("back to landscape: Screen layout = %q, want %q", got, want)
	}
	if v, on := Current(); !on || v.Columns != 4 || v.Rows != 3 {
		t.Errorf("back to landscape Current() = (%dx%d, on=%v), want (4x3, on=true)", v.Columns, v.Rows, on)
	}

	// A landscape-only saved override ("5x3") yields to portrait's automatic 3x4 when vertical, then
	// resumes when turned back to landscape.
	if err := config.Set().Tessera().Grid("5x3"); err != nil {
		t.Fatal(err)
	}
	SetPanelSize(1280, 800)
	if got := tt.shape.Get(); got != "1280x800 5x3 standard" {
		t.Errorf("landscape with 5x3 override: Screen layout = %q", got)
	}
	SetPanelSize(800, 1280)
	if got := tt.shape.Get(); got != "800x1280 3x4 standard" {
		t.Errorf("portrait with landscape-only 5x3 override: Screen layout = %q, want 800x1280 3x4 standard", got)
	}
	SetPanelSize(1280, 800)
	if got := tt.shape.Get(); got != "1280x800 5x3 standard" {
		t.Errorf("landscape restored after portrait: Screen layout = %q, want 1280x800 5x3 standard", got)
	}
}
