//go:build !dot

package display

import (
	"path/filepath"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// Quiet hours chosen on the screen reach Home Assistant's select too, each choice as the window its
// row names. The screen once saved the window and left the select on the old one.
func TestQuietHoursChosenOnTheScreenReachHomeAssistant(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	var sel *esphome.Select
	for _, e := range media.Get().Entities() {
		if s, ok := e.(*esphome.Select); ok && s.ObjectID == "quiet_hours" {
			sel = s
		}
	}
	if sel == nil {
		t.Fatal("no quiet_hours select")
	}
	was := sel.Get()
	t.Cleanup(func() { sel.Set(was) })

	if len(sel.Options) != len(quietPresets) {
		t.Fatalf("Home Assistant offers %d choices, the screen %d", len(sel.Options), len(quietPresets))
	}
	d := &Display{}
	// From the last to the first, so Off is chosen with a window in force.
	for i := len(quietPresets) - 1; i >= 0; i-- {
		d.choose("quiet", i)
		if got := config.Get().Speaker.QuietHours; got != quietPresets[i] {
			t.Errorf("choice %d saved %q, want %q", i, got, quietPresets[i])
		}
		// Quiet is the label of what is saved.
		if got, want := sel.Get(), media.Get().Quiet(); got != want {
			t.Errorf("choice %d (%q): Home Assistant shows %q, want %q", i, quietPresets[i], got, want)
		}
	}
}
