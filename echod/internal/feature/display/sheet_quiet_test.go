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

	if len(sel.Options) != len(quietPresets)+1 || len(quietLabels()) != len(sel.Options) {
		t.Fatalf("Home Assistant offers %d choices, the screen %d", len(sel.Options), len(quietLabels()))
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

// On the screen, Custom picks the start hour, its minutes, the end hour and its minutes. Nothing is saved
// before the last list, and a start and an end at the same time change nothing.
func TestCustomQuietHoursOnTheScreen(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	d := &Display{poke: make(chan struct{}, 1)}
	pick := func(fromH, fromM, toH, toM int) {
		t.Helper()
		d.choose("quiet", len(quietPresets))
		for _, step := range []struct {
			id   string
			pick int
		}{{"quietfromh", fromH}, {"quietfromm", fromM}, {"quiettoh", toH}, {"quiettom", toM}} {
			if d.picker != step.id {
				t.Fatalf("expected the %s picker, have %q", step.id, d.picker)
			}
			if p, ok := pickerFor(step.id, sheetView{}); !ok || p.title == "" || len(p.opts) == 0 {
				t.Fatalf("%s opens %+v", step.id, p)
			}
			d.picker = "" // as a tap on a choice does, before choose
			d.choose(step.id, step.pick)
		}
	}
	d.choose("quiet", 1)
	night := config.Get().Screen.Night
	pick(19, 0, 7, 0)
	if got := config.Get().Speaker.QuietHours; got != "19-7" {
		t.Fatalf("quiet hours %q", got)
	}
	pick(22, 2, 6, 3)
	if got := config.Get().Speaker.QuietHours; got != "22:30-06:45" {
		t.Fatalf("quiet hours %q", got)
	}
	if quietIndex() != len(quietPresets) {
		t.Errorf("the list marks choice %d, not Custom", quietIndex())
	}
	pick(8, 0, 8, 0)
	if got := config.Get().Speaker.QuietHours; got != "22:30-06:45" {
		t.Errorf("hours of no length were taken: %q", got)
	}
	if got := config.Get().Screen.Night; got != night {
		t.Errorf("the night hours changed to %q", got)
	}
}
