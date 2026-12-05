//go:build !dot && !spot

package display

import (
	"image"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	feature "github.com/HuskerMinion/techo5/echod/internal/feature/yzrs"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	core "github.com/HuskerMinion/techo5/echod/internal/yzrs"
)

var yzrsRenderer struct {
	sync.Once
	r *core.Renderer
}

func showYZRS(s scene) bool {
	return feature.Get().Enabled() && s.phase == "idle" && !s.ring.any() && s.call.Phase == phone.Idle &&
		!s.showSheet && !s.showWifi && !s.showDrawer && !s.showCamera && !s.showDeck && !s.showDash &&
		!s.pin.open && !s.setupAsking && !s.bt.Pairing && !s.redClock && !s.showReminder &&
		!s.showAnnouncement && !s.announceRecording && s.popup == nil && !s.showAlert && !s.showCalendar &&
		!s.showWeather && !s.showRadar && !s.showVideo && !s.showVideoAsk
}
func (r *renderer) drawYZRS(s scene) bool {
	if r.w != 960 || r.h != 480 || !showYZRS(s) {
		return false
	}
	yzrsRenderer.Do(func() { yzrsRenderer.r, _ = core.NewRenderer() })
	if yzrsRenderer.r == nil {
		return false
	}
	frame := feature.Get().Frame(s.now)
	frame.Weather = core.Weather{Condition: s.weather.Condition, Temp: s.weather.Temp, Updated: s.weather.Updated}
	yzrsRenderer.r.Draw(r.dst, frame)
	return true
}
func (d *Display) yzrsTap(x, y int) {
	// Phase 2: the 更新 button is gone; the timeline has newer/older buttons.
	if dir, ok := core.ScrollAt(x, y); ok {
		feature.Get().Scroll(dir)
	}
	feature.Get().TapWake(x, y)
	if mode, ok := core.ModeAt(x, y); ok {
		feature.Get().Select(mode)
	}
	if image.Pt(x, y).In(image.Rect(846, 0, 960, 60)) {
		d.showSheet(true)
	}
	d.wake()
}

// yzrsSwipe takes a vertical swipe that starts on the YZRS timeline below the top
// band (phase 3A). It reports false for anything else, which stays upstream's:
// the sheet from the top band, the deck from the bottom edge, the volume elsewhere.
// Swipes arrive per notch with the point the finger went down, and a finger that
// moved is never a tap, so no tab, SETUP or button fires from a swipe.
func (d *Display) yzrsSwipe(g touch.Gesture) bool {
	if g.Y < topEdge {
		return false
	}
	dir := 1 // finger up: older posts come up
	if g.Kind == touch.SwipeDown {
		dir = -1
	}
	if !feature.Get().Swipe(g.X, g.Y, dir) {
		return false
	}
	d.wake()
	return true
}
