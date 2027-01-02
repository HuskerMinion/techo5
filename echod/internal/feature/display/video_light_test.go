//go:build !dot && !spot

package display

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
)

func TestVideoLight(t *testing.T) {
	const full = float64(screen.BacklightMax)
	for name, c := range map[string]struct {
		target float64
		on     bool
		pct    int
		want   float64
	}{
		"no video":     {full * 0.3, false, 100, full * 0.3},
		"not set":      {full * 0.3, true, 0, full * 0.3},
		"dark screen":  {full * 0.3, true, 100, full},
		"brighter now": {full * 0.9, true, 50, full * 0.9},
	} {
		if got := videoLight(c.target, c.on, c.pct); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// Something else relighting the screen, a touch say, can raise the light for a video before the settle
// ticker has seen the video, and the video can end before the next tick. With auto-brightness off nothing
// else would take the light back.
func TestVideoLightGoesBackAfterAShortVideo(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "config.json"))
	if err := config.Set().Screen().Night(nightNever); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().VideoBrightness(100); err != nil {
		t.Fatal(err)
	}
	on, old := false, watching
	watching = func() bool { return on }
	t.Cleanup(func() { watching = old })

	d := &Display{on: true, ceiling: 30}
	level := func() float64 {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.level
	}
	d.relightNow()
	low := level()

	on = true
	d.relight(false) // not the ticker
	if got := level(); got != screen.BacklightMax {
		t.Fatalf("under a video the backlight is at %.0f, want %d", got, screen.BacklightMax)
	}
	on = false
	d.settleStep()
	if got := level(); got != low {
		t.Fatalf("after a short video the backlight is at %.0f, want %.0f again", got, low)
	}

	// And the ticker by itself, both ways.
	on = true
	d.settleStep()
	if got := level(); got != screen.BacklightMax {
		t.Fatalf("the ticker left a video at %.0f, want %d", got, screen.BacklightMax)
	}
	on = false
	d.settleStep()
	if got := level(); got != low {
		t.Fatalf("the ticker left the backlight at %.0f after a video, want %.0f", got, low)
	}
}
