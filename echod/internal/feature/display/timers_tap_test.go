//go:build !dot && !spot

package display

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
)

// The running timers on the clock are a tap that opens Alarms & Timers, in every timer style, where they
// are drawn and nowhere else; with no timer running there is nothing to tap (D#850).
func TestTheClocksTimersAreATap(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	previewFont(t)
	t.Cleanup(func() { _ = config.Set().Screen().TimerStyle("") })
	at := time.Date(2026, 9, 16, 14, 7, 38, 0, time.Local)
	run := []timer.Countdown{
		{Name: "pasta", Left: 272 * time.Second, Total: 10 * time.Minute, Active: true},
		{Name: "oven", Left: 9 * time.Minute, Total: 20 * time.Minute, Active: true},
		{Name: "tea", Left: 11 * time.Minute, Total: 12 * time.Minute, Active: true},
		{Name: "eggs", Left: 14 * time.Minute, Total: 15 * time.Minute, Active: true},
	}
	for _, style := range []string{timerLine, timerRing, timerBanner, timerCorner, timerBig} {
		t.Run(style, func(t *testing.T) {
			if err := config.Set().Screen().TimerStyle(style); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
			r := newRenderer(img)
			r.draw(scene{now: at, phase: "idle", timers: run})
			r.weatherMu.Lock()
			zone := r.timersAt
			r.weatherMu.Unlock()
			if zone.Empty() {
				t.Fatal("the timers drew no tap")
			}
			mid := image.Pt((zone.Min.X+zone.Max.X)/2, (zone.Min.Y+zone.Max.Y)/2)
			if !r.timersTapped(mid) {
				t.Errorf("a tap at the middle of the timers %v did not land on them", zone)
			}
			// Big puts the countdown in the clock's place; every other style keeps clear of the clock.
			if clock := image.Pt(showWide/2, showHigh/3); style != timerBig && clock.In(zone) {
				t.Errorf("the timers' tap %v covers the clock's middle", zone)
			}

			r.draw(scene{now: at, phase: "idle"})
			if r.timersTapped(mid) {
				t.Error("with no timer running, the timers' place is still a tap")
			}
		})
	}
}
