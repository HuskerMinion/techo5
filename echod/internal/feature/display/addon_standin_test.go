//go:build !dot

package display

import (
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeStandInHost is the add-on host as stand-in pages use it.
type fakeStandInHost struct {
	mu     sync.Mutex
	addons []addonhost.StandInAddon
	loaded bool
	tell   bool // what ShowStandIn answers
	shows  []addonapi.PageShow
	hides  []string
}

func (h *fakeStandInHost) StandInAddons(page string) []addonhost.StandInAddon {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []addonhost.StandInAddon
	for _, a := range h.addons {
		if slices.Contains(a.Pages, page) {
			out = append(out, a)
		}
	}
	return out
}

func (h *fakeStandInHost) FacesLoaded() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.loaded }

func (h *fakeStandInHost) ShowStandIn(id string, ev addonapi.PageShow) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tell {
		h.shows = append(h.shows, ev)
	}
	return h.tell
}

func (h *fakeStandInHost) HideStandIn(id, page string) {
	h.mu.Lock()
	h.hides = append(h.hides, id+" "+page)
	h.mu.Unlock()
}

func (h *fakeStandInHost) counts() (shows, hides int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.shows), len(h.hides)
}

func useStandInHost(t *testing.T) (*fakeStandInHost, *Display) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	h := &fakeStandInHost{loaded: true, tell: true,
		addons: []addonhost.StandInAddon{{ID: "techo5-weather", Name: "Live Weather", Pages: []string{addonapi.StandInWeather}}}}
	d := &Display{poke: make(chan struct{}, 1)}
	oldHost, oldRe, oldRun := addonStandInHost, turnReconnect, standinRunning
	addonStandInHost = func() standinHost { return h }
	turnReconnect = func() {}
	standinRunning = func(string) bool { return true }
	t.Cleanup(func() {
		addonStandInHost, turnReconnect, standinRunning = oldHost, oldRe, oldRun
		standinTable.Store(nil)
		standinSel.mu.Lock()
		standinSel.opts, standinSel.wake = nil, nil
		standinSel.mu.Unlock()
		_ = config.Set().Screen().WeatherPage("")
	})
	d.weatherPageSel = weatherPageSelect(d)
	return h, d
}

func eventuallyTrue(t *testing.T, what string, f func() bool) {
	t.Helper()
	for range 200 {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("waited too long for %s", what)
}

// Weather page is offered only while an add-on stands in for the forecast, lists it as
// "Name (Add-on)" after TECHO5, keeps the choice before the add-ons have loaded, and goes back to
// TECHO5 when the add-on is removed.
func TestWeatherPageChoiceAndReset(t *testing.T) {
	h, d := useStandInHost(t)
	h.addons = nil
	refreshStandIns()
	if weatherPageOffered() {
		t.Fatal("Weather page offered with no add-on to choose")
	}
	h.addons = []addonhost.StandInAddon{{ID: "techo5-weather", Name: "Live Weather", Pages: []string{addonapi.StandInWeather}}}
	refreshStandIns()
	if got := weatherPageLabels(); !slices.Equal(got, []string{"TECHO5", "Live Weather (Add-on)"}) {
		t.Fatalf("Weather page offers %q", got)
	}
	d.setWeatherPage("Live Weather (Add-on)")
	if weatherStandIn() != "techo5-weather" || weatherPageNow() != "Live Weather (Add-on)" {
		t.Fatalf("chosen: %q, %q", weatherStandIn(), weatherPageNow())
	}
	d.setWeatherPage("Nothing like it")
	if weatherStandIn() != "techo5-weather" {
		t.Fatal("an unknown label changed the choice")
	}

	// Before the add-ons have loaded from disk, a missing add-on keeps the choice.
	h.loaded, h.addons = false, nil
	refreshStandIns()
	if config.Get().Screen.WeatherPage != "addon:techo5-weather" {
		t.Fatal("reset before the add-ons loaded")
	}
	if weatherStandIn() != "" {
		t.Error("an add-on not installed was asked for the weather page")
	}
	h.loaded = true
	refreshStandIns()
	if config.Get().Screen.WeatherPage != "" || weatherPageOffered() {
		t.Errorf("after removal: %q, offered %v", config.Get().Screen.WeatherPage, weatherPageOffered())
	}
}

// With TECHO5 chosen, nothing is asked of an add-on.
func TestWeatherPageTECHO5(t *testing.T) {
	h, d := useStandInHost(t)
	refreshStandIns()
	if d.standinWeather(standinWhyQuestion, false, func() { t.Error("fallback with TECHO5 chosen") }) {
		t.Fatal("an add-on took the weather page with TECHO5 chosen")
	}
	time.Sleep(50 * time.Millisecond)
	if n, _ := h.counts(); n != 0 {
		t.Errorf("page.show sent %d times", n)
	}
}

// A question: page.show, the add-on opens its page in time, the page stays while touched and goes
// once untouched for as long as the forecast page stays, with page.hide.
func TestWeatherPageQuestion(t *testing.T) {
	h, d := useStandInHost(t)
	refreshStandIns()
	d.setWeatherPage("Live Weather (Add-on)")
	var fell atomic.Bool
	if !d.standinWeather(standinWhyQuestion, true, func() { fell.Store(true) }) {
		t.Fatal("the add-on did not take the weather page")
	}
	eventuallyTrue(t, "page.show", func() bool { n, _ := h.counts(); return n == 1 })
	if ev := h.shows[0]; ev.Page != addonapi.StandInWeather || ev.Why != addonapi.PageWhyQuestion || !ev.Radar {
		t.Errorf("page.show = %+v", ev)
	}
	d.openAddon("techo5-weather", "Live Weather")
	now := time.Now()
	d.standinSettle("techo5-weather", now)
	d.standinSettle("techo5-weather", now.Add(addonapi.StandInFallback+time.Second))
	if fell.Load() {
		t.Fatal("TECHO5's page came up though the add-on opened its own")
	}
	if _, hides := h.counts(); hides != 0 {
		t.Fatal("page.hide while the page was up")
	}
	// Untouched for its time: closed, with page.hide.
	d.mu.Lock()
	d.addon.touched = now.Add(-addonapi.StandInQuestionShow)
	d.mu.Unlock()
	d.standinSettle("techo5-weather", now)
	d.mu.Lock()
	up := d.addon.page
	d.mu.Unlock()
	if _, hides := h.counts(); hides != 1 || up != "" {
		t.Errorf("after its time: %d hides, page %q up", hides, up)
	}
}

// A tap: the page stays however long it is left, and page.hide goes once it is closed.
func TestWeatherPageTap(t *testing.T) {
	h, d := useStandInHost(t)
	refreshStandIns()
	d.setWeatherPage("Live Weather (Add-on)")
	if !d.standinWeather(standinWhyTap, false, func() { t.Error("fallback") }) {
		t.Fatal("the add-on did not take the weather page")
	}
	eventuallyTrue(t, "page.show", func() bool { n, _ := h.counts(); return n == 1 })
	d.openAddon("techo5-weather", "Live Weather")
	d.mu.Lock()
	d.addon.touched = time.Now().Add(-time.Hour)
	d.mu.Unlock()
	d.standinSettle("techo5-weather", time.Now())
	if _, hides := h.counts(); hides != 0 {
		t.Fatal("a tapped page timed out")
	}
	// Outranked or closed: no longer in view.
	d.standinSettle("", time.Now())
	if _, hides := h.counts(); hides != 1 {
		t.Error("no page.hide once the page left the screen")
	}
}

// The add-on not opening its page within StandInFallback, or not running at all, puts TECHO5's page
// up instead, and a late open is not the stand-in's.
func TestWeatherPageFallsBack(t *testing.T) {
	h, d := useStandInHost(t)
	refreshStandIns()
	d.setWeatherPage("Live Weather (Add-on)")
	var fell atomic.Int32
	d.standinWeather(standinWhyQuestion, false, func() { fell.Add(1) })
	d.standinSettle("", time.Now())
	if fell.Load() != 0 {
		t.Fatal("fell back before its time")
	}
	d.standinSettle("", time.Now().Add(addonapi.StandInFallback+100*time.Millisecond))
	if fell.Load() != 1 {
		t.Fatal("no fallback when the add-on did not open its page")
	}
	d.standinSettle("", time.Now().Add(time.Minute))
	if fell.Load() != 1 {
		t.Error("fell back twice")
	}

	// Not running.
	standinRunning = func(string) bool { return false }
	d.standinWeather(standinWhyTap, false, func() { fell.Add(1) })
	eventuallyTrue(t, "the fallback for an add-on not running", func() bool { return fell.Load() == 2 })

	// Running, but not connected: page.show not sent.
	standinRunning = func(string) bool { return true }
	h.mu.Lock()
	h.tell = false
	h.mu.Unlock()
	d.standinWeather(standinWhyTap, false, func() { fell.Add(1) })
	eventuallyTrue(t, "the fallback for an add-on not told", func() bool { return fell.Load() == 3 })
}
