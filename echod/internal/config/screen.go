package config

import (
	"fmt"
	"slices"
)

// Screen is the panel: whether it is lit, how brightly in percent, and whether the room's light
// is allowed to dim it below that. Only the Echo Show has one; on the Dot nothing reads this.
type Screen struct {
	// ClockHold tells Home Assistant of a finger held on the clock (feature/display, gesture_hold.go).
	ClockHold bool `json:"clock_hold,omitempty"`

	On         bool `json:"on"`
	Brightness int  `json:"brightness"`
	Auto       bool `json:"auto"`

	// Night is when the screen goes dark on its own, as "22-6" (from 22:00 to 06:00); empty
	// never. A tap wakes it for a while.
	Night string `json:"night,omitempty"`
	// NightWeekend is the night hours of Friday's and Saturday's nights, when they differ (nights.go);
	// empty is the same as every other night.
	NightWeekend string `json:"night_weekend,omitempty"`

	// NightLight keeps a Show's screen on at a faint glow through the night instead of putting it out;
	// a touch brings it up to its brightness for a while.
	NightLight bool `json:"night_light,omitempty"`

	// NightRed makes the night light a clock alone, in dim red on black, rather than the screen as it
	// is. Only with NightLight.
	NightRed bool `json:"night_red,omitempty"`

	// NightDark puts a Spot's screen out through the night rather than dimming it; a touch lights it
	// for a while. Only without NightLight. A Show's screen goes out whenever NightLight is off.
	NightDark bool `json:"night_dark,omitempty"`

	// NightTapLifts has a tap on a Show's night light bring the screen back as by day, as a long press
	// does, until the room has been quiet a while. Off, a tap on the night light does nothing.
	NightTapLifts bool `json:"night_tap_lifts,omitempty"`

	// NightInfo keeps the Next up strip, the glance chips and notifications on the night clock, drawn in
	// its dim red at the night brightness. Off, the night clock is the time alone and a notification
	// waits for a touch. (#397)
	NightInfo bool `json:"night_info,omitempty"`

	// NoNightAlarm leaves the next alarm off an Echo Show 5's or Show 8's night clock, which otherwise shows it under
	// the time in the night's own dim red (on unless this is set; display/night_alarm.go, #619), and off an
	// Echo Spot's clock, by day and by night (display/night_alarm_spot.go).
	NoNightAlarm bool `json:"no_night_alarm,omitempty"`

	// IgnoreRoomLights has the screen's light in Home Assistant described as a configuration entity, so
	// it stands apart from the room's lights, and the Screen power switch is what a voice names
	// (feature/display, screen_room.go). Off, the usual, the light stands with the room's lights as it
	// always did: shown with the device's controls, and handed to Assist, so "lights off" said in its
	// area puts the screen out too. Off is its zero value, so a device that never saved it is as it was
	// before the setting. (#179)
	IgnoreRoomLights bool `json:"ignore_room_lights,omitempty"`

	// NightClockStyle is how the red clock looks: empty for the ordinary clock face, "led" for an LED
	// clock's seven segments, "flip" for a flip clock's cards.
	NightClockStyle string `json:"night_clock_style,omitempty"`

	// NightClockBrightness is how brightly the night clock draws its own pixels, 1 to 5 (3 is the
	// default; missing or out-of-range values read as 3). It does not change the screen's backlight.
	NightClockBrightness int `json:"night_clock_digits,omitempty"`

	// NightWarm turns the screen's white to a lamp's through the night (screen.Tint).
	NightWarm bool `json:"night_warm,omitempty"`

	// AdaptiveBacklight turns a Show's backlight down on dark content and draws its pixels brighter by
	// as much, so the picture is the same for less light (screen's lift).
	AdaptiveBacklight bool `json:"adaptive_backlight,omitempty"`

	// NightLightLevel is how bright the night light is, 1 to 10; none is the panel's own default.
	NightLightLevel int `json:"night_light_level,omitempty"`

	// NightLightRescaled is whether a Spot's NightLightLevel is on the night clock's new scale, which
	// starts at backlight 3 rather than 6: set once the old one has been moved over (rescaleNightLight).
	NightLightRescaled bool `json:"night_light_rescaled,omitempty"`

	// AutoDimmest is how far auto-brightness takes a Show's screen down in a dark room, in percent of
	// Brightness, 1 to 50; none is the default (display.go).
	AutoDimmest int `json:"auto_dimmest,omitempty"`

	// VideoBrightness is the least a Show's screen is lit while a video is on it, in percent,
	// whatever Brightness and auto-brightness say (display/video_light.go); 0 leaves it as it is.
	VideoBrightness int `json:"video_brightness,omitempty"`

	// Theme names the screen's palette; empty is the first one, "Custom" is Palette. It is the dark
	// mode's theme, which is the one worn unless ThemeMode says otherwise.
	Theme   string  `json:"theme,omitempty"`
	Palette Palette `json:"palette,omitempty"`

	// LightTheme is the light mode's theme, named as Theme is; empty is DefaultLightTheme. Its
	// "Custom" is LightPalette, the light mode's own, so a custom theme for each mode can be kept.
	LightTheme   string  `json:"light_theme,omitempty"`
	LightPalette Palette `json:"light_palette,omitempty"`

	// ThemeMode is which of the two the screen wears: empty for Theme, always, as before there were
	// modes; "light" for LightTheme; "auto" for the room's light to choose (display/theme_mode.go).
	ThemeMode string `json:"theme_mode,omitempty"`

	// Welcomed is the welcome card having been put away: on a Show from before first run (config.FirstRun)
	// it says that Show is set up, and finishing first run sets it too.
	Welcomed bool `json:"welcomed,omitempty"`

	// Clock24 shows times on the screen as 15:04 instead of 3:04 PM.
	Clock24 bool `json:"clock_24,omitempty"`
	// NoAMPM leaves the AM/PM off a 12-hour clock face: 3:04 alone. Times within a line of text (an
	// alarm's, an event's) keep theirs, where a bare 7:00 could be either. No effect on a 24-hour clock.
	NoAMPM bool `json:"no_ampm,omitempty"`

	// CameraMinutes is how long a camera opened from the screen stays up: 0 for the default minute,
	// -1 until it is tapped closed.
	CameraMinutes int `json:"camera_minutes,omitempty"`

	// CameraFit is how a camera's picture takes the screen on its view: "" whole and as large as the
	// screen takes it, "fill" the whole screen with the rest cut off, "native" at the size the camera
	// sends it, never larger.
	CameraFit string `json:"camera_fit,omitempty"`

	// CameraBands is how the camera view's strips at the top and the foot are drawn: "" a solid shade,
	// "fade" a shade that fades into the picture.
	CameraBands string `json:"camera_bands,omitempty"`

	// CameraShade is how dark those strips are: "light", "" the usual, "strong".
	CameraShade string `json:"camera_shade,omitempty"`

	// AnswerSeconds is how long a voice turn's words stay on the screen after it ends: 0 for the
	// default five seconds, -1 until they are tapped away.
	AnswerSeconds int `json:"answer_seconds,omitempty"`

	// DimAfterMinutes dims a Show's screen to its Dimmest once it has gone that long without a touch, a
	// turn or anybody seen near it, 0 for never (#275).
	DimAfterMinutes int `json:"dim_after_minutes,omitempty"`

	// ClockPosition is where the home screen's clock sits: empty for the center, "bottom-left",
	// "bottom-center" or "bottom-right" on a Show, "bottom" on the Spot; DateColor the date's color,
	// empty for the theme's (display/clock_position.go, clock_layout.go).
	ClockPosition string `json:"clock_position,omitempty"`
	DateColor     string `json:"date_color,omitempty"`
	// WeatherPosition is where the home screen's weather sits: empty for the top left, "top-right"
	// (display/clock_layout.go). The Show's only.
	WeatherPosition string `json:"weather_position,omitempty"`
	// GlanceChipSize is the size of the glance strip's text on the clock page: empty for Automatic (the
	// small face, the tiny one when that fits more chips), "small" or "tiny" to keep to one
	// (display/render_glance.go).
	GlanceChipSize string `json:"glance_chip_size,omitempty"`
	// GlanceWithMusic is where the glance chips go while the music strip is up: empty to hide them, as
	// they always did, or "above" for a row over the strip (display/render.go).
	GlanceWithMusic string `json:"glance_with_music,omitempty"`

	// ClockStyle is how the home screen's clock looks all day: empty for the classic face, or "big",
	// "flip", "led", "analog", "words", "sun", "dashboard", "binary", "world", "agenda", "glow", "nixie",
	// "stack" or "overlap" (display/clock_style.go). The night clock keeps its own look.
	ClockStyle string `json:"clock_style,omitempty"`

	// WeatherPage is the page put up for the weather (after a weather question, when the assistant
	// asks for the weather or radar page, and on a tap of the clock's weather): empty for the device's
	// own forecast page, or "addon:<id>" for an installed add-on that stands in for it (screen.standin,
	// standin1, display/addon_standin.go). It is reset to empty when that add-on is removed.
	WeatherPage string `json:"weather_page,omitempty"`

	// IdleScreen is the custom screen that stands in for the clock while nothing else is on the
	// screen: empty for the clock itself, or a custom screen's name (display/custom_screens.go). A name
	// this device does not have is the clock.
	IdleScreen string `json:"idle_screen,omitempty"`

	// WorldClocks are the World style's places, as time zone names ("Europe/London"); none for its
	// own three.
	WorldClocks []string `json:"world_clocks,omitempty"`

	// NightByHA leaves the night to Home Assistant: the hours are not followed, and it is night only
	// while the Night mode switch is on. Night keeps the hours, for choosing them again.
	NightByHA bool `json:"night_by_ha,omitempty"`

	// NightOverride is the Night mode switch turned "on" or "off" at NightOverrideAt (Unix seconds).
	// With hours set it holds until they next start or end the night; with NightByHA it holds until
	// the switch is turned again.
	NightOverride   string `json:"night_override,omitempty"`
	NightOverrideAt int64  `json:"night_override_at,omitempty"`

	// TurnStyle is how a voice turn is drawn: empty for the classic title and words, "wave" for a wave
	// moving with the voice, "equalizer" for bars, "vu" for a pair of needle meters, "orb" for a ball of
	// light, "hal" for the HAL 9000 computer's eye, "face" for a face of glowing strokes, or "cue" and
	// "captions" for a light over the page left up, with the words as captions for the second, or
	// "rainbow" for a glow round the edge with the words on a card (the Show's).
	TurnStyle string `json:"turn_style,omitempty"`

	// TimerStyle is how running timers show on the Show's clock: empty for the line under the date,
	// "ring", "corner", "banner" or "big".
	TimerStyle string `json:"timer_style,omitempty"`

	// Skin is a whole look for the screen over the theme and the font, on the Show, the Spot and the
	// Panel app: empty for none, "lcars" for the starship console, "eink" for ink on paper,
	// "synthwave", "hal9000", "c64", "techo5basic", "bigplain", "controlroom" or "prairie".
	// The one-color skins taken out in v1.6.9 read as their replacements (display.skinsGone).
	Skin string `json:"skin,omitempty"`

	// CallButton puts a Call button on the home screen, which opens the list of devices in the house
	// and phone contacts to call. Off until somebody wants it, so an update changes nobody's screen.
	CallButton bool `json:"call_button,omitempty"`

	// CallScreen is how a call being placed or up is drawn on the Show: empty for a page of its own
	// over everything, as it always was, so an update changes nobody's screen; "button" for a red Hang
	// up button where the Call button is, over whatever page is showing; "details" for that button with
	// who the call is with and how long it has lasted beside it. A call ringing keeps its page, and so
	// does a Drop In.
	CallScreen string `json:"call_screen,omitempty"`

	// WeatherStill keeps the weather page's sky still: no rain or snow falling across it. The
	// animation is on unless somebody turns it off, so a saved file without this is animated.
	WeatherStill bool `json:"weather_still,omitempty"`

	// MuteRingSubtle draws the Spot's muted ring thin and a dimmer red, for a dark room. Off until
	// somebody wants it, so an update changes nobody's screen.
	MuteRingSubtle bool `json:"mute_ring_subtle,omitempty"`

	// NoMicOffPill leaves "Microphone off" out of the header on a Show, whose red mute light already
	// says it (on unless this is set: the Show Microphone off switch, display/mic_off_pill.go, #621).
	// A board with no mute light shows it whatever this says.
	NoMicOffPill bool `json:"no_microphone_off_pill,omitempty"`

	// CameraDotWatchedOnly lights the Spot's camera dot only while a picture leaves the device, not
	// whenever the camera runs (#431). NoIdleRing leaves out the Spot's gray rim while nothing else is
	// on it. Both off until somebody wants them, so an update changes nobody's screen.
	CameraDotWatchedOnly bool `json:"camera_dot_watched_only,omitempty"`
	NoIdleRing           bool `json:"no_idle_ring,omitempty"`

	// MusicStrip is how many seconds music plays on the full now-playing page before the Show goes
	// back to its clock with the music in a strip at the foot: 0 keeps the full page, and 1 goes
	// straight to the strip without showing the full page first.
	MusicStrip       int  `json:"music_strip,omitempty"`
	ModernNowPlaying bool `json:"modern_now_playing,omitempty"`

	// Language is which words the screen listens for in a turn — "en", "de", "es", "fr", "it", "nl",
	// "pt", "ru", "ja" — empty for all of them. It has nothing to do with what the assistant understands or
	// says, which is Home Assistant's pipeline; it decides only which pages a sentence brings up.
	Language string `json:"language,omitempty"`

	// LanguageMoved is whether a saved screen language has had its one look for the ca move: the ca
	// key held the Valencian catalog until Central Catalan took it over, and a device saved with ca
	// chose Valencian, which it keeps under its own key (moveLanguage). It defaults to false so that a
	// file saved before it existed gets its look; a new device is born with it set.
	LanguageMoved bool `json:"language_moved,omitempty"`

	// ClockTap is what a tap on the clock does: empty starts a voice turn, as it always has,
	// "dashboard" puts the dashboard up, "deck" the deck (Show), and "nothing" leaves it, for a panel
	// that is talked to.
	ClockTap string `json:"clock_tap,omitempty"`

	// NoStyleSwipe stops a swipe left or right across the clock from turning its style (on unless
	// this is set; display/style_swipe.go).
	NoStyleSwipe bool `json:"no_style_swipe,omitempty"`

	// SwipeOrder is the owner's order for home faces in the clock-style swipe: built-in style
	// values (with ClassicSwipeKey for Classic) and installed add-on home faces as "addon:<id>".
	// Empty leaves the default order (display/style_cycle.go).
	SwipeOrder []string `json:"swipe_order,omitempty"`

	// SwipeExclude is the home faces the owner unchecked from the clock-style swipe, in the same
	// key form as SwipeOrder. Empty includes every face; a face installed later is absent from
	// both lists and is appended automatically.
	SwipeExclude []string `json:"swipe_exclude,omitempty"`

	// StyleCycleOn turns auto-cycle through the swipe faces on and off; the dwell each face stays
	// up lives in StyleCycleSeconds and survives switching this off, so turning auto-cycle back on
	// resumes at the owner's own pace (#1156).
	StyleCycleOn bool `json:"style_cycle_on,omitempty"`

	// StyleCycleSeconds is how many seconds auto-cycle keeps each face up while StyleCycleOn: at
	// least MinStyleCycleSeconds, and 0 (never set) means use DefaultStyleCycleSeconds when
	// auto-cycle is turned on.
	StyleCycleSeconds int `json:"style_cycle_seconds,omitempty"`

	// StyleCycleMinutes is the old auto-cycle interval, in fixed steps of 1, 2, 5, 10 or 30 minutes.
	// migrateStyleCycle converts it to StyleCycleSeconds and clears it; it is only read from files
	// saved before the dwell became free-form seconds (#1156).
	StyleCycleMinutes int `json:"style_cycle_minutes,omitempty"`

	// NoVolumeSwipe stops a swipe up or down on the clock from changing the volume (on unless this is
	// set; display/volume_swipe.go, #243).
	NoVolumeSwipe bool `json:"no_volume_swipe,omitempty"`

	// Font is the font the screen's words are drawn in: empty for Go, the screen's own, or one of the
	// others lib/fonts offers ("inter", "comicneue", ...). One this build does not have is Go.
	Font string `json:"font,omitempty"`

	// TextSize is how large the screen's words are drawn, in percent of the size the layout gives them;
	// 0 for the device's own (display.textSize). The boxes they sit in keep their size.
	TextSize int `json:"text_size,omitempty"`
}

// ClassicSwipeKey stands for the classic clock face ("") in SwipeOrder and SwipeExclude so every
// entry in JSON and on the setup page is non-empty.
const ClassicSwipeKey = "classic"

// DefaultStyleCycleSeconds is the suggested auto-cycle dwell when turned on without one: long enough
// to read a calendar day or a list at a glance, short enough to keep cycling (#1156).
const DefaultStyleCycleSeconds = 30

// The dwell Auto-cycle accepts when it is on: at least MinStyleCycleSeconds, so a face is never
// gone before it can be read, and at most MaxStyleCycleSeconds, a day, so a mistyped number cannot
// silently stop the rotation.
const (
	MinStyleCycleSeconds = 10
	MaxStyleCycleSeconds = 86400
)

// ValidStyleCycleSeconds reports whether seconds is unset (0) or a dwell between
// MinStyleCycleSeconds and MaxStyleCycleSeconds.
func ValidStyleCycleSeconds(seconds int) bool {
	return seconds == 0 || (seconds >= MinStyleCycleSeconds && seconds <= MaxStyleCycleSeconds)
}

// StyleCycleActive reports whether auto-cycle is stepping through faces: on, with a dwell it accepts.
func (s Screen) StyleCycleActive() bool {
	return s.StyleCycleOn && s.StyleCycleSeconds != 0 && ValidStyleCycleSeconds(s.StyleCycleSeconds)
}

// migrateStyleCycle turns an auto-cycle interval saved in minutes into the same dwell in seconds,
// so a device that was cycling keeps cycling at the same pace now that the setup page takes free
// seconds (#1156). A dwell already stored in seconds wins; the minutes field is cleared either way, and
// minutes that were never on offer, which did not cycle before, do not now.
func (c *Config) migrateStyleCycle() {
	minutes := c.Screen.StyleCycleMinutes
	c.Screen.StyleCycleMinutes = 0
	if !slices.Contains([]int{1, 2, 5, 10, 30}, minutes) {
		return
	}
	if c.Screen.StyleCycleSeconds == 0 {
		c.Screen.StyleCycleSeconds = minutes * 60
	}
	c.Screen.StyleCycleOn = true
}

// The text sizes TextSize may be other than 0: a size from a newer build or a hand-edited file is held
// to them rather than drawing words too small to read or too big for any box.
const (
	TextSizeLeast = 50
	TextSizeMost  = 200
)

// DefaultTheme is the palette a new device comes up in.
const DefaultTheme = "Ember"

// DefaultLightTheme is the light mode's theme until another is chosen.
const DefaultLightTheme = "Paper"

// The theme modes ThemeMode may be; the dark mode is empty.
const (
	ThemeModeLight = "light"
	ThemeModeAuto  = "auto"
)

// ThemeFor is the name of the light mode's theme, or the dark mode's.
func (s Screen) ThemeFor(light bool) string {
	switch {
	case !light:
		return s.Theme
	case s.LightTheme == "":
		return DefaultLightTheme
	}
	return s.LightTheme
}

// PaletteFor is the light mode's custom palette, or the dark mode's.
func (s Screen) PaletteFor(light bool) Palette {
	if light {
		return s.LightPalette
	}
	return s.Palette
}

// Palette is a custom theme's five colors, as #rrggbb.
type Palette struct {
	Ground string `json:"ground,omitempty"`
	Accent string `json:"accent,omitempty"`
	Text   string `json:"text,omitempty"`
	Dim    string `json:"dim,omitempty"`
	Rules  string `json:"rules,omitempty"`
}

// DefaultScreenBrightness is comfortable on a desk in a lit room; the panel's own top is glaring.
const DefaultScreenBrightness = 60

func defaultScreen() Screen {
	return Screen{On: true, Brightness: DefaultScreenBrightness, Auto: true, Theme: DefaultTheme}
}

// languageSplits are the languages that have been split into variants: the old key held one of
// them, and a device saved under it chose that one on purpose, so it keeps it under the variant's
// own key and hears once about whatever took the old key over. A future split — an Argentine
// Spanish, a Cantonese beside Mandarin, an Australian English — is a line here, and the notice
// comes with it. announces is the new thing's name as the menu itself shows it.
var languageSplits = []struct{ was, keeps, announces string }{
	{"ca", "ca-valencia", "Català"},
}

// moveLanguage gives a device saved before its language was split into variants the variant's own
// key, so the old key is free for the one that took it over: everybody who set it chose the old
// content on purpose, and wakes up in it. One look per file — the flag says it has been seen — so
// a key chosen after the move means what it now says, and stays. It reports the name of what the
// menu has gained, which is what the start-up tells the owner about.
func (c *Config) moveLanguage() string {
	if c.Screen.LanguageMoved {
		return ""
	}
	c.Screen.LanguageMoved = true
	for _, s := range languageSplits {
		if c.Screen.Language == s.was {
			c.Screen.Language = s.keeps
			return s.announces
		}
	}
	return ""
}

type ScreenWriter struct{ st *Store }

func (w ScreenWriter) On(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.On = v })
}

func (w ScreenWriter) Brightness(v int) error {
	return w.st.Update(func(c *Config) { c.Screen.Brightness = v })
}

func (w ScreenWriter) Auto(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.Auto = v })
}

func (w ScreenWriter) Theme(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.Theme = v })
}

// ThemeFor saves the light mode's theme, or the dark mode's.
func (w ScreenWriter) ThemeFor(light bool, v string) error {
	if !light {
		return w.Theme(v)
	}
	return w.st.Update(func(c *Config) { c.Screen.LightTheme = v })
}

// ThemeMode saves which theme the screen wears: "", ThemeModeLight or ThemeModeAuto.
func (w ScreenWriter) ThemeMode(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.ThemeMode = v })
}

// Themes saves both modes' themes and the mode at once, as the setup page sets them.
func (w ScreenWriter) Themes(dark, light, mode string) error {
	return w.st.Update(func(c *Config) { c.Screen.Theme, c.Screen.LightTheme, c.Screen.ThemeMode = dark, light, mode })
}

func (w ScreenWriter) NightLightLevel(v int) error {
	return w.st.Update(func(c *Config) { c.Screen.NightLightLevel = min(max(v, 0), 10) })
}

func (w ScreenWriter) AutoDimmest(v int) error {
	return w.st.Update(func(c *Config) { c.Screen.AutoDimmest = min(max(v, 0), 50) })
}

func (w ScreenWriter) VideoBrightness(v int) error {
	return w.st.Update(func(c *Config) { c.Screen.VideoBrightness = min(max(v, 0), 100) })
}

func (w ScreenWriter) NightLight(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.NightLight = v })
}

func (w ScreenWriter) NightInfo(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.NightInfo = v })
}

func (w ScreenWriter) NoNightAlarm(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.NoNightAlarm = v })
}

func (w ScreenWriter) NightTapLifts(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.NightTapLifts = v })
}

// IgnoreRoomLights is taken back when it could not be saved, since a change to it asks for a reconnect
// that a change not kept must not get, nor carry to the next one saved.
func (w ScreenWriter) IgnoreRoomLights(v bool) error {
	return w.st.UpdateOrUndo(func(c *Config) { c.Screen.IgnoreRoomLights = v })
}

func (w ScreenWriter) NightClockStyle(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.NightClockStyle = v })
}

func (w ScreenWriter) NightClockBrightness(v int) error {
	return w.st.Update(func(c *Config) { c.Screen.NightClockBrightness = v })
}

func (w ScreenWriter) NightWarm(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.NightWarm = v })
}

func (w ScreenWriter) AdaptiveBacklight(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.AdaptiveBacklight = v })
}

// AtNight sets both at once: the night light, and whether it is the red clock. NightDark is cleared.
func (w ScreenWriter) AtNight(light, red bool) error {
	return w.AtNightDark(light, red, false)
}

// AtNightDark sets all three at once: the night light, whether it is the red clock, and on the Spot
// whether the night puts the screen out.
func (w ScreenWriter) AtNightDark(light, red, dark bool) error {
	return w.st.Update(func(c *Config) {
		c.Screen.NightLight, c.Screen.NightRed, c.Screen.NightDark = light, light && red, !light && dark
	})
}

func (w ScreenWriter) Night(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.Night = v })
}

func (w ScreenWriter) Welcomed(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.Welcomed = v })
}

func (w ScreenWriter) Clock24(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.Clock24 = v })
}

// ClockFormat sets the 24-hour clock and the AM/PM together, as one choice.
func (w ScreenWriter) ClockFormat(h24, noAMPM bool) error {
	return w.st.Update(func(c *Config) { c.Screen.Clock24, c.Screen.NoAMPM = h24, noAMPM })
}

func (w ScreenWriter) CameraMinutes(v int) error {
	return w.st.Update(func(c *Config) { c.Screen.CameraMinutes = v })
}

func (w ScreenWriter) CameraFit(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.CameraFit = v })
}

func (w ScreenWriter) CameraBands(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.CameraBands = v })
}

func (w ScreenWriter) CameraShade(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.CameraShade = v })
}

// NightWeekend saves the weekend's night hours; empty is the same as every other night.
func (w ScreenWriter) NightWeekend(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.NightWeekend = v })
}

func (w ScreenWriter) NightByHA(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.NightByHA = v })
}

// NightOverride saves the Night mode switch: "on", "off", or "" to follow the hours again.
func (w ScreenWriter) NightOverride(v string, at int64) error {
	return w.st.Update(func(c *Config) { c.Screen.NightOverride, c.Screen.NightOverrideAt = v, at })
}

func (w ScreenWriter) ClockPosition(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.ClockPosition = v })
}

func (w ScreenWriter) Font(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.Font = v })
}

// TextSize saves the size of the screen's words in percent, held to TextSizeLeast..TextSizeMost; 0 or
// less goes back to the device's own.
func (w ScreenWriter) TextSize(v int) error {
	if v > 0 {
		v = min(max(v, TextSizeLeast), TextSizeMost)
	} else {
		v = 0
	}
	return w.st.Update(func(c *Config) { c.Screen.TextSize = v })
}

func (w ScreenWriter) ClockStyle(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.ClockStyle = v })
}

func (w ScreenWriter) WeatherPage(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.WeatherPage = v })
}

func (w ScreenWriter) IdleScreen(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.IdleScreen = v })
}

func (w ScreenWriter) WorldClocks(v []string) error {
	v = slices.Clone(v)
	return w.st.Update(func(c *Config) { c.Screen.WorldClocks = v })
}

func (w ScreenWriter) DateColor(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.DateColor = v })
}

func (w ScreenWriter) WeatherPosition(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.WeatherPosition = v })
}

func (w ScreenWriter) GlanceChipSize(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.GlanceChipSize = v })
}

func (w ScreenWriter) GlanceWithMusic(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.GlanceWithMusic = v })
}

func (w ScreenWriter) DimAfterMinutes(v int) error {
	return w.st.Update(func(c *Config) { c.Screen.DimAfterMinutes = max(v, 0) })
}

func (w ScreenWriter) AnswerSeconds(v int) error {
	return w.st.Update(func(c *Config) { c.Screen.AnswerSeconds = v })
}

func (w ScreenWriter) TurnStyle(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.TurnStyle = v })
}

func (w ScreenWriter) TimerStyle(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.TimerStyle = v })
}

func (w ScreenWriter) Skin(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.Skin = v })
}

func (w ScreenWriter) WeatherStill(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.WeatherStill = v })
}

func (w ScreenWriter) MuteRingSubtle(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.MuteRingSubtle = v })
}

func (w ScreenWriter) NoMicOffPill(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.NoMicOffPill = v })
}

func (w ScreenWriter) CameraDotWatchedOnly(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.CameraDotWatchedOnly = v })
}

func (w ScreenWriter) NoIdleRing(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.NoIdleRing = v })
}

func (w ScreenWriter) NoStyleSwipe(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.NoStyleSwipe = v })
}

// SwipeFaces saves the owner's swipe face order and excluded faces; empty slices are stored as nil
// so omitempty leaves default configs unchanged.
func (w ScreenWriter) SwipeFaces(order, exclude []string) error {
	var o, x []string
	if len(order) > 0 {
		o = slices.Clone(order)
	}
	if len(exclude) > 0 {
		x = slices.Clone(exclude)
	}
	return w.st.Update(func(c *Config) {
		c.Screen.SwipeOrder, c.Screen.SwipeExclude = o, x
	})
}

// StyleCycle turns auto-cycle on and off and saves its dwell with it, in one write. Seconds of 0 keep the
// dwell there is, so turning it back on resumes at the owner's pace (#1156); a dwell outside
// MinStyleCycleSeconds to MaxStyleCycleSeconds is refused, leaving both alone.
func (w ScreenWriter) StyleCycle(on bool, seconds int) error {
	if !ValidStyleCycleSeconds(seconds) {
		return fmt.Errorf("style cycle: dwell %d outside %d..%d seconds", seconds, MinStyleCycleSeconds, MaxStyleCycleSeconds)
	}
	return w.st.Update(func(c *Config) {
		c.Screen.StyleCycleOn = on
		if seconds != 0 {
			c.Screen.StyleCycleSeconds = seconds
		}
	})
}

func (w ScreenWriter) NoVolumeSwipe(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.NoVolumeSwipe = v })
}

func (w ScreenWriter) CallButton(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.CallButton = v })
}

func (w ScreenWriter) CallScreen(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.CallScreen = v })
}

func (w ScreenWriter) MusicStrip(seconds int) error {
	return w.st.Update(func(c *Config) { c.Screen.MusicStrip = max(seconds, 0) })
}

func (w ScreenWriter) ModernNowPlaying(on bool) error {
	return w.st.Update(func(c *Config) { c.Screen.ModernNowPlaying = on })
}

func (w ScreenWriter) Language(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.Language = v })
}

func (w ScreenWriter) LanguageMoved(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.LanguageMoved = v })
}

func (w ScreenWriter) ClockTap(v string) error {
	return w.st.Update(func(c *Config) { c.Screen.ClockTap = v })
}

// CustomFor saves the light mode's custom palette, or the dark mode's, and makes it that mode's theme.
// The other mode's is left as it is.
func (w ScreenWriter) CustomFor(light bool, p Palette) error {
	return w.st.Update(func(c *Config) {
		if light {
			c.Screen.LightPalette, c.Screen.LightTheme = p, "Custom"
		} else {
			c.Screen.Palette, c.Screen.Theme = p, "Custom"
		}
	})
}

// ClockHold is whether a finger held on the clock is told to Home Assistant.
func (w ScreenWriter) ClockHold(v bool) error {
	return w.st.Update(func(c *Config) { c.Screen.ClockHold = v })
}
