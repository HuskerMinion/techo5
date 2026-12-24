package setup

import (
	"context"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

func init() {
	saves["photosource"] = savePhotoSource
	saves["photosource-pick"] = savePhotoSourcePick
	saves["photosource-add"] = savePhotoSourceAdd
	saves["photosource-remove"] = savePhotoSourceRemove
	saves["photosource-unhide"] = savePhotoSourceUnhide
	saves["photosource-unhide-all"] = savePhotoSourceUnhideAll
}

// browsePhotoFolder lists a media folder for the setup page's Photo source picker; a test replaces it.
var browsePhotoFolder = func(ctx context.Context, id string) (hass.Media, error) {
	return home.Get().BrowseFolder(ctx, id)
}

type photoFolderList struct {
	folders []string
	err     error
}

// photoFolders caches the current slideshow source's top-level subfolders so drawing the Screen tab
// does not stall when Home Assistant is slow or unreachable.
var photoFolders = lookup[photoFolderList]{ask: 10 * time.Second}

// The screen's own settings that a device far from its owner still needs set from a phone: how the
// clock looks, the font of the screen's words, what a tap on it does, the slideshow, and weather art in place of its photos. On the
// Screen tab, over the dashboard and the photos; the rest of what the screen shows is still
// set on the screen, where it can be seen.

// ScreenChoices is the clock's look as the screen offers it, handed in by the display, which imports
// this package rather than the other way round. Choose saves one and tells Home Assistant.
type ScreenChoices struct {
	Styles  []string
	Current func() int
	Choose  func(int)
	// StyleList, StyleNow and ChooseStyle, when set, offer the clock styles by name rather than by
	// position so add-on home faces (face1, display/addon_face.go) coming or going between page draw
	// and save cannot shift a chosen style onto its neighbor.
	StyleList   func() []string
	StyleNow    func() string
	ChooseStyle func(string)

	// Skins are the screen's full-screen skins (display/skin.go), where offered (the Show and the Spot),
	// with the one in force and how to choose one (which saves it and tells Home Assistant), each by
	// its name: an add-on's skins can change the list between the page being drawn and saved, so a
	// place in it could name another skin by then.
	Skins      []string
	SkinNow    func() string
	ChooseSkin func(string)
	// SkinList, when set, is the skins as they are now, read in place of Skins: an add-on's skins
	// come and go with it (display/addon_skin.go).
	SkinList func() []string

	// WeatherPages are the choices for Weather page (standin1, display/addon_standin.go): "TECHO5"
	// first, then each installed add-on that stands in for the forecast page, by name, with the one in
	// force and how to choose one (which saves it and tells Home Assistant). The row is shown only
	// while there is an add-on to choose; by name, as add-ons can come and go between the page being
	// drawn and saved.
	WeatherPages      func() []string
	WeatherPageNow    func() string
	ChooseWeatherPage func(string)

	// Fonts are the fonts the screen's words can be drawn in, with the one in force and how to choose
	// one (which tells Home Assistant too). Evaluated on each render and save so newly uploaded fonts of
	// the owner's own appear right away (#839).
	Fonts      func() []string
	FontNow    func() int
	ChooseFont func(int)

	// OwnFonts lists the fonts folder, AddFont keeps a font file sent from the page (at most MaxFont
	// bytes) and RemoveFont deletes one (fonts.go); nil where there is no such folder.
	OwnFonts   func() []OwnFont
	AddFont    func(name string, r io.Reader) error
	RemoveFont func(file string) error
	MaxFont    int64

	// Taps are what a tap on the clock can do, where the screen offers the choice (the Show and the
	// Spot), with the one chosen and how to choose one.
	Taps      []string
	TapNow    func() int
	ChooseTap func(int)

	// Places is how many of the World style's places the screen has room for.
	Places int

	// Swipe sets Swipe between clock styles, telling Home Assistant.
	Swipe func(bool)
	// SwipeFaces lists the built-in clock styles and installed add-on home faces in their default
	// order; nil leaves the swipe rotation and auto-cycle controls off the page.
	SwipeFaces func() []SwipeFace
	// SwipeRotationChanged tells the display to reset its auto-cycle state after swipe rotation or
	// auto-cycle settings are saved.
	SwipeRotationChanged func()
	// VolumeSwipe sets Swipe for volume, telling Home Assistant (#243).
	VolumeSwipe func(bool)

	// IgnoreRoomLights sets Screen ignores room light commands, telling Home Assistant (#179); nil
	// leaves the box off the page.
	IgnoreRoomLights func(bool)

	// ShowMicOffHere reports whether this device has a mute light or ring of its own and offers Show
	// Microphone off (#621); ShowMicOff saves it and tells Home Assistant.
	ShowMicOffHere func() bool
	ShowMicOff     func(bool)
	// SubtleMuteRing sets Subtle mute ring on the Echo Spot, telling Home Assistant; nil elsewhere.
	SubtleMuteRing func(bool)

	// GlowNow is the night light's brightness, 1 to 10 (the one set, or this panel's default), and
	// SetGlow saves one and tells Home Assistant; nil leaves the field off the page (#840).
	GlowNow func() int
	SetGlow func(int)
	// Calendar is how the calendar page looks, where the screen has one of its own (the Show): on the
	// Screen tab, by the clock's other looks.
	Calendar []CalendarChoice

	// Todo is whether the screen has a To-do tab in its drawer (the Show), which the to-do lists section
	// of the Screen tab chooses the lists for (todo.go).
	Todo bool

	// Themes is the screen's themes and light and dark mode, where it has them (the Show); nil leaves
	// the Themes section off the page (theme.go).
	Themes *ThemeChoices
}

// SwipeFace is one clock style or add-on home face offered in the swipe rotation list: Key is what
// config.Screen keeps (config.ClassicSwipeKey for Classic, the style's value for other built-ins, or
// "addon:<id>" for an add-on home face), and Label is what the page shows.
type SwipeFace struct {
	Key, Label string
}

// CalendarChoice is one of the calendar's look switches (display/calendar_look.go): its name and what it
// does, its options (On and Off for a switch), the one in force and how to choose one, which saves it
// and tells Home Assistant.
type CalendarChoice struct {
	Key, Label, Note string
	Options          []string
	Now              func() int
	Choose           func(int)
}

// worldStyle is the clock style the World clock places are for, as the screen names it.
const worldStyle = "World"

// maxWorldPlaces is how many World places the page takes: the most any screen shows.
const maxWorldPlaces = 3

// maxNightGlow is the top of the 1..10 night light brightness scale (#840).
const maxNightGlow = 10

// fewerPlaces says so when this screen shows fewer World places than the page takes.
func fewerPlaces(n int) string {
	if n <= 0 || n >= maxWorldPlaces {
		return ""
	}
	return " " + trf("web_screen_shows_first_d", n)
}

var screen atomic.Pointer[ScreenChoices]

// SetScreen is how the display offers its choices; a device with no screen never calls it.
func SetScreen(s *ScreenChoices) { screen.Store(s) }

// slideshowModes are the slideshow's modes, by the keys of the page's words for them, with what the
// config keeps.
var slideshowModes = []struct{ label, value string }{
	{"web_off", ""},
	{"web_screen_behind_the_clock", config.SlideshowBackground},
	{"web_screen_screensaver_after_a_while", config.SlideshowScreensaver},
}

// weatherArtModes are the weather art choices, by the keys of the page's words for them, with what
// the config keeps.
var weatherArtModes = []struct{ label, value string }{
	{"web_off", ""},
	{"option_instead_of_photos", config.SlideshowArtInstead},
	{"option_between_photos", config.SlideshowArtBetween},
}

// saverClockAts are where the screensaver's clock can sit, by the keys of the page's words for them,
// with what the config keeps.
var saverClockAts = []struct{ label, value string }{
	{"web_screen_top", ""},
	{"web_screen_center", config.SlideshowAtCenter},
	{"web_screen_bottom", config.SlideshowAtBottom},
}

// saverClocks are the screensaver clock's sizes, by the keys of the page's words for them, with what
// the config keeps.
var saverClocks = []struct{ label, value string }{
	{"web_off", config.SlideshowOverlayOff},
	{"web_screen_small", config.SlideshowOverlaySmall},
	{"web_screen_medium", config.SlideshowOverlayMedium},
	{"web_screen_normal", ""},
}

func screenSection(w http.ResponseWriter, token string) {
	s := screen.Load()
	if s == nil {
		return
	}
	styles := s.styleNames()
	byName := s.StyleNow != nil && s.ChooseStyle != nil
	var cur int
	var curName string
	if byName {
		curName = s.StyleNow()
	} else {
		cur = s.Current()
		if cur >= 0 && cur < len(styles) {
			curName = styles[cur]
		}
	}
	sectionOpen(w, "screen", tr("web_screen_title"), screenSummaryName(curName, home.Get().SlideshowMode(), home.Get().SlideshowArtMode())...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "screen")
	fmt.Fprintf(w, `<label for="clockstyle">%s</label><select id="clockstyle" name="clockstyle">`, tr("web_screen_clock_style"))
	for i, l := range styles {
		// The World style is marked, for the page to show its places only while it is the one chosen
		// (.worldonly, tabs.go).
		world := ""
		if l == worldStyle {
			world = ` class="world"`
		}
		if byName {
			fmt.Fprintf(w, `<option value="%s"%s%s>%s</option>`, html.EscapeString(l), world, selected(l == curName), html.EscapeString(l))
		} else {
			fmt.Fprintf(w, `<option value="%d"%s%s>%s</option>`, i, world, selected(i == cur), html.EscapeString(l))
		}
	}
	fmt.Fprint(w, `</select>`)
	if byName {
		fmt.Fprintf(w, `<input type="hidden" name="was_clockstyle" value="%s">`, html.EscapeString(curName))
	}
	var fontList []string
	if s.Fonts != nil {
		fontList = s.Fonts()
	}
	if len(fontList) > 0 {
		fmt.Fprintf(w, `<label for="font">%s</label><select id="font" name="font">`, tr("web_screen_font"))
		now := s.FontNow()
		for i, l := range fontList {
			fmt.Fprintf(w, `<option value="%d"%s>%s</option>`, i, selected(i == now), html.EscapeString(l))
		}
		fmt.Fprintf(w, `</select><input type="hidden" name="was_font" value="%d"><input type="hidden" name="font_count" value="%d">
	 <p class="note">%s</p>`, now, len(fontList), tr("web_screen_font_note"))
	}
	if skins := s.skinNames(); len(skins) > 0 && s.SkinNow != nil && s.ChooseSkin != nil {
		fmt.Fprintf(w, `<label for="skin">%s</label><select id="skin" name="skin">`, tr("skin"))
		now := s.SkinNow()
		for _, l := range skins {
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(l), selected(l == now), html.EscapeString(opt(l)))
		}
		fmt.Fprintf(w, `</select><input type="hidden" name="was_skin" value="%s">
	 <p class="note">%s</p>`, html.EscapeString(now), tr("web_screen_skin_note"))
	}
	if pages := s.weatherPages(); len(pages) > 1 {
		fmt.Fprintf(w, `<label for="weatherpage">%s</label><select id="weatherpage" name="weatherpage">`, tr("web_screen_weather_page"))
		now := s.WeatherPageNow()
		for _, l := range pages {
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(l), selected(l == now), html.EscapeString(l))
		}
		fmt.Fprintf(w, `</select><input type="hidden" name="was_weatherpage" value="%s">
	 <p class="note">%s</p>`, html.EscapeString(now), tr("web_screen_weather_page_note"))
	}
	places := strings.Join(config.Get().Screen.WorldClocks, ", ")
	fmt.Fprintf(w, `<div class="worldonly"><label for="world">%s</label>
	 <input id="world" name="world" value="%s" placeholder="America/New_York, Europe/London, Asia/Tokyo">
	 <p class="note">%s%s</p></div>`, tr("web_screen_world_places"), html.EscapeString(places),
		trf("web_screen_world_note_d", maxWorldPlaces), fewerPlaces(s.Places))
	sunSensors(w)
	swipe := ""
	if !config.Get().Screen.NoStyleSwipe {
		swipe = " checked"
	}
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="swipe" value="yes" style="width:auto"%s> %s</label></p>`,
		swipe, tr("web_screen_swipe_styles"))
	if len(s.Taps) > 0 {
		// Only where there is a Tap on the clock to set (the Show and the Spot).
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_screen_swipe_off_tap_nothing"))
	}
	if s.SwipeFaces != nil {
		if faces := s.SwipeFaces(); len(faces) > 0 {
			sc := config.Get().Screen
			ordered, enabled := orderedSwipeFaces(faces, sc.SwipeOrder, sc.SwipeExclude)
			// A visually hidden default submit button ahead of the Up/Down submit buttons keeps
			// Enter inside a text field saving the form instead of nudging the first row.
			fmt.Fprintf(w, `<button type="submit" class="vh" tabindex="-1" aria-hidden="true"></button>
	 <input type="hidden" name="has_swipe_faces" value="1">
	 <label>%s</label>
	 <ul class="swipe-list">`, tr("web_screen_swipe_faces"))
			for i, f := range ordered {
				upDis, downDis := "", ""
				if i == 0 {
					upDis = " disabled"
				}
				if i == len(ordered)-1 {
					downDis = " disabled"
				}
				k := html.EscapeString(f.Key)
				lbl := html.EscapeString(f.Label)
				fmt.Fprintf(w, `<li class="swipe-row"><input type="hidden" name="swipe_order" value="%s"><label><input type="checkbox" name="swipe_face" value="%s" style="width:auto"%s> %s</label><span class="swipe-move"><button type="submit" name="swipe_move" value="up:%s" class="quiet swipe-up" aria-label="%s"%s>%s</button><button type="submit" name="swipe_move" value="down:%s" class="quiet swipe-down" aria-label="%s"%s>%s</button></span></li>`,
					k, k, checked(enabled[f.Key]), lbl,
					k, html.EscapeString(trf("web_screen_move_up_s", f.Label)), upDis, tr("web_screen_move_up"),
					k, html.EscapeString(trf("web_screen_move_down_s", f.Label)), downDis, tr("web_screen_move_down"))
			}
			fmt.Fprintf(w, `</ul>
	 <p class="note">%s</p>`, tr("web_screen_swipe_faces_note"))
			cycleSec := sc.StyleCycleSeconds
			cycleOn := sc.StyleCycleOn
			// No dwell ever set: the field offers the suggested one; a dwell once set shows even
			// while auto-cycle is off, so the owner sees the pace it will resume at (#1156).
			if !config.ValidStyleCycleSeconds(cycleSec) || cycleSec == 0 {
				cycleSec = config.DefaultStyleCycleSeconds
			}
			fmt.Fprintf(w, `<p><label><input type="checkbox" name="stylecycle" value="yes" style="width:auto"%s> %s</label></p>
	 <div class="cycleonly"><label for="stylecyclesec">%s</label>
	 <input id="stylecyclesec" name="stylecyclesec" type="number" min="%d" max="%d" step="1" value="%d">
	 <p class="note">%s</p></div>`,
				checked(cycleOn), tr("web_screen_auto_cycle"), tr("web_screen_auto_cycle_seconds"),
				config.MinStyleCycleSeconds, config.MaxStyleCycleSeconds, cycleSec, tr("web_screen_auto_cycle_note"))
		}
	}
	volume := ""
	if !config.Get().Screen.NoVolumeSwipe {
		volume = " checked"
	}
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="volumeswipe" value="yes" style="width:auto"%s> %s</label></p>`,
		volume, tr("web_screen_swipe_volume"))
	if len(s.Taps) > 0 {
		fmt.Fprintf(w, `<label for="clocktap">%s</label><select id="clocktap" name="clocktap">`, tr("web_screen_tap_on_clock"))
		now := s.TapNow()
		for i, l := range s.Taps {
			fmt.Fprintf(w, `<option value="%d"%s>%s</option>`, i, selected(i == now), html.EscapeString(l))
		}
		fmt.Fprint(w, `</select>`)
	}
	if s.IgnoreRoomLights != nil {
		room := ""
		if config.Get().Screen.IgnoreRoomLights {
			room = " checked"
		}
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="roomlights" value="yes" style="width:auto"%s> %s</label></p>
	 <p class="note">%s</p>`, room, tr("web_screen_ignore_room_lights"), tr("web_screen_ignore_room_lights_note"))
	}
	if s.ShowMicOff != nil && (s.ShowMicOffHere == nil || s.ShowMicOffHere()) {
		note := tr("web_screen_show_mic_off_note")
		if s.SubtleMuteRing != nil {
			note = tr("web_screen_show_mic_off_spot_note")
		}
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="micoff" value="yes" style="width:auto"%s> %s</label><input type="hidden" name="has_micoff" value="1"></p>
	 <p class="note">%s</p>`, checked(!config.Get().Screen.NoMicOffPill), tr("web_screen_show_mic_off"), note)
	}
	if s.SubtleMuteRing != nil {
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="mutering" value="yes" style="width:auto"%s> %s</label><input type="hidden" name="has_mutering" value="1"></p>
	 <p class="note">%s</p>`, checked(config.Get().Screen.MuteRingSubtle), tr("web_screen_subtle_mute_ring"), tr("web_screen_subtle_mute_ring_note"))
	}
	if s.GlowNow != nil && s.SetGlow != nil {
		glow := s.GlowNow()
		fmt.Fprintf(w, `<label for="nightglow">%s</label>
	 <input id="nightglow" name="nightglow" type="number" min="1" max="%d" step="1" value="%d"><input type="hidden" name="was_nightglow" value="%d">`,
			trf("web_screen_night_light_d", maxNightGlow), maxNightGlow, glow, glow)
	}
	fmt.Fprintf(w, `<label for="slideshow">%s</label><select id="slideshow" name="slideshow">`, tr("web_screen_slideshow"))
	mode := home.Get().SlideshowMode()
	for _, m := range slideshowModes {
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, m.value, selected(m.value == mode), tr(m.label))
	}
	fmt.Fprintf(w, `</select><label for="art">%s</label><select id="art" name="art">`, tr("web_screen_weather_art"))
	artMode := home.Get().SlideshowArtMode()
	for _, a := range weatherArtModes {
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, a.value, selected(a.value == artMode), tr(a.label))
	}
	fmt.Fprintf(w, `</select>
	 <p class="note">%s</p>`, tr("web_screen_weather_art_note"))
	// The screensaver's clock and its weather are only there in screensaver mode: the page leaves them
	// out for the other two (.saveronly, tabs.go).
	fmt.Fprintf(w, `<div class="saveronly"><label for="saverclock">%s</label><select id="saverclock" name="saverclock">`, tr("web_screen_saver_clock"))
	// A stored size this page doesn't name draws as Normal on the device, so it shows as Normal here:
	// matching no option, the browser would show Off, and Save would turn the clock off.
	overlay := home.Get().SlideshowOverlay()
	if !slices.ContainsFunc(saverClocks, func(c struct{ label, value string }) bool { return c.value == overlay }) {
		overlay = ""
	}
	for _, c := range saverClocks {
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, c.value, selected(c.value == overlay), tr(c.label))
	}
	fmt.Fprintf(w, `</select><label for="saverat">%s</label><select id="saverat" name="saverat">`, tr("web_screen_saver_clock_position"))
	at := home.Get().SlideshowClockAt()
	for _, c := range saverClockAts {
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, c.value, selected(c.value == at), tr(c.label))
	}
	fmt.Fprintf(w, `</select>
	 <p class="note">%s</p>
	 <p><label><input type="checkbox" name="saverweather" value="yes" style="width:auto"%s> %s</label></p>
	 <p><label><input type="checkbox" name="savercountdown" value="yes" style="width:auto"%s> %s</label></p>
	 <p class="note">%s</p></div>`, tr("web_screen_saver_caption_side"),
		checked(home.Get().SlideshowWeather()), tr("web_screen_saver_weather"),
		checked(home.Get().SlideshowCountdown()), tr("web_screen_saver_countdown"), tr("web_screen_saver_swipe_note"))
	alsoOnRow(w, token, "screen")
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	if hasScreen {
		photoSourcePart(w, token)
	}
	sectionClose(w)
}

// photoSourcePart is the Photo source area of the Screen card (Show and Spot only): the current
// source(s) and scan summary, a folder picker driven by ?folder=, the include-subfolders, memories
// and exclude controls, and the list of hidden photos and folders. Everything works without script.
func photoSourcePart(w http.ResponseWriter, token string) {
	source, _, subfolders := home.Get().SlideshowSettings()
	extras := home.Get().SlideshowSources()
	excludes := home.Get().SlideshowExclude()
	memories := home.Get().SlideshowMemories()
	hiddenItems := home.Get().SlideshowHidden()
	scan := home.Get().SlideshowScan()
	var browseID string
	var finding bool
	if sw, ok := w.(*sectionWriter); ok {
		browseID, finding = sw.photoBrowse, sw.finding
	}

	fmt.Fprintf(w, `<h4>%s</h4>`, html.EscapeString(tr("web_photosource_title")))
	fmt.Fprintf(w, `<p>%s: <strong>%s</strong></p>`,
		html.EscapeString(tr("web_photosource_current")), html.EscapeString(photoSourceLabel(source)))
	if len(extras) > 0 {
		fmt.Fprintf(w, `<p class="note" style="margin-bottom:.3rem">%s</p><ul class="folders">`,
			html.EscapeString(tr("web_photosource_sources")))
		if source != "" {
			fmt.Fprintf(w, `<li><strong>%s</strong> <span class="chip">%s</span></li>`,
				html.EscapeString(photoSourceLabel(source)), html.EscapeString(tr("web_photosource_primary")))
		}
		for _, extra := range extras {
			fmt.Fprintf(w, `<li style="display:flex;align-items:center;gap:.6rem;flex-wrap:wrap"><span>%s</span>`,
				html.EscapeString(photoSourceLabel(extra)))
			fmt.Fprint(w, `<form method="post" action="/setup/save" style="margin:0">`)
			hidden(w, token, "photosource-remove")
			fmt.Fprintf(w, `<input type="hidden" name="source" value="%s"><button type="submit" class="quiet">%s</button></form></li>`,
				html.EscapeString(extra), html.EscapeString(tr("web_remove")))
		}
		fmt.Fprint(w, `</ul>`)
	}
	if line := photoScanLine(scan); line != "" {
		fmt.Fprintf(w, `<p class="note">%s</p>`, html.EscapeString(line))
	}

	if browseID == "" {
		start := home.MediaRoot
		if source != "" && source != home.LocalPhotos {
			start = source
		}
		fmt.Fprintf(w, `<p><a href="%s">%s</a></p>`,
			html.EscapeString(photoBrowseURL(start)), html.EscapeString(tr("web_photosource_browse")))
	} else if !finding {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		m, err := browsePhotoFolder(ctx, browseID)
		cancel()
		title := photoSourceLabel(browseID)
		if err == nil && m.Title != "" && browseID != home.MediaRoot {
			title = m.Title
		}
		fmt.Fprintf(w, `<div class="picker"><p><strong>%s</strong></p>`, html.EscapeString(title))
		fmt.Fprint(w, `<div class="btns">`)
		if err == nil {
			fmt.Fprint(w, `<form method="post" action="/setup/save">`)
			hidden(w, token, "photosource-pick")
			fmt.Fprintf(w, `<input type="hidden" name="source" value="%s"><button type="submit">%s</button></form>`,
				html.EscapeString(browseID), html.EscapeString(tr("web_photosource_use_folder")))
			if source != "" && browseID != source && !slices.Contains(extras, browseID) {
				fmt.Fprint(w, `<form method="post" action="/setup/save">`)
				hidden(w, token, "photosource-add")
				fmt.Fprintf(w, `<input type="hidden" name="source" value="%s"><button type="submit" class="quiet">%s</button></form>`,
					html.EscapeString(browseID), html.EscapeString(tr("web_photosource_add_folder")))
			}
		}
		if up := photoParentID(browseID); up != "" {
			fmt.Fprintf(w, `<a href="%s">%s</a>`,
				html.EscapeString(photoBrowseURL(up)), html.EscapeString(tr("web_photosource_up")))
		}
		fmt.Fprintf(w, `<a href="%s">%s</a></div>`,
			html.EscapeString(photoBrowseURL("")), html.EscapeString(tr("web_photosource_close")))
		if err != nil {
			fmt.Fprintf(w, `<p class="note bad">%s</p>`,
				html.EscapeString(trf("web_photosource_open_failed_s", err.Error())))
		} else {
			var kids []hass.Media
			for _, ch := range m.Children {
				if ch.CanExpand && !hass.SystemFolder(ch) {
					kids = append(kids, ch)
				}
			}
			if len(kids) == 0 {
				fmt.Fprintf(w, `<p class="note">%s</p>`, html.EscapeString(tr("web_photosource_no_subfolders")))
			} else {
				fmt.Fprint(w, `<ul class="folders">`)
				for _, ch := range kids {
					name := strings.Trim(ch.Title, "/")
					if name == "" || name == "." {
						name = home.MediaFolderSegment(ch.ID)
					}
					if name == "" {
						name = ch.ID
					}
					fmt.Fprintf(w, `<li><a href="%s">%s</a></li>`,
						html.EscapeString(photoBrowseURL(ch.ID)), html.EscapeString(name))
				}
				fmt.Fprint(w, `</ul>`)
			}
		}
		fmt.Fprint(w, `</div>`)
	}

	var topFolders []string
	if source != "" && source != home.LocalPhotos && !home.IsImmich(source) {
		if res, ok := photoFolders.get(waitFor(context.Background(), w), lookupKey(source), func(ctx context.Context) photoFolderList {
			m, err := browsePhotoFolder(ctx, source)
			if err != nil {
				return photoFolderList{err: err}
			}
			var names []string
			for _, ch := range m.Children {
				if !ch.CanExpand || hass.SystemFolder(ch) {
					continue
				}
				name := strings.Trim(ch.Title, "/")
				if name == "" || name == "." {
					name = home.MediaFolderSegment(ch.ID)
				}
				if name != "" {
					names = append(names, name)
				}
			}
			return photoFolderList{folders: names}
		}); ok && res.err == nil {
			topFolders = res.folders
		}
	}

	// Exact top-level folder excludes are represented by their checkboxes below so unticking a folder
	// actually removes it; nested paths, wildcards and any unlisted folders stay in the textarea.
	shownLower := make(map[string]bool, len(topFolders))
	for _, name := range topFolders {
		shownLower[strings.ToLower(name)] = true
	}
	excludedLower := make(map[string]bool, len(excludes))
	var textLines []string
	for _, pat := range excludes {
		low := strings.ToLower(pat)
		excludedLower[low] = true
		if !shownLower[low] {
			textLines = append(textLines, pat)
		}
	}

	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "photosource")
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="subfolders" value="yes" style="width:auto"%s> %s</label></p>`,
		checked(subfolders), html.EscapeString(tr("web_photosource_subfolders")))
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="memories" value="yes" style="width:auto"%s> %s</label></p>`,
		checked(memories), html.EscapeString(tr("web_photosource_memories")))
	fmt.Fprintf(w, `<label for="photoexclude">%s</label><textarea id="photoexclude" name="exclude" rows="4">%s</textarea>
	 <p class="note">%s</p>`,
		html.EscapeString(tr("web_photosource_exclude")),
		html.EscapeString(strings.Join(textLines, "\n")),
		html.EscapeString(tr("web_photosource_exclude_note")))
	if len(topFolders) > 0 {
		fmt.Fprintf(w, `<label>%s</label><div class="checks">`, html.EscapeString(tr("web_photosource_exclude_folders")))
		for _, name := range topFolders {
			fmt.Fprintf(w, `<label><input type="checkbox" name="exclude_folder" value="%s" style="width:auto"%s> %s</label>`,
				html.EscapeString(name), checked(excludedLower[strings.ToLower(name)]), html.EscapeString(name))
		}
		fmt.Fprint(w, `</div>`)
	}
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))

	if len(hiddenItems) > 0 {
		fmt.Fprintf(w, `<h4>%s</h4><ul class="folders">`, html.EscapeString(tr("web_photosource_hidden")))
		for _, id := range hiddenItems {
			name, folder := home.HiddenItemDisplay(id)
			fmt.Fprintf(w, `<li style="display:flex;align-items:center;gap:.6rem;flex-wrap:wrap"><span><strong>%s</strong>`,
				html.EscapeString(name))
			if folder != "" {
				fmt.Fprintf(w, ` <span class="note">%s</span>`, html.EscapeString(trf("web_photosource_in_s", folder)))
			}
			fmt.Fprint(w, `</span><form method="post" action="/setup/save" style="margin:0">`)
			hidden(w, token, "photosource-unhide")
			fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><button type="submit" class="quiet">%s</button></form></li>`,
				html.EscapeString(id), html.EscapeString(tr("web_photosource_unhide")))
		}
		fmt.Fprint(w, `</ul><form method="post" action="/setup/save" style="margin-top:.6rem">`)
		hidden(w, token, "photosource-unhide-all")
		fmt.Fprintf(w, `<button type="submit" class="quiet">%s</button></form>`,
			html.EscapeString(tr("web_photosource_unhide_all")))
	}
}

func photoSourceLabel(id string) string {
	if id == "" {
		return tr("web_photosource_none")
	}
	if id == home.LocalPhotos {
		return tr("web_photosource_on_device")
	}
	if home.IsImmich(id) {
		return home.ImmichSourceName(id)
	}
	if name := home.MediaFolderSegment(id); name != "" {
		return name
	}
	return tr("web_photosource_all")
}

func photoScanLine(s home.SlideshowScan) string {
	if s.At.IsZero() {
		return ""
	}
	photos := trf("web_photosource_s_photos", home.FormatInt(s.Photos))
	if s.Photos == 1 {
		photos = tr("web_photosource_one_photo")
	}
	folders := trf("web_photosource_s_folders", home.FormatInt(s.Folders))
	if s.Folders == 1 {
		folders = tr("web_photosource_one_folder")
	}
	when := s.At.Format("15:04")
	if s.LeftOut > 0 {
		left := trf("web_photosource_s_left_out", home.FormatInt(s.LeftOut))
		if s.LeftOut == 1 {
			left = tr("web_photosource_one_left_out")
		}
		return trf("web_photosource_scan_left_s_s_s_s", photos, folders, left, when)
	}
	return trf("web_photosource_scan_s_s_s", photos, folders, when)
}

func photoBrowseURL(id string) string {
	q := url.Values{"tab": {"screen"}, "open": {"screen"}}
	if id != "" {
		q.Set("folder", id)
	}
	return "/setup?" + q.Encode() + "#sec-screen"
}

// photoParentID is the folder above id for the picker's Up link, or empty at the top.
func photoParentID(id string) string {
	if id == "" || id == home.MediaRoot {
		return ""
	}
	if id == home.ImmichAll {
		return home.MediaRoot
	}
	if strings.HasPrefix(id, home.ImmichAlbumPrefix) {
		return home.ImmichAll
	}
	rest, ok := strings.CutPrefix(id, "media-source://")
	if !ok {
		return home.MediaRoot
	}
	rest = strings.TrimRight(rest, "/")
	for strings.HasSuffix(rest, "/.") {
		rest = strings.TrimRight(strings.TrimSuffix(rest, "/."), "/")
	}
	i := strings.LastIndex(rest, "/")
	if i < 0 {
		return home.MediaRoot
	}
	parent := "media-source://" + rest[:i]
	if parent == home.MediaRoot {
		return home.MediaRoot
	}
	// A media_dirs root under media_source has one segment after media_source/ and uses "/." in
	// Home Assistant's browse IDs.
	if sub, ok := strings.CutPrefix(parent, home.MediaRoot+"/"); ok && !strings.Contains(sub, "/") {
		return parent + "/."
	}
	return parent
}

func savePhotoSource(r *http.Request) string {
	if !hasScreen {
		return tr("web_screen_no_screen")
	}
	subfolders := r.PostFormValue("subfolders") == "yes"
	memories := r.PostFormValue("memories") == "yes"
	excludes := home.ParseSlideshowExcludeLines(r.PostFormValue("exclude"))
	excludes = append(excludes, r.PostForm["exclude_folder"]...)
	excludes = home.CleanSlideshowExcludes(excludes)
	home.Get().SetSlideshowSubfolders(subfolders)
	home.Get().SetSlideshowMemories(memories)
	home.Get().SetSlideshowExclude(excludes)
	slog.Info("setup page: slideshow photo source saved", "subfolders", subfolders, "memories", memories, "excludes", len(excludes))
	return ""
}

func savePhotoSourcePick(r *http.Request) string {
	if !hasScreen {
		return tr("web_screen_no_screen")
	}
	source := strings.TrimSpace(r.PostFormValue("source"))
	home.Get().SetSlideshowSource(source)
	photoFolders.forget()
	slog.Info("setup page: slideshow photo source chosen", "source", source)
	return ""
}

func savePhotoSourceAdd(r *http.Request) string {
	if !hasScreen {
		return tr("web_screen_no_screen")
	}
	source := strings.TrimSpace(r.PostFormValue("source"))
	home.Get().AddSlideshowSource(source)
	slog.Info("setup page: slideshow photo source added", "source", source)
	return ""
}

func savePhotoSourceRemove(r *http.Request) string {
	if !hasScreen {
		return tr("web_screen_no_screen")
	}
	source := strings.TrimSpace(r.PostFormValue("source"))
	home.Get().RemoveSlideshowSource(source)
	slog.Info("setup page: slideshow photo source removed", "source", source)
	return ""
}

func savePhotoSourceUnhide(r *http.Request) string {
	if !hasScreen {
		return tr("web_screen_no_screen")
	}
	id := strings.TrimSpace(r.PostFormValue("id"))
	home.Get().UnhideSlideshowItem(id)
	slog.Info("setup page: slideshow item unhidden", "id", id)
	return ""
}

func savePhotoSourceUnhideAll(*http.Request) string {
	if !hasScreen {
		return tr("web_screen_no_screen")
	}
	home.Get().UnhideAllSlideshow()
	slog.Info("setup page: all slideshow items unhidden")
	return ""
}

// sunSensors are the sunrise and sunset entities, under the clock style: the Sun style's arc follows
// them, and so do the night sky and the weather art, whichever style is chosen (home's sun.go).
func sunSensors(w http.ResponseWriter) {
	h := config.Get().Home
	fmt.Fprintf(w, `<label for="sunrise">%s</label>
	 <input id="sunrise" name="sunrise" value="%s" maxlength="100" placeholder="sensor.sunrise" autocomplete="off">
	 <label for="sunset">%s</label>
	 <input id="sunset" name="sunset" value="%s" maxlength="100" placeholder="sensor.sunset" autocomplete="off">
	 <p class="note">%s</p>`, tr("web_screen_sunrise_entity"), html.EscapeString(h.SunriseEntity),
		tr("web_screen_sunset_entity"), html.EscapeString(h.SunsetEntity), tr("web_screen_sun_note"))
}

// screenSummaryName is the line on the shut card: the clock style, and what the slideshow does.
func screenSummaryName(style, slideshow, artMode string) []string {
	var out []string
	if style != "" {
		out = append(out, trf("web_screen_s_clock", style))
	}
	switch {
	case slideshow == config.SlideshowBackground && artMode == config.SlideshowArtInstead:
		out = append(out, tr("web_screen_art_behind_clock"))
	case slideshow == config.SlideshowBackground && artMode == config.SlideshowArtBetween:
		out = append(out, tr("web_screen_photos_and_art_behind_clock"))
	case slideshow == config.SlideshowBackground:
		out = append(out, tr("web_screen_photos_behind_clock"))
	case slideshow == config.SlideshowScreensaver && artMode == config.SlideshowArtInstead:
		out = append(out, tr("web_screen_art_as_screensaver"))
	case slideshow == config.SlideshowScreensaver && artMode == config.SlideshowArtBetween:
		out = append(out, tr("web_screen_photos_and_art_as_screensaver"))
	case slideshow == config.SlideshowScreensaver:
		out = append(out, tr("web_screen_photos_as_screensaver"))
	default:
		out = append(out, tr("web_screen_slideshow_off"))
	}
	return out
}

func saveScreen(r *http.Request) string {
	s := screen.Load()
	if s == nil {
		return tr("web_screen_no_screen")
	}
	byName := s.StyleNow != nil && s.ChooseStyle != nil
	styleIdx := -1
	styleName := ""
	styleLog := ""
	if byName {
		v := r.PostFormValue("clockstyle")
		styleLog = v
		if was, ok := r.PostForm["was_clockstyle"]; !ok || v != was[0] {
			if !slices.Contains(s.styleNames(), v) {
				return tr("web_screen_not_a_clock_style")
			}
			styleName = v
		}
	} else {
		i, err := strconv.Atoi(r.PostFormValue("clockstyle"))
		if err != nil || i < 0 || i >= len(s.Styles) {
			return tr("web_screen_not_a_clock_style")
		}
		styleIdx = i
		styleLog = s.Styles[i]
	}
	mode := r.PostFormValue("slideshow")
	known := false
	for _, m := range slideshowModes {
		known = known || m.value == mode
	}
	if !known {
		return tr("web_screen_not_a_slideshow")
	}
	artVals, sentArt := r.PostForm["art"]
	if sentArt && len(artVals) > 0 && artVals[0] == "yes" {
		// A page loaded before the choice had three ways sends the old switch's "yes", which meant
		// weather art instead of photos: kept as that, not refused with the rest of the screen.
		artVals = []string{config.SlideshowArtInstead}
	}
	if sentArt {
		known = false
		for _, a := range weatherArtModes {
			known = known || a.value == artVals[0]
		}
		if !known {
			return tr("web_screen_not_a_weather_art")
		}
	}
	// Only when the page sent it: a form from before it had the row leaves the screensaver as it is.
	saverClock, sentClock := r.PostForm["saverclock"]
	if sentClock {
		known = false
		for _, c := range saverClocks {
			known = known || c.value == saverClock[0]
		}
		if !known {
			return tr("web_screen_not_a_saver_clock")
		}
	}
	fnt := -1
	var fontList []string
	if s.Fonts != nil {
		fontList = s.Fonts()
	}
	if len(fontList) > 0 {
		f, err := strconv.Atoi(r.PostFormValue("font"))
		if was, okWas := r.PostForm["was_font"]; okWas && strconv.Itoa(f) == was[0] {
			f = s.FontNow()
			err = nil
		}
		if err != nil || f < 0 || f >= len(fontList) {
			return tr("web_screen_not_a_font")
		}
		fnt = f
	}
	sk := ""
	if skinVals, sent := r.PostForm["skin"]; sent && s.SkinNow != nil && s.ChooseSkin != nil {
		// By name, from one reading of the list: the skin the page offered or none, never the one
		// that has come to its place since.
		v := skinVals[0]
		if was, ok := r.PostForm["was_skin"]; !ok || v != was[0] {
			if !slices.Contains(s.skinNames(), v) {
				return tr("web_screen_not_a_skin")
			}
			sk = v
		}
	}
	wp := ""
	if vals, sent := r.PostForm["weatherpage"]; sent && s.WeatherPageNow != nil && s.ChooseWeatherPage != nil {
		// By name, as the skin is: the page the form offered, never one that has come to its place.
		v := vals[0]
		if was, ok := r.PostForm["was_weatherpage"]; !ok || v != was[0] {
			if !slices.Contains(s.weatherPages(), v) {
				return tr("web_screen_not_a_weather_page")
			}
			wp = v
		}
	}
	tap := -1
	if len(s.Taps) > 0 {
		t, err := strconv.Atoi(r.PostFormValue("clocktap"))
		if err != nil || t < 0 || t >= len(s.Taps) {
			return tr("web_screen_not_a_tap")
		}
		tap = t
	}
	glow := -1
	if glowVals, sent := r.PostForm["nightglow"]; sent && s.GlowNow != nil && s.SetGlow != nil {
		g, err := strconv.Atoi(strings.TrimSpace(glowVals[0]))
		if err != nil || g < 1 || g > maxNightGlow {
			return trf("web_screen_bad_night_light_d", maxNightGlow)
		}
		if was, ok := r.PostForm["was_nightglow"]; !ok || strconv.Itoa(g) != strings.TrimSpace(was[0]) {
			glow = g
		}
	}
	world, has := r.PostForm["world"]
	var places []string
	if has {
		var problem string
		if places, problem = worldZones(strings.Join(world, ",")); problem != "" {
			return problem
		}
	}
	// Only when the page sent them: a form from before it had the rows leaves the sensors as they are.
	riseVals, riseSent := r.PostForm["sunrise"]
	setVals, setSent := r.PostForm["sunset"]
	var rise, set string
	if riseSent || setSent {
		var err error
		h := config.Get().Home
		rise, set = h.SunriseEntity, h.SunsetEntity
		if riseSent {
			if rise, err = home.SunEntity(riseVals[0]); err != nil {
				return trf("web_screen_sunrise_entity_s", err.Error())
			}
		}
		if setSent {
			if set, err = home.SunEntity(setVals[0]); err != nil {
				return trf("web_screen_sunset_entity_s", err.Error())
			}
		}
	}
	_, hasSwipeFaces := r.PostForm["has_swipe_faces"]
	var swipeOrder, swipeExclude []string
	var cycleSec int // 0 leaves the stored dwell alone
	cycleOn := false
	if hasSwipeFaces && s.SwipeFaces != nil {
		cycleOn = r.PostFormValue("stylecycle") == "yes"
		n, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("stylecyclesec")))
		switch {
		case err == nil && n >= config.MinStyleCycleSeconds && n <= config.MaxStyleCycleSeconds:
			cycleSec = n
		case cycleOn:
			return tr("web_screen_not_a_cycle_interval")
			// With auto-cycle off a nonsense dwell just leaves the stored pace alone: the owner
			// unchecked the box, so the field is beside the point (#1156).
		}
		faces := s.SwipeFaces()
		swipeOrder, swipeExclude = normalizeSwipeRotation(
			faces,
			r.PostForm["swipe_order"],
			r.PostForm["swipe_face"],
			r.PostFormValue("swipe_move"),
		)
		// Refuse an empty rotation so saving cannot silently leave swipe and auto-cycle dead.
		if len(faces) > 0 && len(swipeExclude) >= len(faces) {
			return tr("web_screen_swipe_faces_empty")
		}
	}
	if byName {
		if styleName != "" && styleName != s.StyleNow() {
			s.ChooseStyle(styleName)
		}
	} else if styleIdx != s.Current() {
		s.Choose(styleIdx)
	}
	if fnt >= 0 && fnt != s.FontNow() {
		s.ChooseFont(fnt)
	}
	if sk != "" && sk != s.SkinNow() {
		s.ChooseSkin(sk)
	}
	if wp != "" && wp != s.WeatherPageNow() {
		s.ChooseWeatherPage(wp)
	}
	if tap >= 0 && tap != s.TapNow() {
		s.ChooseTap(tap)
	}
	if on := r.PostFormValue("swipe") == "yes"; on == config.Get().Screen.NoStyleSwipe {
		if s.Swipe != nil {
			s.Swipe(on)
		} else if err := config.Set().Screen().NoStyleSwipe(!on); err != nil {
			return tr("web_screen_swipe_not_saved")
		}
	}
	if hasSwipeFaces && s.SwipeFaces != nil {
		cur := config.Get().Screen
		changed := false
		if !slices.Equal(swipeOrder, cur.SwipeOrder) || !slices.Equal(swipeExclude, cur.SwipeExclude) {
			if err := config.Set().Screen().SwipeFaces(swipeOrder, swipeExclude); err != nil {
				return tr("web_screen_swipe_faces_not_saved")
			}
			changed = true
		}
		if cycleSec != 0 && cycleSec != cur.StyleCycleSeconds {
			if err := config.Set().Screen().StyleCycleSeconds(cycleSec); err != nil {
				return tr("web_screen_auto_cycle_not_saved")
			}
			changed = true
		}
		if cycleOn != cur.StyleCycleOn {
			// The dwell survives the switch: off keeps the pace, on resumes at it (#1156).
			if err := config.Set().Screen().StyleCycleOn(cycleOn); err != nil {
				return tr("web_screen_auto_cycle_not_saved")
			}
			changed = true
		}
		if changed && s.SwipeRotationChanged != nil {
			s.SwipeRotationChanged()
		}
	}
	if on := r.PostFormValue("volumeswipe") == "yes"; on == config.Get().Screen.NoVolumeSwipe {
		if s.VolumeSwipe != nil {
			s.VolumeSwipe(on)
		} else if err := config.Set().Screen().NoVolumeSwipe(!on); err != nil {
			return tr("web_screen_volume_swipe_not_saved")
		}
	}
	if s.IgnoreRoomLights != nil {
		if on := r.PostFormValue("roomlights") == "yes"; on != config.Get().Screen.IgnoreRoomLights {
			s.IgnoreRoomLights(on)
		}
	}
	if _, sent := r.PostForm["has_micoff"]; sent && s.ShowMicOff != nil && (s.ShowMicOffHere == nil || s.ShowMicOffHere()) {
		if on := r.PostFormValue("micoff") == "yes"; on == config.Get().Screen.NoMicOffPill {
			s.ShowMicOff(on)
		}
	}
	if _, sent := r.PostForm["has_mutering"]; sent && s.SubtleMuteRing != nil {
		if on := r.PostFormValue("mutering") == "yes"; on != config.Get().Screen.MuteRingSubtle {
			s.SubtleMuteRing(on)
		}
	}
	if glow > 0 && glow != s.GlowNow() {
		s.SetGlow(glow)
	}
	if has && !slices.Equal(places, config.Get().Screen.WorldClocks) {
		if err := config.Set().Screen().WorldClocks(places); err != nil {
			return tr("web_screen_world_not_saved")
		}
	}
	if riseSent || setSent {
		if err := home.Get().SetSunEntities(rise, set); err != nil {
			return tr("web_screen_sun_not_saved")
		}
	}
	h := home.Get()
	h.ChooseSlideshowMode(mode)
	// The mode first, then the art: choosing a weather art mode with the slideshow off turns it on
	// behind the clock (ChooseSlideshowArt), and choosing Off with the art already set turns the
	// slideshow off.
	if sentArt && artVals[0] != h.SlideshowArtMode() {
		h.ChooseSlideshowArt(artVals[0])
	}
	if sentClock {
		h.ChooseSlideshowOverlay(saverClock[0])
		if at, ok := r.PostForm["saverat"]; ok && len(at) > 0 && slices.ContainsFunc(saverClockAts, func(c struct{ label, value string }) bool { return c.value == at[0] }) {
			h.ChooseSlideshowClockAt(at[0])
		}
		h.SetSlideshowWeather(r.PostFormValue("saverweather") == "yes")
		h.SetSlideshowCountdown(r.PostFormValue("savercountdown") == "yes")
	}
	slog.Info("setup page: screen set", "clock style", strings.ToLower(styleLog), "slideshow", mode, "art", h.SlideshowArtMode())
	return ""
}

// worldZones is the World style's places as typed, comma-separated time zone names, checked: each one
// has to be a zone this device knows, and there can be at most maxWorldPlaces. A space in a name is
// taken for the underscore ("America/New York"). None is the style's own places.
func worldZones(typed string) ([]string, string) {
	var out []string
	for _, z := range strings.Split(typed, ",") {
		z = strings.Join(strings.Fields(z), "_")
		if z == "" {
			continue
		}
		if _, err := time.LoadLocation(z); err != nil || z == "Local" {
			return nil, trf("web_screen_not_a_zone_q", z)
		}
		out = append(out, z)
	}
	if len(out) > maxWorldPlaces {
		return nil, trf("web_screen_world_room_d", maxWorldPlaces)
	}
	return out, ""
}

// styleNames is the clock styles on offer now: StyleList's, or Styles where it is not set.
func (s *ScreenChoices) styleNames() []string {
	if s.StyleList != nil {
		return s.StyleList()
	}
	return s.Styles
}

// weatherPages is Weather page's choices now, or none where the screen does not offer it.
func (s *ScreenChoices) weatherPages() []string {
	if s.WeatherPages == nil || s.WeatherPageNow == nil || s.ChooseWeatherPage == nil {
		return nil
	}
	return s.WeatherPages()
}

// skinNames is the skins on offer now: SkinList's, or Skins where it is not set.
func (s *ScreenChoices) skinNames() []string {
	if s.SkinList != nil {
		return s.SkinList()
	}
	return s.Skins
}

// orderedSwipeFaces arranges the installed faces in the saved order, skipping faces that are no
// longer installed and appending newly installed faces at the end, alongside which keys are ticked.
func orderedSwipeFaces(installed []SwipeFace, savedOrder, savedExclude []string) ([]SwipeFace, map[string]bool) {
	byKey := make(map[string]SwipeFace, len(installed))
	for _, f := range installed {
		byKey[f.Key] = f
	}
	excluded := make(map[string]bool, len(savedExclude))
	for _, k := range savedExclude {
		excluded[k] = true
	}
	seen := make(map[string]bool, len(installed))
	out := make([]SwipeFace, 0, len(installed))
	for _, k := range savedOrder {
		if f, ok := byKey[k]; ok && !seen[k] {
			seen[k] = true
			out = append(out, f)
		}
	}
	for _, f := range installed {
		if !seen[f.Key] {
			seen[f.Key] = true
			out = append(out, f)
		}
	}
	enabled := make(map[string]bool, len(out))
	for _, f := range out {
		enabled[f.Key] = !excluded[f.Key]
	}
	return out, enabled
}

// normalizeSwipeRotation turns the submitted order, ticked keys and optional no-script move action
// into the order and exclusion lists stored in config.Screen. A face installed between page render
// and save is appended and kept ticked; a default order with nothing excluded returns nil, nil so
// omitempty keeps the default config clean.
func normalizeSwipeRotation(installed []SwipeFace, submittedOrder, submittedEnabled []string, move string) (order, exclude []string) {
	byKey := make(map[string]bool, len(installed))
	for _, f := range installed {
		byKey[f.Key] = true
	}
	seen := make(map[string]bool, len(installed))
	submittedSet := make(map[string]bool, len(submittedOrder))
	order = make([]string, 0, len(installed))
	for _, k := range submittedOrder {
		if byKey[k] && !seen[k] {
			seen[k] = true
			submittedSet[k] = true
			order = append(order, k)
		}
	}
	for _, f := range installed {
		if !seen[f.Key] {
			seen[f.Key] = true
			order = append(order, f.Key)
		}
	}
	if k, ok := strings.CutPrefix(move, "up:"); ok {
		if i := slices.Index(order, k); i > 0 {
			order[i-1], order[i] = order[i], order[i-1]
		}
	} else if k, ok := strings.CutPrefix(move, "down:"); ok {
		if i := slices.Index(order, k); i >= 0 && i+1 < len(order) {
			order[i], order[i+1] = order[i+1], order[i]
		}
	}
	checkedSet := make(map[string]bool, len(submittedEnabled))
	for _, k := range submittedEnabled {
		checkedSet[k] = true
	}
	for _, k := range order {
		if submittedSet[k] && !checkedSet[k] {
			exclude = append(exclude, k)
		}
	}
	sameOrder := len(order) == len(installed)
	for i := range order {
		if !sameOrder || order[i] != installed[i].Key {
			sameOrder = false
			break
		}
	}
	if sameOrder {
		order = nil
	}
	return order, exclude
}
