//go:build spot

package display

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
)

func assistantShowsPage(d *Display, page string) bool { return d.showPageSpot(page) }

func standinForecastUp(d *Display) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.menuOpen && d.menuMode == modeWeather
}

// A weather question answered while a menu is open leaves the menu be, as the weather face does: the
// add-on is not asked, which would close the menu for its page.
func TestStandInNotOverAnOpenMenu(t *testing.T) {
	h, d := useStandInHost(t)
	refreshStandIns()
	d.setWeatherPage("Live Weather (Add-on)")
	d.mu.Lock()
	d.openMenu(modeVolume, "")
	d.weatherArmed, d.view = true, voice.State{Phase: "speaking"}
	d.mu.Unlock()
	d.changed(voice.State{Phase: "idle"})
	time.Sleep(50 * time.Millisecond)
	if n, _ := h.counts(); n != 0 {
		t.Errorf("page.show sent %d times over an open menu", n)
	}
	d.mu.Lock()
	open, mode, asked := d.menuOpen, d.menuMode, d.addon.standin.id
	d.mu.Unlock()
	if !open || mode != modeVolume || asked != "" {
		t.Errorf("menu open %v mode %v, stand-in %q", open, mode, asked)
	}
}
