//go:build !dot

package dashboard

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/redact"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// A drawn dashboard is sections laid out in columns, as Home Assistant lays out its own, each a stack
// of blocks: headings, grids of tiles, cards of rows, text, graphs, gauges, pictures. It is built from
// what Home Assistant says and rebuilt whenever any of it changes. Where it comes from is a source: the
// Rooms dashboard, or one of Home Assistant's own dashboards read card by card.

// Tile is one thing on the page: an icon, a name, and what it is doing.
type Tile struct {
	// Entity is the entity the tile shows, when it shows one: what a long press on it opens a sheet
	// for (a light's colors, a media player's music).
	Entity string
	Name   string
	Icon   string // an mdi name
	Value  string // what it is doing, in words in the screen's language: "On · 60%", "Closed", "72°"
	On     bool   // lit, open, playing: drawn in the accent color
	Gone   bool   // unavailable
	Tap    *Action
	// Adjust is a level a finger sliding along the tile sets: a light's brightness, a cover's
	// position, a thermostat's temperature.
	Adjust *Adjust
	// Switch draws a row's tap as a switch at its end, for something that is on or off.
	Switch bool
	// Color is the card's color, as Home Assistant's tile card takes it: the badge, and the whole
	// page when the tile is alone on it. Zero (no alpha) for the theme's.
	Color color.RGBA
	// Wide and High come from the card's grid_options. Wide spans the whole section instead of
	// sitting next to another tile; High is the height in tiles (0 and 1 both mean one).
	Wide bool
	High int
}

// Adjust is a tile's level: what it is now and how far it goes.
type Adjust struct {
	Entity   string
	Kind     string // brightness, position, temperature, speed, volume
	Value    float64
	Min, Max float64
	Step     float64
}

// Label is a level in words, as the tile shows it while it moves.
func (a Adjust) Label(v float64) string {
	if a.Kind == "temperature" {
		return trimNumber(v) + "°"
	}
	return fmt.Sprintf("%d%%", int(v+0.5))
}

// Snap is v on the level's steps, within its range.
func (a Adjust) Snap(v float64) float64 {
	v = min(max(v, a.Min), a.Max)
	if a.Step > 0 {
		v = a.Min + float64(int((v-a.Min)/a.Step+0.5))*a.Step
	}
	return v
}

// Action is what a tap on a tile does.
type Action struct {
	Entity  string         // the entity a toggle or service is about
	Service string         // "light.toggle"; empty for none
	Data    map[string]any // the service's data, with entity_id added when it has none (serviceData)
	View    string         // a dashboard view to go to instead, as a path: "home-refresh/climate"
}

// Block is one piece of a section: one of a heading, tiles, a card of rows, text, a graph, a gauge
// or a picture. Title is a card's own title, drawn inside it.
type Block struct {
	Heading string // a heading, with Right at its other end
	Right   string
	Tiles   []Tile
	Rows    []Tile // an entities card: one thing a line
	Title   string
	Text    []string // paragraphs
	// Marked is a markdown card's text with what structure it had kept: its headings, bullets, bold
	// words and the gaps where blank lines were (#757). Text has the same words as plain paragraphs,
	// for a card that fills the screen alone, whose words are drawn as large as they go.
	Marked []TextLine
	Graph  *Graph
	Gauge  *Gauge
	// Forecast is a weather forecast card: the weather now and the days to come (#758).
	Forecast *Forecast
	Picture  *Picture
	// Pictures is a gallery: a grid of nothing but pictures, laid out abreast as Columns asks, each
	// picture a tap of its own.
	Pictures []Picture
	Columns  int
	// Color is a heading's or markdown card's color, used when it is alone on the page. Zero for none.
	Color color.RGBA
}

// TextLine is one line of a markdown card: a heading, a bullet, a paragraph, or a gap where a blank
// line was.
type TextLine struct {
	Kind  string // heading, bullet, para, gap
	Level int    // a heading's: 1 for #, to 6
	Runs  []TextRun
}

// TextRun is words of a line in one weight.
type TextRun struct {
	Text string
	Bold bool
}

// Plain is the line's words without their weights.
func (t TextLine) Plain() string {
	var b strings.Builder
	for _, r := range t.Runs {
		b.WriteString(r.Text)
	}
	return b.String()
}

// Section is blocks that stay together, one column wide: a room, a section of a sections view, a card
// of a masonry view.
type Section struct {
	Blocks []Block
}

// Graph is a sensor's recent history as a line.
type Graph struct {
	Name, Icon, Value string
	Points            []float64 // oldest first; NaN where there is nothing yet
	// Color is the line's color, from the card or the entity entry in a history-graph card.
	// Zero (no alpha) for the theme's accent.
	Color color.RGBA
	// High comes from the card's grid_options.rows, clamped to four (0, 1 and 2 all keep the
	// default graph height; each row past two makes the card taller).
	High int
}

// Forecast is a weather forecast card as Home Assistant draws it: the weather now, as a tile has it,
// over the coming days (or hours), each with its name, its weather and its high and low.
type Forecast struct {
	Current         bool // the weather now is drawn (show_current)
	Name, Icon      string
	Condition, Temp string // "Partly cloudy", "22°"
	Gone            bool   // the entity is unavailable
	Tap             *Action
	Days            []hass.Day // none until the forecast has come, or when the card shows none
	Hourly          bool       // Days are hours, named by the hour rather than the day
	Max             int        // at most this many (forecast_slots); a narrow card fits fewer
}

// WeatherIcon is a weather condition's icon, for a forecast's day and a weather tile.
func WeatherIcon(cond string) string {
	switch cond {
	case "sunny":
		return "weather-sunny"
	case "clear-night":
		return "weather-night"
	case "cloudy":
		return "weather-cloudy"
	case "rainy":
		return "weather-rainy"
	case "pouring":
		return "weather-pouring"
	case "snowy":
		return "weather-snowy"
	case "snowy-rainy":
		return "weather-snowy-rainy"
	case "fog":
		return "weather-fog"
	case "hail":
		return "weather-hail"
	case "lightning":
		return "weather-lightning"
	case "lightning-rainy":
		return "weather-lightning-rainy"
	case "windy", "windy-variant":
		return "weather-windy"
	case "exceptional":
		return "alert-circle-outline"
	}
	return "weather-partly-cloudy"
}

// Gauge is a reading on an arc between its ends.
type Gauge struct {
	Name, Value string
	Frac        float64 // 0 to 1 along the arc
	Severity    string  // green, yellow, red, or empty for the accent
}

// Picture is an image: a camera's latest snapshot, or a picture card's.
type Picture struct {
	Name     string
	Image    image.Image // nil until it has arrived
	TooLarge bool        // it arrived, larger than the device will decode
	Failed   bool        // it could not be fetched or read, and will be asked for again
	// Shape is its own size when it is not drawn but its size is known: a picture too large to decode.
	// A picture with elements still has them placed on a frame of that shape.
	Shape image.Point
	Tap   *Action // the card's own tap_action; nil when a tap does nothing
	// Elements are a picture-elements card's: places on the picture, each a tap of its own, some
	// showing an entity. A picture with them is drawn whole, so they stay where they were put.
	Elements []Element
	// Weather is the card asking for the weather's rain or snow over its picture (techo5_weather).
	Weather bool
	// Fade is the card asking for a changed picture to fade in over the last one (techo5_fade), 0 when
	// it does not: the card's own number, new each time the dashboard is read, so that the screen knows
	// the card it drew last from another page's with the same picture. Never set on a camera.
	Fade uint64
}

// Weather is whether a picture on the page asks for the weather over it.
func (v Drawn) Weather() bool {
	for _, s := range v.Sections {
		for _, b := range s.Blocks {
			if b.Picture != nil && b.Picture.Weather {
				return true
			}
		}
	}
	return false
}

// Fades is whether a picture on the page, a card's or one of a gallery's, may fade in over the last one.
func (v Drawn) Fades() bool {
	for _, s := range v.Sections {
		for _, b := range s.Blocks {
			if b.Picture != nil && b.Picture.Fade != 0 {
				return true
			}
			for _, p := range b.Pictures {
				if p.Fade != 0 {
					return true
				}
			}
		}
	}
	return false
}

// Element is one of a picture-elements card's elements, placed as its style places it in Home
// Assistant: left and top name a point on the picture, and the element is moved by its own size from
// there, by half of it unless the style's transform says otherwise, so that it is centered on it.
type Element struct {
	X, Y           float64 // the point, as fractions of the picture's width and height
	W, H           float64 // its size, as fractions of the picture; 0 when the style gives none
	ShiftX, ShiftY float64 // how far it moves by its own size: -0.5 each, as Home Assistant has it
	Icon           string  // an icon's or a state icon's; empty for a place that is only tapped
	Label          string  // a state label's words, or a service button's
	On, Gone       bool
	Entity         string
	Tap            *Action // nil when a tap does nothing
	// Color is the style's color for its icon or words; zero for the theme's.
	Color color.RGBA
	// Hidden is an element its style makes invisible (opacity 0, a transparent color): only a tap.
	Hidden bool
}

// Drawn is the page as it stands.
type Drawn struct {
	Sections []Section
	// Rooms is the page a room at a time, while Dashboard as is Rooms and the dashboard has any (a
	// section with a heading card); empty, the page is drawn as Sections.
	Rooms   []Room
	Theme   Theme
	Problem string
	// Connect is a Problem that is the device having no access to Home Assistant: the screen offers
	// the way to the setup page's Connect to Home Assistant with it (#567).
	Connect bool
	Version uint64
}

// needs is what a source asks for once connected: entities to follow, templates to render, histories
// for graphs (entity to hours), pictures to fetch.
type needs struct {
	entities  []string
	templates []template
	graphs    map[string]int
	pictures  []wanted
	// precision is each entity's display precision, when the source has read the registry's display
	// listing already (the Rooms dashboard does, for its areas); otherwise the session reads it.
	// listing is that listing, which the entities' integrations and translation keys come from (haLook).
	precision map[string]int
	listing   []hass.Registered
	forecasts []forecastWant
	// clock is a card shown only at some times (a time condition): the page is looked at again each
	// minute, and at the moments in turns, as nothing from Home Assistant says when its time comes.
	clock bool
	turns []int // seconds into the day a time condition turns at, when that is within a minute
}

// forecastWant is a weather entity's forecast of a kind (daily, hourly, twice_daily) a card shows.
type forecastWant struct{ entity, kind string }

func (w forecastWant) key() string { return w.entity + "|" + w.kind }

// roomSource is a source that can be drawn a room at a time: one of Home Assistant's dashboards.
type roomSource interface {
	rooms(l look) []Room
}

// look is everything a source draws from.
type look struct {
	states   map[string]hass.LiveEntity
	rendered map[int]string
	history  map[string][]point
	pictures map[string]shot
	// precision is how many decimals each entity's number is shown with, as Home Assistant's
	// registry has it; an entity missing from it has none set (describe).
	precision map[string]int
	width     int // the screen's, for a card shown only on a wide or a narrow one
	// ha is Home Assistant's own icons and state words for the entities on the page; nil for none.
	ha *haLook
	// forecasts are the weather forecasts the page's cards show, by forecastWant.key.
	forecasts map[string][]hass.Day
	// room is the heading the cards are under in their section, often a room: an entity's own name
	// is shown without it in front, as on the Rooms dashboard (withoutRoom).
	room string
	// now is the time the page is drawn at, for a card shown only at some times; zero for the clock's.
	now time.Time
}

// source is where a drawn dashboard comes from.
type source interface {
	load(ctx context.Context, live *hass.Live) (needs, error)
	sections(l look) []Section
}

// template is text Home Assistant renders and renders again whenever what it reads changes: a
// markdown card's content, a Mushroom card's words.
type template struct {
	id   int
	text string
	vars map[string]any
}

// session is the live connection behind a drawn page.
type session struct {
	f   *Feature
	src source

	mu      sync.Mutex
	live    *hass.Live
	stopped bool
	// renewed is closed, and a new one made, each time live changes or the session stops: what a call
	// waiting for a connection waits on (liveFor).
	renewed  chan struct{}
	states   map[string]hass.LiveEntity
	rendered map[int]string
	pending  map[string]pending
	// levels is the entities whose level callLevel is seeing to, each with the newest level asked and
	// not yet sent (nil for none).
	levels   map[string]*levelAsk
	history  map[string][]point
	graphs   map[string]int // entity to hours shown, for trimming its history
	pictures map[string]shot
	// precision is each entity's display precision, read when the dashboard loads and again when
	// the entity registry changes (followPrecision); it is replaced whole, never changed in place.
	precision map[string]int
	ha        *haLook // replaced whole, as precision is
	forecasts map[string][]hass.Day
	width     int
	reload    bool // the connection was closed to read the dashboard again, not because it failed
	view      Drawn
	gen       int // f.recent's when the session began (recent.put)

	// hold is the page that was up when a tap went to this view, shown instead of this one until it
	// is ready (ready) or until holdUntil, whichever is first: a view and its picture take a fraction
	// of a second, and the page between, then "Loading the picture…", only flicker.
	hold      *Drawn
	holdUntil time.Time
	loaded    bool     // the dashboard has been read, and the pictures it shows are known
	wide      []string // its pictures kept as wide as the screen, by key: what a held page waits for

	// soon is a rebuild waiting to happen: a house changes a lot of entities at once, and the page
	// is rebuilt a few times a second at most, not once for each of them.
	soon *time.Timer
	// redraws says the page was rebuilt, to keepPictures: an image its server said not to keep is
	// fetched again on the next one. Set when the session is made, nil in a test's session by hand.
	redraws chan struct{}
}

// publishEvery is how often the page is rebuilt at most while entities change.
const publishEvery = 250 * time.Millisecond

// publishSoon rebuilds the page within publishEvery, once however many changes arrive meanwhile.
func (s *session) publishSoon() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.soon == nil {
		s.soon = time.AfterFunc(publishEvery, func() {
			s.mu.Lock()
			s.soon = nil
			s.mu.Unlock()
			s.publish()
		})
	}
}

// pending is what a tap or a slide asked of an entity, shown at once rather than when Home
// Assistant confirms it: a light that fades takes a second or two to say it is on, and a tile that
// waits for that feels broken. What Home Assistant says next replaces it.
type pending struct {
	at    time.Time
	flip  bool   // toggled: shown the other way
	value string // set to a level: shown as this
	on    bool
	// keepOn leaves whether the tile is lit alone: a level that is not the thing being on.
	keepOn bool
	// kind and level are a slide's: the level asked for, of that kind (Adjust.Kind), which the tile's
	// bar shows until Home Assistant says the entity has come to it (levelReached) or levelHold runs
	// out. A light fading to it, or one that answers first with the level it had, would otherwise
	// pull the bar back the moment the finger lifts, and walk it to the new level over a second.
	kind  string
	level float64
}

// asked notes what a call asks of entity, to show until Home Assistant says it is done: p, or with no p
// (a sheet's slider, a turn off) nothing, as what a slide asked before is not what to wait for and the
// next state says where it is. With s.mu held.
func (s *session) asked(entity string, p *pending) {
	if entity == "" {
		return
	}
	if p == nil {
		delete(s.pending, entity)
		return
	}
	p.at = time.Now()
	s.pending[entity] = *p
}

// heard keeps e as its entity's state, and lets go of what was asked of it once e says it is done.
// With s.mu held.
func (s *session) heard(e hass.LiveEntity) {
	s.states[e.ID] = e
	if p, ok := s.pending[e.ID]; !ok || levelReached(p, e) {
		delete(s.pending, e.ID)
	}
}

// levelHold is how long a slide's level is shown while Home Assistant says the entity is elsewhere.
const levelHold = 4 * time.Second

// levelReached is whether e says its entity has come to the level p asked for, or it never will be
// told: nothing of that kind to read, or levelHold gone by. Within half a step of it, or 1.5% of the
// range, is there: a light set to 54% reports 137 of 255, which reads 53.7, and a fan of three speeds
// set to 66.67% reports 67; a whole step would take the level it had, one step away, as come to.
func levelReached(p pending, e hass.LiveEntity) bool {
	if p.kind == "" || time.Since(p.at) > levelHold {
		return true
	}
	domain, _, _ := strings.Cut(e.ID, ".")
	a := adjustOf(e, domain)
	if a == nil || a.Kind != p.kind {
		return true
	}
	near := max(a.Step/2, (a.Max-a.Min)*0.015)
	return math.Abs(a.Value-p.level) <= near
}

// Drawn is the drawn dashboard for a screen width wide, connecting to Home Assistant if it is not
// already: the Rooms dashboard, or the one chosen. For the page that is up; CloseDrawn ends it.
func (f *Feature) Drawn(width int) Drawn {
	d := config.Get().Dashboard
	path := f.ActivePath()
	_, web := WebPage(path) // a dashcast web page, listed or no longer
	for _, k := range d.Known {
		web = web || k.Path == path && k.Streamed
	}
	if web {
		f.CloseDrawn()
		return Drawn{Problem: "This page can only be streamed: set Dashboard to Streamed, or pick another."}
	}
	f.mu.Lock()
	s := f.drawn
	if s == nil || f.drawnPath != path {
		var held *Drawn
		if s != nil {
			// A tap that went to this view keeps the page it was tapped on up until this one is ready.
			// Any other change, a dashboard chosen in setup or from Home Assistant, starts afresh and lets
			// the last one's pictures go.
			if f.navTo == path {
				s.mu.Lock()
				old := s.shown()
				s.mu.Unlock()
				held = &old
			} else {
				f.recent.empty()
			}
			safe.Go("drawn dashboard close", s.close)
		}
		var src source = &roomsSource{}
		if path != "" {
			src = newLovelace(path)
		}
		s = &session{f: f, src: src, width: width, states: map[string]hass.LiveEntity{}, rendered: map[int]string{}, pending: map[string]pending{},
			history: map[string][]point{}, graphs: map[string]int{}, pictures: map[string]shot{}, forecasts: map[string][]hass.Day{},
			gen: f.recent.generation(), redraws: make(chan struct{}, 1)}
		if held != nil {
			s.hold, s.holdUntil = held, time.Now().Add(holdFor)
			// Nothing else may say there is something new by then: a dashboard that never loads.
			time.AfterFunc(holdFor, func() { f.Changed.Emit(struct{}{}) })
		}
		f.drawn, f.drawnPath = s, path
		run := runDrawn
		safe.Go("drawn dashboard", func() { run(s) })
	}
	if f.navTo == path {
		f.navTo = ""
	}
	f.drawnUsed = time.Now()
	f.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shown()
}

// holdFor is the longest a page is held after a tap went to another view: long enough for a view
// and its pictures on a slow link, short enough that a picture that never comes doesn't leave the
// tap looking undone.
const holdFor = 1500 * time.Millisecond

// runDrawn keeps a session going; a variable so that a test can drive one by hand, without a Home
// Assistant.
var runDrawn = (*session).run

// shown is the page to draw: the one held from before a tap, while it is held, or this one. With
// s.mu held.
func (s *session) shown() Drawn {
	if s.hold != nil {
		if time.Now().Before(s.holdUntil) {
			return *s.hold
		}
		s.hold = nil
	}
	return s.view
}

// ready is whether the page can be shown in place of a held one: read, and with every picture kept
// as wide as the screen there, or said to be too large or not loading. A picture on a card shows
// "Loading" on its card alone, so it is not waited for. With s.mu held.
func (s *session) ready() bool {
	if !s.loaded {
		return false
	}
	for _, k := range s.wide {
		if _, has := s.pictures[k]; !has {
			return false
		}
	}
	return true
}

// seed starts the pictures from the ones kept between pages (recent), so a view opened again draws
// at once while its pictures are fetched again behind it, and notes what a held page waits for.
// With s.mu held.
func (s *session) seed(list []wanted) {
	s.wide = nil
	for _, w := range list {
		k := w.key()
		if _, has := s.pictures[k]; !has {
			if sh, ok := s.f.recent.get(k); ok {
				s.pictures[k] = sh
			}
		}
		if w.wide {
			s.wide = append(s.wide, k)
		}
	}
	s.loaded = true
}

// got is a picture as it arrives. While a page is held for this one, it is rebuilt at once rather
// than within publishEvery: the picture may be all it was waiting for.
func (s *session) got(key string, sh shot) {
	s.mu.Lock()
	// A camera's snapshot missed once leaves the last one up rather than saying it failed.
	if !sh.failed || s.pictures[key].img == nil {
		s.pictures[key] = sh
	}
	kept, holding := s.pictures[key], s.hold != nil
	s.mu.Unlock()
	s.f.recent.put(s.gen, key, kept)
	if holding {
		s.publish()
	} else {
		s.publishSoon()
	}
}

// CloseDrawn ends the drawn session, if there is one.
func (f *Feature) CloseDrawn() {
	f.mu.Lock()
	s := f.drawn
	f.drawn, f.navTo = nil, ""
	// Under f.mu, so a session asked for right after starts with the new generation.
	f.recent.empty()
	f.mu.Unlock()
	if s != nil {
		s.close()
	}
}

// Tap does what a tile's action says.
func (f *Feature) Tap(a Action) {
	if strings.HasPrefix(a.View, "#") {
		// A hash names something of the screen's own (LibraryPath, AlarmsPath, WeatherPath, RadarPath),
		// which the screen opens itself; on a screen without it, it is nowhere to go rather than a view
		// of that name.
		return
	}
	if a.View != "" {
		// A navigation path names the dashboard as well as the view: "home-refresh/climate".
		path := navPath(a.View)
		f.mu.Lock()
		f.navTo = path
		temp := f.tempActive
		if temp {
			// Navigating inside a temporary view stays in memory so the saved path is untouched
			// and flash is not written (#931).
			f.tempPath = path
			f.tempPathSet = true
		}
		f.mu.Unlock()
		if !temp {
			if err := config.Set().Dashboard().Path(path); err != nil {
				slog.Warn("dashboard: going to a view failed", "err", err)
				// A save that failed on the flash still changed the path in memory, and the view
				// changes all the same: it is still a navigate unless the path did not move.
				if config.Get().Dashboard.Path != path {
					f.mu.Lock()
					f.navTo = ""
					f.mu.Unlock()
				}
			}
			f.listBoards(config.Get().Dashboard)
		}
		f.Changed.Emit(struct{}{})
		return
	}
	f.mu.Lock()
	s := f.drawn
	f.mu.Unlock()
	if s == nil || a.Service == "" {
		return
	}
	domain, service, ok := strings.Cut(a.Service, ".")
	if !ok {
		return
	}
	data := serviceData(a)
	// A media player's play or pause, next and back reach the whole group when Music Assistant plays
	// there (transportTo). Which player that is takes a look at Home Assistant, so it is worked out with
	// the call, off the goroutine the finger is on. Only the tile's own player is routed: a card that
	// names a target of its own ("pause everywhere") keeps it.
	var route func() string
	own, _ := data["entity_id"].(string)
	other := false // a target of the card's own besides entities
	for _, k := range []string{"area_id", "device_id", "floor_id", "label_id"} {
		if _, has := data[k]; has {
			other = true
		}
	}
	if domain == "media_player" && a.Entity != "" && own == a.Entity && !other &&
		(service == "media_play_pause" || service == "media_next_track" || service == "media_previous_track") {
		route = func() string { return routeTransport(a.Entity) }
	}
	var p *pending
	if strings.HasSuffix(service, "toggle") || service == "media_play_pause" {
		p = &pending{flip: true}
	}
	s.callVia(a.Entity, domain, service, data, p, route)
}

// serviceData is what a tap's service is called with: the card's data and target, and the card's
// entity as the target when it names none. Not for an ESPHome device's own action
// (esphome.<node>_home_show_camera, say): it takes no entity, refuses any argument it does not have,
// and a picture of a camera whose tap showed that camera on a device failed with entity_id added.
func serviceData(a Action) map[string]any {
	data := map[string]any{}
	for k, v := range a.Data {
		data[k] = v
	}
	if _, has := data["entity_id"]; !has && a.Entity != "" && !strings.HasPrefix(a.Service, "esphome.") {
		data["entity_id"] = a.Entity
	}
	return data
}

// SetLevel sets a tile's level to v: a light's brightness, a cover's position, a thermostat's
// temperature.
func (f *Feature) SetLevel(a Adjust, v float64) {
	f.mu.Lock()
	s := f.drawn
	f.mu.Unlock()
	if s == nil {
		return
	}
	v = a.Snap(v)
	data := map[string]any{"entity_id": a.Entity}
	var domain, service string
	switch a.Kind {
	case "brightness":
		domain, service = "light", "turn_on"
		data["brightness_pct"] = int(v + 0.5)
		if v <= 0 {
			service = "turn_off"
			delete(data, "brightness_pct")
		}
	case "position":
		domain, service = "cover", "set_cover_position"
		data["position"] = int(v + 0.5)
	case "temperature":
		domain, service = "climate", "set_temperature"
		data["temperature"] = v
	case "speed":
		domain, service = "fan", "set_percentage"
		data["percentage"] = int(v + 0.5)
	case "volume":
		domain, service = "media_player", "volume_set"
		data["volume_level"] = float64(int(v+0.5)) / 100
	default:
		return
	}
	// A player's volume says nothing about whether it is playing: the tile keeps that.
	s.callLevel(a.Entity, levelAsk{domain, service, data}, &pending{value: a.Label(v), on: v > a.Min, keepOn: a.Kind == "volume",
		kind: a.Kind, level: v})
	// Drawn again once the hold is over, so a level Home Assistant never confirmed does not stay on the
	// bar until something else redraws the page.
	time.AfterFunc(levelHold+100*time.Millisecond, func() {
		s.mu.Lock()
		stopped := s.stopped
		s.mu.Unlock()
		if !stopped {
			s.publish()
		}
	})
}

// call runs a service for a tile, showing what it asked for until Home Assistant says otherwise.
func (s *session) call(entity, domain, service string, data map[string]any, p *pending) {
	s.callVia(entity, domain, service, data, p, nil)
}

// levelAsk is a level call: the service and what it is given.
type levelAsk struct {
	domain, service string
	data            map[string]any
}

// renew wakes whatever waits for the connection to change (liveFor). s.mu is held.
func (s *session) renew() {
	if s.renewed != nil {
		close(s.renewed)
		s.renewed = nil
	}
}

// liveEnded is whether a connection has ended; a variable so that a test, whose connections are not
// real ones, can end one.
var liveEnded = func(l *hass.Live) bool {
	select {
	case <-l.Done():
		return true
	default:
		return false
	}
}

// liveFor is the session's connection now, for a call to go on: one that has ended is waited past, for
// the one run opens next, for as long as wait. Nil once the session is closed, or with none in time.
func (s *session) liveFor(wait time.Duration) *hass.Live {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			return nil
		}
		if s.renewed == nil {
			s.renewed = make(chan struct{})
		}
		live, renewed := s.live, s.renewed
		s.mu.Unlock()
		if live != nil && !liveEnded(live) {
			return live
		}
		select {
		case <-renewed:
		case <-timer.C:
			return nil
		}
	}
}

// dropLevel lets go of a level that waits to be sent to an entity a tap's service is now called for, when
// the tap is about the same thing (outdates): sent after the tap, it would undo it, a light tapped off
// coming back on. A level already on its way to Home Assistant cannot be called back; the tap follows it.
// With s.mu held.
func (s *session) dropLevel(service string, data map[string]any) {
	for _, entity := range targets(data) {
		if ask := s.levels[entity]; ask != nil && outdates(service, data, *ask) {
			s.levels[entity] = nil // the entry stays: callLevel's loop is still running for it
		}
	}
}

// targets is the entities a service's data names: one, or a list as a card's own target gives it.
func targets(data map[string]any) []string {
	switch v := data["entity_id"].(type) {
	case string:
		return []string{v}
	case []string:
		return v
	case []any:
		var out []string
		for _, e := range v {
			if id, ok := e.(string); ok {
				out = append(out, id)
			}
		}
		return out
	}
	return nil
}

// outdates is whether calling service with data settles what the waiting level was to set: turning the
// entity off or over, moving a cover, or setting the same level some other way. A color for a light or a
// pause for a player leaves the brightness or the volume waiting, which is still wanted.
func outdates(service string, data map[string]any, waiting levelAsk) bool {
	switch service {
	case "toggle", "turn_off", "open_cover", "close_cover", "stop_cover":
		return true
	case "turn_on":
		if waiting.service == "turn_off" {
			return true // slid to nothing, then tapped on
		}
		for _, k := range []string{"brightness", "brightness_pct", "percentage"} {
			if _, has := data[k]; has {
				return true
			}
		}
		return false
	}
	return service == waiting.service
}

// dropPendingLevel stops showing a level that will not come to be. What a tap has asked of the entity
// since is the tap's, and stays. With s.mu held.
func (s *session) dropPendingLevel(entity string) {
	if s.pending[entity].kind != "" {
		delete(s.pending, entity)
	}
}

// callLevel is call for a level: one call to an entity's level at a time, and only the newest asked
// since waiting behind it. A dial sends its level as it turns, and calls each on a goroutine of its
// own can reach Home Assistant in either order: an older level landing last would leave the light
// where the finger had already left it, and the levels in between are past by the time they could go.
// Each call goes on the connection of the moment (liveFor), not the one there was when the first was
// asked: one that ended under a waiting level is followed by the next, and once the session is closed
// what was waiting is let go. A level stays in s.levels until the moment it is sent, so that a tap can
// let go of it (dropLevel).
func (s *session) callLevel(entity string, ask levelAsk, p *pending) {
	s.mu.Lock()
	live := s.live
	s.asked(entity, p)
	_, busy := s.levels[entity]
	now := !busy && live != nil && !liveEnded(live) // sent at once, on live
	if live != nil {
		if s.levels == nil {
			s.levels = map[string]*levelAsk{}
		}
		s.levels[entity] = &ask
		if now {
			s.levels[entity] = nil
		}
	}
	s.mu.Unlock()
	s.publish()
	if live == nil || busy {
		return
	}
	go func() {
		for {
			wait := tapWait(ask.domain, ask.service)
			conn := live
			if !now {
				if conn, ask = s.nextLevel(entity, ask); conn == nil {
					return
				}
			}
			now = false
			ctx, cancel := context.WithTimeout(context.Background(), wait)
			err := callService(conn, ctx, ask.domain, ask.service, ask.data)
			cancel()
			s.mu.Lock()
			done := s.levels[entity] == nil
			if done {
				delete(s.levels, entity)
				if err != nil {
					s.dropPendingLevel(entity)
				}
			}
			s.mu.Unlock()
			if err != nil {
				slog.Warn("dashboard: a level failed", "service", ask.domain+"."+ask.service, "err", err)
				s.publish()
			}
			if done {
				return
			}
		}
	}()
}

// nextLevel waits for a connection for the level waiting to go to entity, and takes that level to be
// sent on it: the newest by then. No connection when there is nothing to send: a tap let go of the level
// meanwhile, or none came in time. last is the level sent before it, or the first of all.
func (s *session) nextLevel(entity string, last levelAsk) (*hass.Live, levelAsk) {
	conn := s.liveFor(tapWait(last.domain, last.service))
	s.mu.Lock()
	next := s.levels[entity]
	if next != nil && conn != nil {
		s.levels[entity] = nil
		s.mu.Unlock()
		return conn, *next
	}
	delete(s.levels, entity)
	if next != nil {
		s.dropPendingLevel(entity)
	}
	s.mu.Unlock()
	if next != nil {
		// Closed, or no connection in time.
		slog.Info("dashboard: a level was not sent, with no connection", "service", next.domain+"."+next.service)
		s.publish()
	}
	return nil, last
}

// callService runs a service on Home Assistant; a variable so that a test can see what a tap asks for,
// and when, without a Home Assistant.
var callService = func(live *hass.Live, ctx context.Context, domain, service string, data map[string]any) error {
	return live.CallService(ctx, domain, service, data)
}

// callVia is call with the entity the service goes to worked out by route, when there is one, on the
// way: with the service, never on the caller's goroutine, which is the finger's.
func (s *session) callVia(entity, domain, service string, data map[string]any, p *pending, route func() string) {
	s.mu.Lock()
	live := s.live
	s.dropLevel(service, data)
	s.asked(entity, p)
	s.mu.Unlock()
	s.publish()
	if live == nil {
		return
	}
	go func() {
		// The route first: it may wait on Home Assistant's REST side, and the call's own time is
		// for the call.
		if route != nil {
			data["entity_id"] = route()
		}
		ctx, cancel := context.WithTimeout(context.Background(), tapWait(domain, service))
		defer cancel()
		if err := callService(live, ctx, domain, service, data); err != nil {
			slog.Warn("dashboard: a tap failed", "service", domain+"."+service, "err", err)
			s.mu.Lock()
			delete(s.pending, entity)
			s.mu.Unlock()
			s.publish()
		}
	}()
}

// tapWait is how long a tap's call is given. Music Assistant answers a play only once its provider
// has found the music and the player has taken it, which from a streaming service on a slow day takes
// longer than any switch or light; a shuffle set from the music library goes with its play.
func tapWait(domain, service string) time.Duration {
	if domain == "music_assistant" || (domain == "media_player" && service == "shuffle_set") {
		return 20 * time.Second
	}
	return 10 * time.Second
}

func (s *session) close() {

	s.mu.Lock()
	s.stopped = true
	s.renew()
	live := s.live
	if s.soon != nil {
		s.soon.Stop()
		s.soon = nil
	}
	s.mu.Unlock()
	if live != nil {
		live.Close()
	}
}

func (s *session) problem(text string) { s.say(text, false) }

// say is problem, saying too whether it is the device having no access to Home Assistant (Connect).
func (s *session) say(text string, connect bool) {
	s.mu.Lock()
	s.view.Problem, s.view.Connect = text, connect
	s.view.Version++
	s.hold = nil // what went wrong is said now, not after the held page's time is up
	s.mu.Unlock()
	s.f.Changed.Emit(struct{}{})
}

// run keeps a session going until closed.
func (s *session) run() {
	wait := time.Second
	for {
		s.mu.Lock()
		stopped := s.stopped
		s.mu.Unlock()
		if stopped {
			return
		}
		if err := s.once(); err != nil {
			s.mu.Lock()
			quiet := s.stopped || s.reload
			s.mu.Unlock()
			if !quiet { // closing it for another dashboard, or to read this one again, is not worth a line
				slog.Info("drawn dashboard", "err", err)
			}
		}
		s.mu.Lock()
		stopped, reload := s.stopped, s.reload
		s.reload = false
		s.mu.Unlock()
		if stopped {
			return
		}
		if reload {
			wait = time.Second
			continue
		}
		time.Sleep(wait)
		wait = min(wait*2, 30*time.Second)
	}
}

func (s *session) once() error {
	if !hass.Get().Ready() {
		s.say(noAccess(config.Get().Device.Name, factoryMAC()), true)
		return fmt.Errorf("no home assistant access")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	live, err := hass.Get().OpenLive(ctx)
	if err != nil {
		// The address the home_assistant action gave is kept until it is given again: a Home
		// Assistant that moved is the commonest reason for this, so say where it was looked for.
		addr := hass.Get().Address()
		slog.Warn("dashboard: can't reach Home Assistant", "address", redact.URLSecrets(addr), "err", redact.URLSecrets(err.Error()))
		s.problem(unreachable(addr))
		return err
	}
	defer live.Close()
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.live = live
	s.renew()
	s.mu.Unlock()

	lctx, lcancel := context.WithTimeout(ctx, 30*time.Second)
	need, err := s.src.load(lctx, live)
	theme := loadTheme(lctx, live)
	history := loadHistory(lctx, live.Call, need.graphs)
	precision, listing := need.precision, need.listing
	if err == nil && precision == nil {
		// Without it a number is shown as trimNumber has it, which is how it was before the registry
		// was read for this: worth a log line, not a dashboard that will not load.
		if listing, err = live.DisplayListing(lctx); err != nil {
			slog.Info("drawn dashboard: no display precision from Home Assistant", "err", err)
			listing, err = nil, nil
		} else {
			precision = hass.Precisions(listing)
		}
	}
	var ha *haLook
	if err == nil {
		ha = loadHALook(lctx, live, need.entities, listing)
	}
	lcancel()
	if err != nil {
		// A sentence written for the screen as it is; anything else is the log's, an error being able
		// to name an address with a token in its query.
		var said onScreen
		if errors.As(err, &said) {
			s.problem(string(said))
		} else {
			slog.Warn("dashboard: loading the drawn dashboard", "err", redact.URLSecrets(err.Error()))
			s.problem("Home Assistant would not give this dashboard.")
		}
		return err
	}
	s.mu.Lock()
	s.view.Problem, s.view.Connect, s.view.Theme = "", false, theme
	s.history, s.graphs, s.precision, s.ha = history, need.graphs, precision, ha
	s.seed(need.pictures)
	s.mu.Unlock()
	s.publish()

	safe.Go("dashboard pictures", func() {
		keepPictures(ctx, need.pictures, s.redraws, s.got)
	})

	fctx, fcancel := context.WithTimeout(ctx, 30*time.Second)
	defer fcancel()
	ids := need.entities
	if len(ids) > 0 {
		err = live.FollowEntities(fctx, ids, func(e hass.LiveEntity) {
			s.mu.Lock()
			s.heard(e)
			if hours, graphed := s.graphs[e.ID]; graphed {
				if v, err := strconv.ParseFloat(e.State, 64); err == nil {
					s.history[e.ID] = keep(append(s.history[e.ID], point{at: time.Now(), v: v}), hours)
				}
			}
			s.mu.Unlock()
			s.publishSoon()
		}, func(id string) {
			s.mu.Lock()
			delete(s.states, id)
			s.mu.Unlock()
			s.publishSoon()
		})
		if err != nil {
			return err
		}
	}
	for _, t := range need.templates {
		id := t.id
		if err := live.RenderTemplate(fctx, t.text, t.vars, func(result string) {
			s.mu.Lock()
			s.rendered[id] = result
			s.mu.Unlock()
			s.publishSoon()
		}); err != nil {
			slog.Info("drawn dashboard: a template would not render", "err", err)
		}
	}
	for _, w := range need.forecasts {
		s.followForecast(fctx, ctx, live, w)
	}
	if need.clock {
		s.followClock(ctx, live, need.turns)
	}
	// A dashboard saved in Home Assistant's editor is read again: the connection is closed, and run
	// opens a new one, which loads it as it now is.
	if l, ok := s.src.(*lovelaceSource); ok {
		mine := l.dashboard
		if mine == "" || mine == "lovelace" {
			mine = ""
		}
		if err := live.SubscribeEvents(fctx, "lovelace_updated", func(data map[string]any) {
			changed, _ := data["url_path"].(string)
			if changed == mine {
				slog.Info("drawn dashboard: changed in Home Assistant, reading it again", "dashboard", l.dashboard)
				s.mu.Lock()
				s.reload = true
				s.mu.Unlock()
				live.Close()
			}
		}); err != nil {
			slog.Info("drawn dashboard: can't hear dashboard edits", "err", err)
		}
	}
	s.followPrecision(fctx, ctx, live)
	slog.Info("drawn dashboard following", "entities", len(ids), "templates", len(need.templates),
		"graphs", len(need.graphs), "forecasts", len(need.forecasts), "pictures", len(need.pictures), "theme", theme.Set)
	<-live.Done()
	return live.Err()
}

// forecastEvery is how often a forecast is read again where Home Assistant will not let it be
// followed, as the clock's own forecast is (home.forecastEvery).
const forecastEvery = 30 * time.Minute

// followForecast keeps a forecast card's forecast current: followed as the integration updates it, or
// on a Home Assistant without the subscription, read now and every forecastEvery while the connection
// lasts. subscribing bounds the subscription's answer; conn is the connection's.
func (s *session) followForecast(subscribing, conn context.Context, live *hass.Live, w forecastWant) {
	set := func(days []hass.Day) {
		s.mu.Lock()
		s.forecasts[w.key()] = days
		s.mu.Unlock()
		s.publishSoon()
	}
	err := live.SubscribeForecast(subscribing, w.entity, w.kind, set)
	if err == nil {
		return
	}
	slog.Info("drawn dashboard: can't follow a forecast, reading it every half hour", "entity", w.entity, "err", err)
	safe.Go("dashboard forecast", func() {
		for {
			rctx, cancel := context.WithTimeout(conn, 30*time.Second)
			days, err := forecastRead(live, rctx, w.entity, w.kind)
			cancel()
			if err == nil {
				set(days)
			} else if conn.Err() == nil {
				slog.Info("drawn dashboard: no forecast", "entity", w.entity, "err", err)
			}
			select {
			case <-conn.Done():
				return
			case <-live.Done():
				return
			case <-time.After(forecastEvery):
			}
		}
	})
}

// followClock draws the page again at the start of each minute while the connection lasts, for the
// cards a time condition shows, and at turns, the times one gives to the second: nothing from Home
// Assistant says when one comes.
func (s *session) followClock(conn context.Context, live *hass.Live, turns []int) {
	safe.Go("dashboard clock", func() {
		for {
			select {
			case <-conn.Done():
				return
			case <-live.Done():
				return
			case <-time.After(untilTurn(time.Now(), turns)):
			}
			s.publishSoon()
		}
	})
}

// untilTurn is how long from now to the next time a time condition may turn: the start of the next
// minute, or a moment in turns (seconds into the day) before it. The moment is counted from this minute,
// so that it comes both times in the hour a clock set back repeats.
func untilTurn(now time.Time, turns []int) time.Duration {
	minute := now.Truncate(time.Minute)
	next := minute.Add(time.Minute)
	for _, at := range turns {
		if at/60 != now.Hour()*60+now.Minute() {
			continue
		}
		t := minute.Add(time.Duration(at%60) * time.Second)
		if t.After(now) && t.Before(next) {
			next = t
		}
	}
	return next.Sub(now)
}

// forecastRead reads a forecast once; a variable so that a test can stand in for Home Assistant.
var forecastRead = func(live *hass.Live, ctx context.Context, entity, kind string) ([]hass.Day, error) {
	return live.GetForecast(ctx, entity, kind)
}

// precisionSettle is how long the registry is left after a change before its display listing is read
// again: one edit in Home Assistant, or an integration setting up, changes many entries at once.
const precisionSettle = 2 * time.Second

// followPrecision reads the display precisions again when the entity registry changes, so a precision
// set in Home Assistant shows without the dashboard being opened again. subscribing bounds the
// subscription's answer; conn is the connection's, which the readings after it go by.
func (s *session) followPrecision(subscribing, conn context.Context, live *hass.Live) {
	var mu sync.Mutex
	var again *time.Timer
	err := live.SubscribeEvents(subscribing, "entity_registry_updated", func(data map[string]any) {
		// A rename or a move cannot change a precision; it is kept in the entry's options.
		if action, _ := data["action"].(string); action == "update" {
			if changes, _ := data["changes"].(map[string]any); changes != nil {
				if _, ok := changes["options"]; !ok {
					return
				}
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if again != nil {
			again.Reset(precisionSettle)
			return
		}
		// On the connection's reader: the listing is read off it, which a call made here would wait on.
		again = time.AfterFunc(precisionSettle, func() {
			mu.Lock()
			again = nil
			mu.Unlock()
			rctx, cancel := context.WithTimeout(conn, 30*time.Second)
			defer cancel()
			list, err := live.DisplayListing(rctx)
			if err != nil {
				return // the old ones stand, and a connection that ended is opened again anyway
			}
			s.mu.Lock()
			// A translation key or an icon set in the entity's settings is in the same listing.
			s.precision, s.ha = hass.Precisions(list), s.ha.withListing(list)
			s.mu.Unlock()
			s.publishSoon()
		})
	})
	if err != nil {
		slog.Info("drawn dashboard: can't hear registry changes", "err", err)
	}
}

// publish rebuilds the page from what has arrived, and says there is something new to draw.
func (s *session) publish() {
	s.mu.Lock()
	lk := look{states: s.states, rendered: s.rendered, history: s.history, pictures: s.pictures,
		precision: s.precision, width: s.width, ha: s.ha, forecasts: s.forecasts, now: time.Now()}
	sections := s.src.sections(lk)
	for i := range sections {
		for j := range sections[i].Blocks {
			b := &sections[i].Blocks[j]
			for k := range b.Tiles {
				s.pendingOn(&b.Tiles[k])
			}
			for k := range b.Rows {
				s.pendingOn(&b.Rows[k])
			}
		}
	}
	s.view.Sections = sections
	s.view.Rooms = nil
	if r, ok := s.src.(roomSource); ok && hasRooms && config.Get().Dashboard.AsRooms() {
		s.view.Rooms = r.rooms(lk)
		for i := range s.view.Rooms {
			room := &s.view.Rooms[i]
			for _, tiles := range [][]Tile{room.Modes, room.Big, room.Small} {
				for k := range tiles {
					s.pendingOn(&tiles[k])
				}
			}
		}
	}
	s.view.Version++
	if s.hold != nil && s.ready() {
		s.hold = nil
	}
	s.mu.Unlock()
	// Without waiting: one redraw said is as good as several, and the pictures may be mid-fetch.
	select {
	case s.redraws <- struct{}{}:
	default:
	}
	s.f.Changed.Emit(struct{}{})
}

// pendingOn shows on a tile what was asked of its entity and not yet confirmed. With s.mu held.
func (s *session) pendingOn(t *Tile) {
	entity := ""
	switch {
	case t.Tap != nil:
		entity = t.Tap.Entity
	case t.Adjust != nil:
		entity = t.Adjust.Entity
	default:
		entity = t.Entity // a thermostat with neither: set from its sheet
	}
	p, ok := s.pending[entity]
	if entity == "" || !ok || time.Since(p.at) > 10*time.Second {
		return
	}
	if p.kind != "" {
		if time.Since(p.at) > levelHold {
			return
		}
		if t.Adjust != nil && t.Adjust.Entity == entity && t.Adjust.Kind == p.kind {
			t.Adjust.Value = p.level
		}
	}
	// On and off in the words the tile says them in (onOff): the screen's language.
	on, off := onOffWords(entity, s.states, s.ha)
	switch {
	case p.flip:
		t.On = !t.On
		switch t.Value {
		case on:
			t.Value = off
		case off:
			t.Value = on
		default:
			if t.On {
				t.Value = on
			} else {
				t.Value = off
			}
		}
	case p.value != "":
		if !p.keepOn {
			t.On = p.on
		}
		t.Value = p.value
		if t.Adjust != nil && t.Adjust.Kind == "brightness" {
			t.Value = on + " · " + p.value
			if !p.on {
				t.Value = off
			}
		}
	}
}

// raw is a card's JSON as it came, read field by field.
type raw = map[string]any

func str(m raw, key string) string {
	v, _ := m[key].(string)
	return v
}

// onScreen is an error that is a sentence for the screen as it stands, where the page says what went
// wrong in words somebody standing at it can act on.
type onScreen string

func (s onScreen) Error() string { return string(s) }

// noAccess is what a drawn dashboard says before the device has access to Home Assistant. The setup
// page's Connect to Home Assistant gives it, by signing in (#567); the home_assistant action still
// does too, and "the home_assistant action" alone left people looking for a token field on the setup
// page and in ESPHome (#551), so it is named in full, ready to paste into Developer Tools.
func noAccess(name, mac string) string {
	return "A drawn dashboard needs this device connected to Home Assistant. On its setup page, choose " +
		"Connect to Home Assistant on the Network tab, or in Home Assistant run the action " +
		layout.ActionName(name, mac, "home_assistant") + " once, with url and token."
}

// factoryMAC is the device's MAC address, which its node name falls back on, or "" when it can't be read.
func factoryMAC() string {
	m, err := layout.FactoryMAC()
	if err != nil {
		return ""
	}
	return m
}

// unreachable is what a drawn dashboard says when Home Assistant does not answer at addr. The address
// is the log's, not the screen's, which everyone in the room sees.
func unreachable(addr string) string {
	if addr == "" {
		return "Can't reach Home Assistant."
	}
	return "Can't reach Home Assistant. If it has moved, run the home_assistant action again with its new address."
}
