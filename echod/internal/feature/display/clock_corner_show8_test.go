//go:build !dot && !spot

package display

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The classic clock in a bottom corner of a Show 8 takes larger faces than a Show 5's (#873), the date
// close under the time at every text size, its foot clear of the timers and the strip; the slideshow's
// corner clock and other screens keep their sizes.
func TestClassicCornerShow8Previews(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	keepPalette(t)
	was := show8Clock
	t.Cleanup(func() { show8Clock = was })
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	t.Cleanup(func() {
		_ = config.Set().Screen().ClockPosition("")
		_ = config.Set().Screen().TextSize(0)
	})
	_ = config.Set().Screen().ClockStyle(styleClassic)

	for _, c := range []struct {
		pos  string
		size int
		busy bool
	}{{"bottom-left", 100, false}, {"bottom-right", 125, false}, {"bottom-left", 125, true}, {"bottom-right", 70, false}} {
		_ = config.Set().Screen().ClockPosition(c.pos)
		_ = config.Set().Screen().TextSize(c.size)
		s := scene{now: at, phase: "idle", weather: hassSunny()}
		if c.busy {
			s.timers, s.playing, s.callButton = sampleTimers(), true, true
		}
		show8Clock = func() bool { return false }
		before := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
		before.draw(s)
		was := before.dateAt

		show8Clock = func() bool { return true }
		name := "clock-classic-" + c.pos + "-" + itoa(c.size)
		if c.busy {
			name += "-busy"
		}
		r := goldenDraw(t, name+"-show8", show8Wide, show8High, s)
		if r.dateAt.Dx() <= was.Dx() {
			t.Errorf("%s: the date is %d wide on a Show 8, no wider than the %d it was", name, r.dateAt.Dx(), was.Dx())
		}
		if r.dateAt.Max.Y > show8High {
			t.Errorf("%s: the date's foot %d is off the screen", name, r.dateAt.Max.Y)
		}
	}
}
