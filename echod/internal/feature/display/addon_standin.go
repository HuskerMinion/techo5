//go:build !dot

package display

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	esphome "github.com/ygelfand/go-esphome-device"
)

// Stand-in pages (standin1, pkg/addonapi/standin.go, #903): Weather page chooses what comes up for
// the weather: TECHO5's own forecast page, or an installed add-on granted screen.standin that names
// "weather" in its stands_in, listed as "Name (Add-on)" and stored in config.Screen.WeatherPage as
// "addon:<id>". The select is offered (Home Assistant, the setup page) only while there is such an
// add-on, and is reset to TECHO5 when the chosen one is removed or loses the capability, once the
// add-on supervisor has finished loading from disk.
//
// With an add-on chosen, the three ways the forecast page comes up send it page.show instead: a
// weather question once the answer is done (why "question"), the assistant asking for the weather or
// radar page (the same path), and a tap on the clock's weather (why "tap"). Everything else that puts
// the forecast up (a Home Assistant action, the settings sheet, alerts, the radar's own pages) stays
// TECHO5's. The add-on then has addonapi.StandInOpenWindow to screen.open its page; if it is not
// running, is not connected, or has not opened within addonapi.StandInFallback, the device puts its
// own page up, so a question never leaves the screen as it was. A page brought up by a question
// closes after addonapi.StandInQuestionShow without a touch, as the forecast page does; one brought
// up by a tap stays until closed. page.hide goes to the add-on when the page it put up leaves the
// screen, whether closed, timed out or outranked.

// What brought a stand-in page up, for the display's files without the add-on API's import.
const (
	standinWhyQuestion = addonapi.PageWhyQuestion
	standinWhyTap      = addonapi.PageWhyTap
)

// standinTECHO5 is Weather page's first choice, the device's own forecast page. A product name, so
// not translated.
const standinTECHO5 = "TECHO5"

// standinPrefix starts a WeatherPage value that names an add-on: "addon:<id>".
const standinPrefix = "addon:"

// standinUI is a page.show sent and what became of it, in addonUI under Display.mu.
type standinUI struct {
	id     string    // the add-on told, "" for none
	page   string    // addonapi.StandInWeather
	why    string    // addonapi.PageWhyQuestion or PageWhyTap
	asked  time.Time // when page.show was sent
	opened time.Time // when the add-on brought its page up for it, zero until then
	seen   bool      // its page has been in view since it opened
	// fallback puts the device's own page up instead; it runs under Display.mu.
	fallback func()
}

// standinHost is the part of addonhost.Host stand-in pages use.
type standinHost interface {
	StandInAddons(page string) []addonhost.StandInAddon
	FacesLoaded() bool
	ShowStandIn(id string, ev addonapi.PageShow) bool
	HideStandIn(id, page string)
}

// addonStandInHost is the device's add-on host, or nil where add-ons do not run; a variable for tests.
var addonStandInHost = func() standinHost {
	if !addons.Here {
		return nil
	}
	return addonhost.Get()
}

// standinRunning is whether add-on id is running now; a variable for tests.
var standinRunning = addonRunning

// standinChoice is one of Weather page's choices: its label, and its WeatherPage value.
type standinChoice struct{ label, value string }

// standinTable is Weather page's choices, TECHO5 first; nil while no add-on stands in for it. Rebuilt
// whenever the installed add-ons change, and read lock-free.
var standinTable atomic.Pointer[[]standinChoice]

// standinSel holds the Weather page select and the display's wake, under mu.
var standinSel struct {
	mu   sync.Mutex
	wake func()
	opts *component.Options
}

// standinListen and standinRefreshMu are as addonFacesListen and faceRefreshMu.
var (
	standinListen    sync.Once
	standinRefreshMu sync.Mutex
)

// weatherPageChoices is Weather page's choices now: TECHO5 alone while no add-on stands in.
func weatherPageChoices() []standinChoice {
	if t := standinTable.Load(); t != nil {
		return *t
	}
	return []standinChoice{{label: standinTECHO5}}
}

// weatherPageLabels is weatherPageChoices' labels.
func weatherPageLabels() []string {
	all := weatherPageChoices()
	out := make([]string, len(all))
	for i, c := range all {
		out[i] = c.label
	}
	return out
}

// weatherPageOffered is whether Weather page has anything to choose: an add-on stands in for it.
func weatherPageOffered() bool { return len(weatherPageChoices()) > 1 }

// weatherPageNow is the label of the Weather page in force: TECHO5 for an add-on no longer offered.
func weatherPageNow() string {
	v := config.Get().Screen.WeatherPage
	for _, c := range weatherPageChoices() {
		if c.value == v {
			return c.label
		}
	}
	return standinTECHO5
}

// weatherStandIn is the add-on chosen to stand in for the forecast page, "" for TECHO5's own.
func weatherStandIn() string {
	id, ok := strings.CutPrefix(config.Get().Screen.WeatherPage, standinPrefix)
	if !ok || id == "" {
		return ""
	}
	if !slices.ContainsFunc(weatherPageChoices(), func(c standinChoice) bool { return c.value == standinPrefix+id }) {
		return ""
	}
	return id
}

// weatherPageSelect is Weather page in Home Assistant, offered while an add-on stands in for the
// forecast page (Entities).
func weatherPageSelect(d *Display) *esphome.Select {
	s := &esphome.Select{
		Base: esphome.Base{
			ObjectID: "screen_weather_page",
			Name:     "Weather page",
			Icon:     "mdi:weather-partly-cloudy",
			Category: esphome.CategoryConfig,
		},
		Options: weatherPageLabels(),
	}
	s.OnCommand = func(v string) { d.setWeatherPage(v) }
	return s
}

// setWeatherPage saves Weather page by its label, and tells Home Assistant.
func (d *Display) setWeatherPage(label string) {
	choices := weatherPageChoices() // once: a refresh may replace the table meanwhile
	i := slices.IndexFunc(choices, func(c standinChoice) bool { return c.label == label })
	if i < 0 {
		return
	}
	c := choices[i]
	if err := config.Set().Screen().WeatherPage(c.value); err != nil {
		slog.Error("saving the weather page failed", "err", err)
		return
	}
	if d.weatherPageSel != nil {
		d.weatherPageSel.Set(c.label)
	}
	slog.Info("setting changed", "setting", "screen_weather_page", "using", c.label)
}

// standinStart wires Weather page to the installed add-ons as the display is built.
func (d *Display) standinStart() {
	d.weatherPageSel = weatherPageSelect(d)
	standinSel.mu.Lock()
	standinSel.wake, standinSel.opts = d.wake, component.NewOptions(d.weatherPageSel)
	standinSel.mu.Unlock()
	if !addons.Here {
		return
	}
	addonhost.Get().WatchStandIns()
	standinListen.Do(func() {
		addonhost.StandInsChanged.Listen(func(struct{}) { go refreshStandIns() })
	})
	refreshStandIns()
}

// refreshStandIns rebuilds Weather page's choices from the installed add-ons, resets it to TECHO5 when
// the chosen add-on is gone (once the supervisor has loaded), and has Home Assistant read the select
// again when it came, went or changed.
func refreshStandIns() {
	h := addonStandInHost()
	if h == nil {
		return
	}
	standinRefreshMu.Lock()
	defer standinRefreshMu.Unlock()
	list := h.StandInAddons(addonapi.StandInWeather)
	all := []standinChoice{{label: standinTECHO5}}
	taken := map[string]bool{standinTECHO5: true}
	for _, a := range list {
		c := standinChoice{label: a.Name + " (Add-on)", value: standinPrefix + a.ID}
		// Every label distinct, as Clock style's are, so a choice by label names one add-on.
		for base, n := c.label, 2; taken[c.label]; n++ {
			c.label = base + " [" + a.ID + "]"
			if taken[c.label] {
				c.label = fmt.Sprintf("%s [%s %d]", base, a.ID, n)
			}
		}
		taken[c.label] = true
		all = append(all, c)
	}
	was := weatherPageLabels()
	if len(list) == 0 {
		standinTable.Store(nil)
	} else {
		standinTable.Store(&all)
	}
	if v := config.Get().Screen.WeatherPage; v != "" && h.FacesLoaded() {
		if !slices.ContainsFunc(all, func(c standinChoice) bool { return c.value == v }) {
			if err := config.Set().Screen().WeatherPage(""); err != nil {
				slog.Error("display: resetting a removed add-on's weather page failed", "err", err)
			} else {
				slog.Info("display: the weather page's add-on is gone; back to TECHO5's", "was", v)
			}
		}
	}
	standinSel.mu.Lock()
	wake, opts := standinSel.wake, standinSel.opts
	standinSel.mu.Unlock()
	if opts != nil {
		now := weatherPageLabels()
		opts.Set(now)
		if sel := opts.Select(); sel != nil {
			sel.Set(weatherPageNow())
		}
		if !slices.Equal(was, now) {
			// The select comes or goes with the add-ons, and Home Assistant reads entities and their
			// options only as it connects.
			slog.Info("display: the weather pages on offer changed", "addons", len(list))
			turnReconnect()
		}
	}
	if wake != nil {
		wake()
	}
}

// standinWeatherLocked sends page.show to the add-on chosen for the forecast page, if there is one,
// and says whether it took the page over: when it did, the caller puts nothing up itself, and fallback
// (run under Display.mu) puts the device's own page up if the add-on does not open its page
// in time. Under Display.mu.
func (d *Display) standinWeatherLocked(why string, radar bool, fallback func()) bool {
	id := weatherStandIn()
	h := addonStandInHost()
	if id == "" || h == nil {
		return false
	}
	now := time.Now()
	d.addon.standin = standinUI{id: id, page: addonapi.StandInWeather, why: why, asked: now, fallback: fallback}
	if d.addon.page == id {
		// Its page is up already: it will not screen.open it again, so this ask is answered now, and a
		// question's page stays its full time from here.
		d.addon.standin.opened, d.addon.touched = now, now
		if why == addonapi.PageWhyQuestion {
			time.AfterFunc(addonapi.StandInQuestionShow+50*time.Millisecond, d.wake)
		}
	}
	ev := addonapi.PageShow{Page: addonapi.StandInWeather, Why: why, Radar: radar, Entity: config.Get().Home.WeatherEntity()}
	standinSends.Add(1)
	go func() {
		defer standinSends.Done()
		// Not when the ask was dropped meanwhile (a dashboard, "go home"): page.show would open the
		// add-on's window again over what came after it.
		d.mu.Lock()
		dropped := !d.addon.standin.asked.Equal(now)
		d.mu.Unlock()
		if dropped {
			return
		}
		if !standinRunning(id) || !h.ShowStandIn(id, ev) {
			slog.Info("screen: the weather page's add-on is not there; TECHO5's page instead", "addon", id)
			d.standinFallBack(now, true) // answered already when its page was up: falls back all the same
			return
		}
		// Dropped while page.show was going out: take back the window it opened. Not when a newer ask of
		// the same add-on replaced this one: its window is that ask's now.
		d.mu.Lock()
		cur := d.addon.standin
		d.mu.Unlock()
		if !cur.asked.Equal(now) && cur.id != id {
			h.HideStandIn(id, addonapi.StandInWeather)
			return
		}
		slog.Info("screen: weather page asked of an add-on", "addon", id, "why", why, "radar", radar)
	}()
	time.AfterFunc(addonapi.StandInFallback+50*time.Millisecond, d.wake)
	return true
}

// standinSends counts the page.show sends under way, so a test can wait for them before it puts back
// the hooks they call (standinRunning, addonStandInHost).
var standinSends sync.WaitGroup

// standinWeather is standinWeatherLocked taking Display.mu.
func (d *Display) standinWeather(why string, radar bool, fallback func()) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.standinWeatherLocked(why, radar, fallback)
}

// standinFallBack puts the device's own page up for the page.show sent at asked, if it is still
// waiting on the add-on, or with force, still the ask in hand though counted as answered (its page was up
// when it was asked, and page.show then could not be sent).
func (d *Display) standinFallBack(asked time.Time, force bool) {
	d.mu.Lock()
	st := d.addon.standin
	waiting := st.id != "" && st.asked.Equal(asked) && (st.opened.IsZero() || force)
	if waiting {
		// Cleared and fallen back in one hold of the lock: a dashboard or "go home" asked for after
		// this finds the device's own page up and drops it, or finds the ask in hand and drops that.
		d.addon.standin = standinUI{}
		if st.fallback != nil {
			st.fallback()
		}
	}
	d.mu.Unlock()
	if !waiting {
		return
	}
	// The add-on's window for screen.open ends with the fallback: a page it opens late would
	// otherwise come up over the device's own page, unasked by then.
	if h := addonStandInHost(); h != nil {
		h.HideStandIn(st.id, st.page)
	}
	d.wake()
}

// standinOpenedLocked is the add-on's page coming up (openAddon): it is the page.show answered when
// the add-on was asked and it is within its window. Under Display.mu.
func (d *Display) standinOpenedLocked(id string, now time.Time) {
	st := &d.addon.standin
	if st.id != id || !st.opened.IsZero() || now.Sub(st.asked) > addonapi.StandInOpenWindow {
		return
	}
	st.opened = now
	if st.why == addonapi.PageWhyQuestion {
		time.AfterFunc(addonapi.StandInQuestionShow+50*time.Millisecond, d.wake)
	}
}

// standinSettle follows a page.show as each frame ends (addonSettle): the device's own page when the
// add-on's has not come in time, a question's page closed once untouched for as long as the forecast
// page stays, and page.hide once the page that came up is no longer in view.
func (d *Display) standinSettle(inView string, now time.Time) {
	h := addonStandInHost()
	d.mu.Lock()
	st := d.addon.standin
	if st.id == "" {
		d.mu.Unlock()
		return
	}
	if st.opened.IsZero() {
		d.mu.Unlock()
		if now.Sub(st.asked) > addonapi.StandInFallback {
			slog.Info("screen: the weather page's add-on did not open its page; TECHO5's page instead", "addon", st.id)
			d.standinFallBack(st.asked, false)
		}
		return
	}
	hide, closed := false, ""
	switch {
	case inView == st.id:
		d.addon.standin.seen = true
		if st.why == addonapi.PageWhyQuestion && d.addon.page == st.id && now.Sub(d.addon.touched) >= addonapi.StandInQuestionShow {
			// As the forecast page: a question's page goes once it has stood untouched for its time,
			// put away as closeAddon does so the add-on does not bring it straight back on the same ask.
			closed = d.closeAddonLocked()
			hide = true
			slog.Info("screen: the add-on's weather page timed out", "addon", st.id)
		}
	case st.seen || d.addon.page != st.id:
		// Closed, gone, or something more pressing over it: the add-on can stop drawing it.
		hide = true
	}
	if hide {
		d.addon.standin = standinUI{}
	}
	d.mu.Unlock()
	addonLeft(closed)
	if hide && h != nil {
		h.HideStandIn(st.id, st.page)
		d.wake()
	}
}

// standinDropLocked forgets the page.show in hand for something asked for after it (a dashboard, "go
// home") that it must not cover: the device's own page does not come up in its place, and the add-on's
// page, when up for it, is put away as closeAddon does. standinDropped tells the add-on once
// Display.mu is let go. Under Display.mu.
func (d *Display) standinDropLocked() (st standinUI, closed string) {
	st = d.addon.standin
	if st.id == "" {
		return standinUI{}, ""
	}
	d.addon.standin = standinUI{}
	if !st.opened.IsZero() && d.addon.page == st.id {
		closed = d.closeAddonLocked()
	}
	return st, closed
}

// standinDropped tells the add-on what standinDropLocked did: page.hide, which also ends the window
// page.show opened for screen.open, and Left when its page was put away.
func (d *Display) standinDropped(st standinUI, closed string) {
	if st.id == "" {
		return
	}
	addonLeft(closed)
	if h := addonStandInHost(); h != nil {
		h.HideStandIn(st.id, st.page)
	}
	d.wake()
}
