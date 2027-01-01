//go:build !dot

package display

import (
	"image/color"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// How the home screen's clock looks all day, on the Show and the Spot alike: the classic face, or one
// of the others (render_styles.go, render_styles_spot.go, render_faces*.go). Each draws only the time
// and what goes with it; the weather corner, the alert badge, running timers, the music and glance
// strips and the call button stay where they are, whatever the style. The night clock keeps its own
// look. A swipe left or right across the clock turns to the next style or the one before.

const (
	styleClassic   = ""
	styleBig       = "big"
	styleFlip      = "flip"
	styleLED       = "led"
	styleAnalog    = "analog"
	styleWords     = "words"
	styleSun       = "sun"
	styleDashboard = "dashboard"
	styleBinary    = "binary"
	styleWorld     = "world"
	styleAgenda    = "agenda"
	styleGlow      = "glow"
	styleNixie     = "nixie"
	styleStack     = "stack"
	styleOverlap   = "overlap"
	styleWeather   = "weather"
	styleMusic     = "music"
	styleShopping  = "shopping"
)

// clockStyleChoice is one choice on Clock style: its English label (for Home Assistant and the
// setup page) and what config.Screen.ClockStyle stores.
type clockStyleChoice struct {
	label, value string
}

// baseClockStyles are the built-in clock faces, as the screen and Home Assistant name them, with
// what the config keeps. The pages that aren't clocks follow them (pageStyles), and installed
// add-ons granted screen.face after those (addon_face.go).
var baseClockStyles = []clockStyleChoice{
	{"Classic", styleClassic},
	{"Big", styleBig},
	{"Flip", styleFlip},
	{"LED", styleLED},
	{"Analog", styleAnalog},
	{"Words", styleWords},
	{"Sun", styleSun},
	{"Dashboard", styleDashboard},
	{"Binary", styleBinary},
	{"World", styleWorld},
	{"Agenda", styleAgenda},
	{"Glow", styleGlow},
	{"Nixie", styleNixie},
	{"Stack", styleStack},
	{"Overlap", styleOverlap},
	{"Weather", styleWeather},
}

// clockStyles is every built-in choice: the faces, then the pages this build has room for.
var clockStyles = append(baseClockStyles, pageStyles()...)

// clockStyleList is every Clock style choice now: the built-in styles, then installed add-ons
// granted screen.face (addon_face.go).
func clockStyleList() []clockStyleChoice {
	if t := addonFacesNow.Load(); t != nil {
		return t.all
	}
	return clockStyles
}

func clockStyleIndexIn(list []clockStyleChoice) int {
	v := config.Get().Screen.ClockStyle
	for i, s := range list {
		if s.value == v {
			return i
		}
	}
	return 0
}

func clockStyleIndex() int { return clockStyleIndexIn(clockStyleList()) }

func clockStyleChosen() clockStyleChoice {
	list := clockStyleList()
	return list[clockStyleIndexIn(list)]
}

// clockStyle is the style in force; an unknown one, from a newer build or a removed add-on, is the
// classic face. While auto-cycle is running it returns the transient cycled face without writing
// flash on every interval tick.
func clockStyle() string {
	list := clockStyleList()
	if v, ok := activeCycleStyle(list); ok {
		return v
	}
	return list[clockStyleIndexIn(list)].value
}

// clockStyleOptions are the styles' names for Home Assistant and the setup page, which stay in English
// whatever the screen's language: Home Assistant chooses one by its name.
func clockStyleOptions() []string {
	list := clockStyleList()
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = s.label
	}
	return out
}

// clockStyleNameFor is a style's name as the screen says it, in the screen's language.
func clockStyleNameFor(c clockStyleChoice) string {
	switch c.value {
	case styleClassic:
		return tr("clock_style_classic")
	case styleBig:
		return tr("clock_style_big")
	case styleFlip:
		return tr("clock_style_flip")
	case styleLED:
		return tr("clock_style_led")
	case styleAnalog:
		return tr("clock_style_analog")
	case styleWords:
		return tr("clock_style_words")
	case styleSun:
		return tr("clock_style_sun")
	case styleDashboard:
		return tr("clock_style_dashboard")
	case styleBinary:
		return tr("clock_style_binary")
	case styleWorld:
		return tr("clock_style_world")
	case styleAgenda:
		return tr("clock_style_agenda")
	case styleMusic:
		return tr("clock_style_music")
	case styleShopping:
		return tr("clock_style_shopping")
	case styleGlow:
		return tr("clock_style_glow")
	case styleNixie:
		return tr("clock_style_nixie")
	case styleStack:
		return tr("clock_style_stack")
	case styleOverlap:
		return tr("clock_style_overlap")
	case styleWeather:
		return tr("weather")
	}
	return c.label
}

// clockStyleName is a style's name as the screen says it, by its place in clockStyleList.
func clockStyleName(i int) string {
	list := clockStyleList()
	if i < 0 || i >= len(list) {
		return clockStyleNameFor(clockStyles[0])
	}
	return clockStyleNameFor(list[i])
}

// clockStyleNames are the styles' names for the screen's picker.
func clockStyleNames() []string {
	list := clockStyleList()
	out := make([]string, len(list))
	for i, c := range list {
		out[i] = clockStyleNameFor(c)
	}
	return out
}

// clockStyleRow is the setting on the screen, under Display.
func clockStyleRow() settingRow {
	return settingRow{id: "clockstyle", label: tr("clock_style_label"), sub: tr("clock_style_description"), kind: ctlChoice,
		value: clockStyleNameFor(clockStyleChosen())}
}

func clockStylePicker() (pickerView, bool) {
	list := clockStyleList()
	opts := make([]string, len(list))
	for i, c := range list {
		opts[i] = clockStyleNameFor(c)
	}
	return pickerView{title: tr("clock_style_label"), opts: opts, cur: clockStyleIndexIn(list)}, true
}

// setClockStyleChoice saves c and shows it at once, so it can be chosen while looking.
func (d *Display) setClockStyleChoice(c clockStyleChoice) bool {
	if err := config.Set().Screen().ClockStyle(c.value); err != nil {
		slog.Error("saving the clock style failed", "err", err)
		return false
	}
	clearCycleStyle()
	d.styleCycle.reset()
	if d.clockStyleSel != nil {
		d.clockStyleSel.Set(c.label)
	}
	d.wake()
	return true
}

// setClockStyle saves the clock's look by its place in clockStyleList.
func (d *Display) setClockStyle(i int) {
	list := clockStyleList()
	if i < 0 || i >= len(list) {
		return
	}
	d.setClockStyleChoice(list[i])
}

// setClockStyleNamed chooses the style whose English label is v (from Home Assistant or the setup
// page). Choosing by label keeps add-on faces coming or going from shifting a choice onto its
// neighbor.
func (d *Display) setClockStyleNamed(v string) bool {
	for _, c := range clockStyleList() {
		if c.label == v {
			return d.setClockStyleChoice(c)
		}
	}
	return false
}

// setClockStyleDrawn chooses the style whose on-screen picker label is drawn (in the screen's
// language or English).
func (d *Display) setClockStyleDrawn(drawn string) bool {
	for _, c := range clockStyleList() {
		if clockStyleNameFor(c) == drawn || c.label == drawn {
			return d.setClockStyleChoice(c)
		}
	}
	return false
}

// styleNameFor is how long a swipe's new style says its name.
const styleNameFor = 1500 * time.Millisecond

// stepClockStyle turns to the next style (+1) or the one before (-1), from a swipe across the
// clock, following the owner's configured swipe faces and order, and says its name for a moment.
// While auto-cycle is on the swipe only changes what is shown, like the cycle's own steps: the
// saved face stays as it is, so a hand brushing past writes no flash and the cycle keeps stepping
// from the face just swiped to (#1156).
func (d *Display) stepClockStyle(step int) {
	sc := config.Get().Screen
	list := swipeFacesNow(clockStyle())
	c, ok := stepSwipeStyle(list, clockStyle(), step)
	if !ok {
		return
	}
	if sc.StyleCycleActive() {
		// A swipe while the carousel runs is a peek, not a pick: no name shown over it (the owner
		// watching faces turn does not want each one announced), nothing saved, full dwell again.
		setCycleStyle(c.value)
		d.styleCycle.reset() // the face just swiped to gets its full dwell before the next step
		slog.Info("screen: clock face by a swipe while auto-cycle is on", "style", c.label)
		d.wake()
		return
	}
	d.mu.Lock()
	d.styleNamed, d.styleNamedUntil = clockStyleNameFor(c), time.Now().Add(styleNameFor)
	d.mu.Unlock()
	slog.Info("screen: clock style by a swipe", "style", c.label)
	d.setClockStyleChoice(c)
	// Once more when the name is due to go, as the clock's next frame might be the second after.
	time.AfterFunc(styleNameFor+50*time.Millisecond, d.wake)
}

// styleName is the name a swipe asked to be shown, until it is due to go.
func (d *Display) styleName(now time.Time) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if now.Before(d.styleNamedUntil) {
		return d.styleNamed
	}
	return ""
}

// clockStyleSelect is Clock style in Home Assistant.
func clockStyleSelect(d *Display) *esphome.Select {
	s := &esphome.Select{
		Base: esphome.Base{
			ObjectID: "screen_clock_style",
			Name:     "Clock style",
			Icon:     "mdi:clock-outline",
			Category: esphome.CategoryConfig,
		},
		Options: clockStyleOptions(),
	}
	s.OnCommand = func(v string) { d.setClockStyleNamed(v) }
	return s
}

// styleFacts is what a clock style shows beyond the time and the weather: the day's sunrise and sunset
// for the Sun, the coming days and the next events for the Dashboard. Gathered only for the style in
// force, and never by asking anything: each comes from what the home feature already keeps.
type styleFacts struct {
	// kind is the style this frame is drawn in, read once with the rest so a change arriving part way
	// through a frame cannot draw one style with another's facts; chosen says it was set at all (a
	// preview built by hand leaves it, and the style in force is read instead).
	kind   string
	chosen bool
	// named is the style's name while a swipe that turned to it has it said, else "".
	named string

	rise, set time.Time
	sunOK     bool
	days      []hass.Day
	hours     []hass.Day
	next      []hass.Event
	places    []worldPlace
	// hadToday is today having had an event that is over now, for the Agenda's "nothing else today".
	hadToday bool
	// calOrder is the calendars shown, in order, for the Dashboard and the Agenda: a calendar with no
	// color picked in Home Assistant takes ours by its place among them, as it does in the calendar.
	calOrder []string
}

// eventColor is the color of the calendar an event is on, as the calendar and the next-up card draw it,
// for the dot the Dashboard and the Agenda put beside each event (#667).
func (f styleFacts) eventColor(e hass.Event) color.RGBA { return calendarColor(f.calOrder, e.Calendar) }

func styleFactsFor(style string, now time.Time) (f styleFacts) {
	f.kind, f.chosen = style, true
	switch style {
	case styleSun:
		f.rise, f.set, f.sunOK = home.Get().SunTimes(now)
	case styleDashboard:
		f.days = home.Get().Forecast()
		f.calOrder = home.Get().CalendarSources()
		f.next = upcomingEvents(now, 8) // the style draws as many as fit above the coming days: 4 on a Show 5, 7 on a Show 8
		if config.Get().Calendar.DashboardToday {
			f.next = onlyToday(f.next, now)
			events, _ := home.Get().EventsOn(now)
			f.hadToday = slices.ContainsFunc(events, func(e hass.Event) bool { return !e.End.After(now) })
		}
	case styleAgenda:
		f.calOrder = home.Get().CalendarSources()
		f.next = upcomingEvents(now, 8)
		events, _ := home.Get().EventsOn(now)
		f.hadToday = slices.ContainsFunc(events, func(e hass.Event) bool { return !e.End.After(now) })
	case styleWeather:
		f.days = home.Get().Forecast()
		f.hours = home.Get().HourlyForecast()
	case styleWorld:
		f.places = worldPlaces(config.Get().Screen.WorldClocks)
	}
	return f
}

// worldPlace is one of the World style's clocks: a name and its time zone.
type worldPlace struct {
	name string
	loc  *time.Location
}

// defaultWorld is the World style's places until somebody chooses their own.
var defaultWorld = []string{"America/New_York", "Europe/London", "Asia/Tokyo"}

// maxWorld is how many places the World style has room for.
const maxWorld = 3

// worldZones keeps the time zones once read, since the style asks for them every second.
var worldZones struct {
	mu   sync.Mutex
	locs map[string]*time.Location
}

// cachedZone is a time zone by its name, read once and kept with the style's (worldZones): the World
// clock plugin's tiles (tessera_plugins.go) ask for theirs every frame too. Nil for a name not known.
func cachedZone(z string) *time.Location {
	worldZones.mu.Lock()
	defer worldZones.mu.Unlock()
	if worldZones.locs == nil {
		worldZones.locs = map[string]*time.Location{}
	}
	loc, seen := worldZones.locs[z]
	if !seen {
		loc, _ = time.LoadLocation(z)
		worldZones.locs[z] = loc
	}
	return loc
}

// worldPlaces is the places named, those whose zone is known, at most maxWorld; none named are the
// style's own.
func worldPlaces(zones []string) []worldPlace {
	if len(zones) == 0 {
		zones = defaultWorld
	}
	worldZones.mu.Lock()
	defer worldZones.mu.Unlock()
	if worldZones.locs == nil {
		worldZones.locs = map[string]*time.Location{}
	}
	var out []worldPlace
	for _, z := range zones {
		loc, seen := worldZones.locs[z]
		if !seen {
			l, err := time.LoadLocation(z)
			if err != nil {
				slog.Warn("screen: a world clock's time zone is not known", "zone", z, "err", err)
			}
			loc, worldZones.locs[z] = l, l
		}
		if loc != nil && len(out) < maxWorld {
			out = append(out, worldPlace{name: placeName(z), loc: loc})
		}
	}
	return out
}

// placeName is a time zone said as a place: "America/New_York" is "New York".
func placeName(zone string) string {
	if i := strings.LastIndexByte(zone, '/'); i >= 0 {
		zone = zone[i+1:]
	}
	return strings.ReplaceAll(zone, "_", " ")
}

// placeDay is how a place's day differs from here: "Tomorrow", "Yesterday", or nothing.
func placeDay(now time.Time, loc *time.Location) string {
	there := now.In(loc)
	a := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	b := time.Date(there.Year(), there.Month(), there.Day(), 0, 0, 0, 0, time.UTC)
	switch {
	case b.After(a):
		return locale.Tomorrow(screenLang())
	case b.Before(a):
		return locale.Yesterday(screenLang())
	}
	return ""
}

// binaryDigits is the time's six digits for the Binary style, the hours as the clock format has them:
// hours, minutes and seconds, tens then ones.
func binaryDigits(now time.Time) [6]int {
	h := now.Hour()
	// A 12-hour clock counts 1 to 12 whether or not it shows its AM/PM, so this asks the clock format
	// rather than whether there is an AM/PM to draw.
	if !clock24.Load() {
		h = (h+11)%12 + 1
	}
	m, s := now.Minute(), now.Second()
	return [6]int{h / 10, h % 10, m / 10, m % 10, s / 10, s % 10}
}

// binaryBits is how many lights each of binaryDigits' columns needs: a tens column only ever counts
// to 2 (hours) or 5.
var binaryBits = [6]int{2, 4, 3, 4, 3, 4}

// stackLead is the space between the Stack style's two lines, as a share of the figures' height: close,
// so the hours and the minutes stand as one block.
const stackLead = 0.16

// stackDigits is the time's four figures for the Stack style, the hours as the clock format has them:
// on a 12-hour clock too the hours keep their 0 ("02" over "07"), so the two lines stand as one block.
func stackDigits(now time.Time) [4]int {
	d := binaryDigits(now)
	return [4]int(d[:4])
}

// style is the frame's clock style: the one the facts were gathered for, or the one in force.
func (f styleFacts) style() string {
	if f.chosen {
		return f.kind
	}
	return clockStyle()
}

// upcomingDays is how far ahead the Dashboard looks for its next events, today the first.
const upcomingDays = 7

// upcomingEvents is up to n of the coming week's events that have not ended, soonest first.
func upcomingEvents(now time.Time, n int) []hass.Event {
	var out []hass.Event
	for d := range upcomingDays {
		events, _ := home.Get().EventsOn(now.AddDate(0, 0, d))
		for _, e := range events {
			if e.End.After(now) && !slices.ContainsFunc(out, func(o hass.Event) bool { return o.Summary == e.Summary && o.Start.Equal(e.Start) }) {
				out = append(out, e)
			}
		}
	}
	// Not those of a calendar hidden with the calendar page's chips: hidden on this screen, they are
	// hidden on its clock too.
	out = visibleEvents(out, hiddenHere(config.Get().Calendar))
	slices.SortStableFunc(out, func(a, b hass.Event) int { return a.Start.Compare(b.Start) })
	return out[:min(len(out), n)]
}

// onlyToday is the events that start before the next local midnight: the Dashboard's "Today only", where
// one on since an earlier day still counts.
func onlyToday(events []hass.Event, now time.Time) []hass.Event {
	tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	var out []hass.Event
	for _, e := range events {
		if e.Start.Before(tomorrow) {
			out = append(out, e)
		}
	}
	return out
}

// clockWords is the time as the words style says it, in the screen's language; home's place is
// looked up only for the languages that count their parts of the day by the sun.
func clockWords(t time.Time) locale.SaidTime {
	lang := screenLang()
	if !locale.NeedsSun(lang) {
		return locale.SayTime(t, lang)
	}
	rise, set, ok := home.Get().SunTimes(t)
	return locale.SayTimeSun(t, lang, locale.Sun{Rise: rise, Set: set, OK: ok})
}
