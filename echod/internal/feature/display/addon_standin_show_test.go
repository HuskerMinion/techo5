//go:build !dot && !spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func assistantShowsPage(d *Display, page string) bool { return d.showPage(page) }

func standinForecastUp(d *Display) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Now().Before(d.weatherUntil)
}

// A tap on the clock's weather, through gesture(): the add-on is asked with why "tap", and the
// forecast is not put up.
func TestStandInFromWeatherTap(t *testing.T) {
	h, d := useStandInHost(t)
	refreshStandIns()
	d.setWeatherPage("Live Weather (Add-on)")
	d.r = newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d.on, d.view = true, voice.State{Phase: "idle"}
	d.r.draw(scene{now: time.Now(), phase: "idle"})
	d.r.weatherMu.Lock()
	d.r.weatherAt = image.Rect(10, 10, 110, 60)
	d.r.weatherMu.Unlock()
	tapAt(d, image.Pt(40, 30))
	eventuallyTrue(t, "page.show", func() bool { n, _ := h.counts(); return n == 1 })
	h.mu.Lock()
	ev := h.shows[0]
	h.mu.Unlock()
	if ev.Why != addonapi.PageWhyTap || ev.Radar {
		t.Errorf("page.show = %+v", ev)
	}
	if standinForecastUp(d) {
		t.Error("the forecast came up while the add-on was asked")
	}
}
