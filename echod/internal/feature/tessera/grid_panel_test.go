//go:build panel

package tessera

import (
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
