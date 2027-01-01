package addonapi

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// Stand-in pages (standin1, #903): an add-on with the screen.standin capability can stand in for one
// of TECHO5's own pages, for now only the forecast page, when the owner chooses it. Its addon.json
// names the pages it offers ("stands_in": ["weather"]), and the device offers it on a select for that
// page (Weather page: TECHO5, or "Live Weather (Add-on)"). Once chosen, wherever the device would put
// its own page up it sends the add-on page.show instead; the add-on brings its page up (screen.open,
// allowed for StandInOpenWindow without counting against the usual rate limit), and gets page.hide
// when that page comes down or something outranks it. The screen is never left blank: if the add-on
// is not running or has not opened its page within StandInFallback, the device puts its own page up.
//
// It is written as a general way for an add-on page to stand in for one of the device's own, so later
// pages can join StandInPages without a new API level; an add-on ignores fields of PageShow it does
// not know, so new ones (Day, Place) can be filled in later too.

// LevelStandin1 is an add-on's page standing in for one of TECHO5's own (screen.standin).
const LevelStandin1 = "standin1"

// CapScreenStandIn ("standin1") lets the owner choose the add-on's page in place of one of the
// device's own pages, those its addon.json names in stands_in. It needs CapScreen, and is not for a
// device without a screen.
const CapScreenStandIn = "screen.standin"

// StandInWeather is the forecast page: after a weather question, when the assistant asks for the
// weather or radar page, and on a tap of the clock's weather.
const StandInWeather = "weather"

// StandInPages are the pages an add-on may stand in for (addon.json's stands_in); the catalog and
// the device refuse any other.
var StandInPages = []string{StandInWeather}

// Stand-in pages, with the screen.standin capability. Both arrive on Events.
const (
	EventPageShow = "page.show"
	EventPageHide = "page.hide"
)

// PageShow.Why values: what brought the page up.
const (
	// PageWhyQuestion is a question answered, or the assistant asking for the page. The device takes
	// the page down after the same time as its own (StandInQuestionShow) unless it is touched.
	PageWhyQuestion = "question"
	// PageWhyTap is a tap on the clock's weather: the page stays until it is closed.
	PageWhyTap = "tap"
)

// StandInOpenWindow is how long after page.show the add-on may bring its page up with screen.open
// without counting against the usual rate limit, as ScreenOpenWindow is after a tap.
const StandInOpenWindow = ScreenOpenWindow

// StandInFallback is how long the device waits after page.show for the add-on's page before putting
// up its own: the screen is never left blank.
const StandInFallback = 2 * time.Second

// StandInQuestionShow is how long a page brought up by a question stays when it is not touched, as
// the device's own forecast page does.
const StandInQuestionShow = 30 * time.Second

// PageShow is the data of a page.show event: put the page up now. Page is one of StandInPages; Why
// is PageWhyQuestion or PageWhyTap; Radar asks for the rain map rather than the forecast, which an
// add-on that has none leaves to the device by opening nothing. Entity is the weather entity the
// device's Weather source is set to, "" for none, so the page shows the forecast the clock does. Day
// and Place are reserved and null for now: later, the day a question asked about and another town
// the assistant answered about. An add-on must ignore fields it does not know.
type PageShow struct {
	Page   string          `json:"page"`
	Why    string          `json:"why"`
	Radar  bool            `json:"radar"`
	Entity string          `json:"entity"`
	Day    json.RawMessage `json:"day"`
	Place  json.RawMessage `json:"place"`
}

// PageHide is the data of a page.hide event: the page that was shown for page.show came down or was
// outranked, so the add-on can stop drawing it.
type PageHide struct {
	Page string `json:"page"`
}

// ValidStandsIn checks addon.json's stands_in: each one of StandInPages, none twice.
func ValidStandsIn(pages []string) error {
	for i, p := range pages {
		if !slices.Contains(StandInPages, p) {
			return fmt.Errorf("stands_in: %q is not a page an add-on can stand in for (%v)", p, StandInPages)
		}
		if slices.Contains(pages[:i], p) {
			return fmt.Errorf("stands_in: %q is named twice", p)
		}
	}
	return nil
}
