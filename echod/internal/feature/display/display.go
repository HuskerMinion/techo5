//go:build !dot && !spot

// Package display is the Echo Show's screen: what the device shows on it, what a finger on it does,
// and what Home Assistant gets for it.
//
// The screen follows the conversation. Idle, it is a clock; while a turn runs it says what the
// device is doing and shows the words — what was heard, then the answer — and lets them linger a
// while after the turn ends. Everything is drawn by the daemon itself onto the kernel framebuffer
// (hardware/screen): no compositor, no browser, no Android.
//
// A tap does what the Dot's action button does: starts a turn, or ends the one running; on a dark
// screen it only lights it. A vertical swipe is the volume, a notch per step, with the level shown
// while it moves. The room's light dims the panel when auto-brightness is on; what Home Assistant
// sets is the ceiling.
//
// To Home Assistant the screen is a light with brightness only — on/off and how bright, which is
// what people automate — plus a switch for auto-brightness.
package display

import (
	"context"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/assistant"
	"github.com/HuskerMinion/techo5/echod/internal/feature/babymon"
	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
	"github.com/HuskerMinion/techo5/echod/internal/feature/camstream"
	"github.com/HuskerMinion/techo5/echod/internal/feature/cast"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/deck"
	"github.com/HuskerMinion/techo5/echod/internal/feature/doorbell"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firmware"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
	"github.com/HuskerMinion/techo5/echod/internal/feature/presence"
	"github.com/HuskerMinion/techo5/echod/internal/feature/remind"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
	"github.com/HuskerMinion/techo5/echod/internal/feature/setup"
	"github.com/HuskerMinion/techo5/echod/internal/feature/takes"
	"github.com/HuskerMinion/techo5/echod/internal/feature/talkback"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/ambient"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/keepawake"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
	"github.com/HuskerMinion/techo5/echod/internal/service"
)

func init() {
	// A panel that cannot be opened is retried rather than given up on: the device answers without
	// it, and a boot where the node was late should still end with a screen.
	component.Register(component.Device, Get(), component.Order(60),
		component.Supervise(service.Restart(time.Second, 30*time.Second)))
}

// hasEqualizer is whether this screen offers the equalizer turn screen: the Show's does; the Spot's
// round one would want its own.
const hasEqualizer = true

// hasTimerStyles is whether the clock offers the timer styles (render_timers.go): the Show's does;
// the Spot keeps its timers around the rim.
const hasTimerStyles = true

// hasSkins is whether the screen offers skins (skin.go): the Show's does, and the Spot's.
const hasSkins = true

const (
	// volumeShow is how long the level stays up after it last moved.
	volumeShow = 2 * time.Second

	// idleFrame and activeFrame are how often the screen is redrawn: once a second for a clock, and
	// fast enough for the listening indicator to breathe and the volume to follow a finger.
	idleFrame = time.Second

	// flipFrame is how often the night's flip clock is drawn while a card is flipping.
	flipFrame   = 33 * time.Millisecond
	activeFrame = 150 * time.Millisecond

	// floor is the dimmest an "on" backlight goes: Fire OS's own floor in a dark room. The night light's
	// lowest steps glow at 1 to 3 (glowSteps), so the panel is plainly lit here. It is under a Brightness
	// of 1 or 2 percent too, which gives 4 and 5 rather than 8.
	floor = 4

	// Auto-brightness: the fraction of the ceiling the room's light allows, from the dimmest (the
	// Dimmest setting, defaultDimmest percent until it is set) at 1 lux and below, rising on a log curve
	// to the full ceiling at brightLux. Applied through a running average so a passing shadow does not
	// flicker the panel.
	defaultDimmest = 12
	darkLux        = 2.0
	brightLux      = 400.0
	autoSmooth     = 0.25
)

type Display struct {
	// kin is the list a finger scrolls exactly and the one it threw (kinetic.go).
	kin kinetic

	boost boost // the cores held while the screen is in use (boost.go)

	// camButtons is the camera page's action buttons between taps: the one armed (camera_buttons.go).
	camButtons cameraButtons

	// camClosedFrom and camClosedAt remember a vertical swipe that closed the camera page (#930):
	// touch.Screen reports one SwipeUp or SwipeDown per notch from the same starting point while the
	// finger keeps moving, and the remaining notches of that finger must not change the volume or
	// open the settings or deck once the view is gone.
	camClosedFrom image.Point
	camClosedAt   time.Time

	// customs is the custom screens between frames (custom_screens.go).
	customs customState

	// addon is the add-on screen between frames, under mu (addon_screen.go).
	addon addonUI

	// stepper is a stepper's − or + held down on the settings screen, repeating (stepper_hold.go).
	stepper stepRepeat

	// holdsMu makes reading whether holds are wanted and telling the touchscreen one step (applyHolds).
	holdsMu sync.Mutex

	light *esphome.Light
	auto  *esphome.Switch
	// power is Screen power, the screen's on and off as a switch, and roomSw Screen ignores room light
	// commands (screen_room.go).
	power  *esphome.Switch
	roomSw *esphome.Switch
	clock  *esphome.Select
	// clockStyleSel is Clock style, how the clock looks all day (clock_style.go).
	clockStyleSel *esphome.Select
	// idleScreenSel is Idle screen, the clock or a custom screen in its place (custom_screens.go).
	idleScreenSel *esphome.Select
	// weatherPageSel is Weather page, TECHO5's forecast page or an add-on's (addon_standin.go).
	weatherPageSel *esphome.Select
	// fontSel is Screen font, the font of every word the screen draws (font.go).
	fontSel    *esphome.Select
	fontOpts   *component.Options
	fontsReady atomic.Bool
	// textSizeSel is Screen text size, how large those words are drawn (text_size.go).
	textSizeSel *esphome.Select
	// styleNamed is the clock style a swipe turned to, said on the clock until styleNamedUntil; or the
	// word that answers a hold on the clock (clockHeld).
	styleNamed      string
	styleNamedUntil time.Time
	// styleCycle tracks eligible time toward the next automatic clock-style step (style_cycle.go).
	styleCycle styleCycle
	// clockUp is the last frame having been the clock page itself, in whatever style: not the light
	// before an alarm, the screensaver, the night clock or another page. A swipe turns the style only
	// on it.
	clockUp bool
	// saverUp is the last frame having been the screensaver's photos, where a swipe turns to the next
	// photo or the one before (#502).
	saverUp bool
	// camTime is how long a camera opened from the screen stays up, and answerTime how long a turn's
	// words do once it is over.
	camTime    *esphome.Select
	clockPos   *esphome.Select // Clock position, dateCol Date color and weatherPos Weather position (clock_layout.go)
	dateCol    *esphome.Select
	weatherPos *esphome.Select
	glanceSz   *esphome.Select // Glance chip size and glanceMus Chips while music plays (clock_layout.go)
	glanceMus  *esphome.Select
	answerTime *esphome.Select
	// idleDimSel is Dim after idle (idle_dim.go).
	idleDimSel *esphome.Select
	// dimBtn and dimSensor are the Dim screen button and the Screen dimmed sensor (idle_dim_show.go).
	dimBtn     *esphome.Button
	dimSensor  *esphome.BinarySensor
	turnStyle  *esphome.Select
	timerStyle *esphome.Select
	skinSl     *esphome.Select
	clockTap   *esphome.Select // what a tap on the clock does (clock_tap.go)
	// callBtn is the home screen's Call button, on or off (callbutton.go).
	callBtn *esphome.Switch
	// saverBtn and saverHideBtn are the Show and Hide screensaver buttons (screensaver_show.go).
	saverBtn, saverHideBtn *esphome.Button
	// callScreenSel is how a call is drawn: its page, or Hang up over the page (callscreen.go).
	callScreenSel *esphome.Select
	// styleSwipeSw is Swipe between clock styles (style_swipe.go).
	styleSwipeSw *esphome.Switch
	// volumeSwipeSw is Swipe for volume (volume_swipe.go).
	volumeSwipeSw *esphome.Switch
	// nightTapSw is Tap lifts the night light (night_tap_show.go).
	nightTapSw *esphome.Switch
	// nightInfoSw is Night clock shows Next up and notifications (night_info.go).
	nightInfoSw *esphome.Switch
	// nightAlarmSw is Night clock shows the next alarm (night_alarm.go): an Echo Show 5's or Show 8's alone.
	nightAlarmSw *esphome.Switch
	// weatherFx is the weather page's sky moving, on or off (weatherfx.go).
	weatherFx *esphome.Switch
	lang      *esphome.Select

	mu sync.Mutex
	// Update dialog state, protected by mu.
	updateActive     bool
	updateProgress   float32
	updatePhase      string
	updateTarget     string
	updateMessage    string
	updateErrorUntil time.Time
	// updateDismissed is a tap having put the dialog away while the install carries on; updateSeen
	// is when the installer last reported anything, so a stuck one can time the dialog out.
	updateDismissed bool
	updateSeen      time.Time
	on              bool
	ceiling         int // percent Home Assistant asked for
	autoOn          bool
	level           float64 // backlight actually applied, 0..BacklightMax, as a running average
	settled         bool    // level has reached the target; settle steps it there between readings
	dimLux          luxHold // the room's light auto-brightness goes by, held a moment before it dims
	// lightMu makes each relight one step, from working out the level to writing it.
	lightMu sync.Mutex
	// sunriseLit is the light before an alarm having been on at the last settle tick (autobright.go).
	sunriseLit bool
	// lightOff is the screen turned off by somebody while the wake light was held at full after an
	// alarm (#161): the panel stays off for that light, and its page and level stay away if the panel
	// is lit again some other way (wakeLight). The light ring, if any, is the alarm's and stays. It is
	// saved with the moment that light waits for (config.Alarms.HeldDark), so a restart keeps it.
	lightOff atomic.Bool
	// lightOffWaits is a lightOff brought back by a restart, as the moment its light waits for in Unix
	// nanoseconds, until that light is seen again: a helper's hold is not held until Home Assistant
	// has said what the helper is set to, and that moment is not the light being over.
	lightOffWaits atomic.Int64

	// frameStarts counts the frames begun and frameDone is the number of the last one drawn, for Demo to
	// know when a frame begun after its placeholders went in has been drawn.
	frameStarts, frameDone atomic.Uint64

	view       voice.State
	viewAt     time.Time
	reviewPage int       // the finished answer's page swiped to, from 1; 0 is the one the voice ended on; under mu
	turnBegan  time.Time // when the current or most recent voice turn started (addonPageInTurn)
	volume     int
	volAt      time.Time
	// volFollowed is the level shown being the followed player's on Now Playing, a percentage, rather
	// than this device's steps (volume_swipe.go).
	volFollowed bool
	// vslider is the volume slider over Now Playing (volume_slider_show.go).
	vslider volumeSlider

	// The dashboard page: asked for, when last touched, whether the last frame drew it, whether the
	// touchscreen was put in follow mode for it, and a finger that started at its left edge.
	dash          bool
	dashHeld      bool // put up by Home Assistant: stays until it is taken down, not dashForgotten
	dashNight     bool // opened by a tap on the night screen: the one shown, and used, over the night
	dashTouched   time.Time
	dashShowing   bool
	dashFollow    bool
	dashEdge      int // edgeNone, or the edge the finger on it started at
	dashEdgeAt    image.Point
	castShowing   bool         // the cast page is up: every finger is its
	dashKbd       dashKeyboard // the keyboard over a streamed page (dash_keyboard.go)
	dashKbdWake   *time.Timer  // to look again when that keyboard has been left long enough
	dashAwayUntil time.Time    // the idle dashboard put away, the clock up until then
	dashScroll    int          // how far down the drawn dashboard is scrolled
	tessPage      int          // the Tessera page's page shown (tessera.go)
	tessRev       string       // the revision of the Tessera layout it was shown on
	dashScrollFor string       // the dashboard it is scrolled on
	dashDrag      drawnDrag    // a finger moving on the drawn dashboard
	dashAdjust    dashAdjusting
	// rooms is which room the drawn dashboard shows as Rooms, and how it is turned, and roomF a finger
	// on it (drawn_rooms.go).
	rooms       roomsView
	roomF       roomFinger
	dashColor   *dashboard.LightColor // the color sheet, while it is up
	dashMedia   *mediaSheet           // the media sheet, while it is up
	dashClimate *climateSheet         // the thermostat sheet, while it is up
	climateTaps map[string]climateTap // the preset last tapped on each thermostat's sheet (follow)
	dashFan     *fanSheet             // the fan sheet, while it is up
	dashAlarm   *alarmSheet           // the alarm sheet, while it is up
	dashVacuum  *vacuumSheet          // the vacuum sheet (the Tessera page's), while it is up
	dashLibrary *librarySheet         // the music library, while it is up
	sheetSent   sliderSent            // what a sheet's slider last sent, while a finger moves it
	dashHolds   bool                  // the drawn dashboard is up, and wants a finger held still reported
	clockHolds  bool                  // the plain clock is up and Hold on the clock is on (gesture_hold.go)
	recordHolds bool                  // an announcement is being recorded: a hold on its strip throws it away
	photoHolds  bool                  // a slideshow photo is up and wants a hold for the hide sheet (photo_hide.go)
	photoHide   *photoHideView        // the hide-photo sheet, while it is up
	link        linkWatch             // whether Home Assistant and the Wi-Fi are there, for the header

	poke chan struct{}

	// shots are screenshot requests, answered with a copy of the next frame drawn.
	shots chan chan *image.RGBA
	// shotPlain is whether the frame last sent went to the panel without the skin's filter (unskinned), so
	// a screenshot of it is left plain too (skinnedCopy).
	shotPlain bool
	dev       *screen.Device
	r         *renderer

	// booting is the splash: from the first frame until Home Assistant is listening and at least
	// splashMin has passed.
	booting bool
	started time.Time
	// tried is the splash having asked Home Assistant once whether it takes the device's token, so a
	// refused one ends the splash at once rather than after unreachableWait (#706).
	tried bool
	logo  *splash

	// sheet is the settings sheet being shown; restartArm is the first of the two taps Restart wants.
	sheet      bool
	sheetAt    time.Time // the last touch on it, or when it opened, for closing it when left alone
	restartArm time.Time
	forgetArm  time.Time // the first of the two taps Forget wants (forgetRow)

	// sheetCtl is where the settings screen is: the open category, a list open over it, how far each
	// is scrolled, and the editors.
	sheetCtl

	// drawer is Cameras and Radio, in from the right over the clock: drawerTab is which,
	// drawerScroll how far its list is scrolled, and drawerPick a list of choices open over it.
	drawer       bool
	drawerTab    int
	drawerScroll int
	drawerPick   string
	// appsPop is a panel's apps list open over the clock, from a tap on it (tablet_apps_panel.go).
	appsPop bool
	// appsPopAt is when the apps list was last opened or touched; it closes appsPopFor after.
	appsPopAt time.Time

	// touchedAt is the last finger on the panel; nightDark is the screen having been put out by the
	// night schedule rather than by anyone.
	touchedAt time.Time
	// usedAt is when the screen was last in use other than by a finger (a turn, a call, somebody near),
	// idleDimmed whether Dim after idle or the Dim screen button has it down, and dimAskedAt when that
	// button was pressed (idle_dim_show.go).
	usedAt     time.Time
	idleDimmed bool
	dimAskedAt time.Time
	nightDark  bool

	// nightGlow is the screen turned down to a night light by the night schedule, until a touch or
	// the end of the night brings it back.
	nightGlow bool

	// nightHours and atNight are the night's settings in Home Assistant, glowLevel the night light's
	// brightness.
	nightHours, atNight *esphome.Select
	// nightStart and nightEnd are the night's custom hours, to the quarter hour.
	nightStart, nightEnd *esphome.Select
	// weekendStart and weekendEnd are the weekend's nights, when they differ (#305).
	weekendStart, weekendEnd *esphome.Select
	// nightStyle is the red night clock's look, nightBrightness its pixel brightness (1..5).
	nightStyle      *esphome.Select
	nightBrightness *esphome.Select
	glowLevel       *esphome.Number
	glowUntil       time.Time
	glowTimer       *time.Timer
	// warmthSw is Night warmth (night_warmth.go).
	warmthSw *esphome.Switch
	// micOffSw is Show Microphone off (mic_off_pill.go), offered only where a mute light says it.
	micOffSw *esphome.Switch
	// liftSw is Adaptive backlight (adaptive_backlight.go), offered only where the GPU draws the panel.
	liftSw *esphome.Switch
	// dimmestNum is the Dimmest setting in Home Assistant: how dark auto-brightness goes.
	dimmestNum *esphome.Number
	// videoLightNum is the least the screen is lit under a video, and videoRaised that light being in the
	// backlight's level now: relightMode sets it as it works the level out (video_light.go).
	videoLightNum *esphome.Number
	videoRaised   bool
	// nightMode is Night mode: Home Assistant turning the night on and off; nightShown what it last said.
	nightMode  *esphome.Switch
	nightShown bool
	nightSeen  bool // nightShown has been sent at least once
	// nightPubMu keeps publishing the Night mode switch to one caller at a time (showNightMode).
	nightPubMu sync.Mutex

	// wide is the Show 8's bigger, brighter panel, which glows harder at the same backlight.
	wide bool

	// slideshowIdleSince is when the screen last became the plain idle page (nothing else showing);
	// zero while it is not. Screensaver mode waits for this to run long enough before taking over.
	slideshowIdleSince time.Time

	// wifi is the Wi-Fi pages' state; wifiOpen shows them. wifiAt is when the status was last read.
	wifi     wifiState
	wifiOpen bool
	wifiAt   time.Time

	// firstRun is what the first-run steps keep between frames (firstrun.go).
	firstRun firstRunState

	// camtest is the camera test page (camtest_page.go), while it is up.
	camtest *camTest

	// qrscan is the QR scan Home Assistant asked for (qrscan_page.go), while it is up.
	qrscan *qrScan

	// quiet is a turn that was a screen command ("go home", "show the deck"): its words and reply
	// are not shown, so the screen moves at once. radioCue is when Home Assistant last named a
	// station as playing, which comes seconds before the stream does.
	quiet    bool
	radioCue time.Time
	// radioTapped is when a station was last tapped on the list: the now-playing page is up from then
	// while the station is starting (radioStarting), for radioCueFor at the most.
	radioTapped time.Time
	// musicPendingAt is when music was last asked for from here (a play in the library, a resume) and
	// the page is held up for it (musicPending); musicPendingFresh is for one just chosen.
	musicPendingAt    time.Time
	musicPendingFresh bool
	musicPendingStops uint64 // media.StopCount when the hold began

	// weatherArmed is a weather question in progress; weatherUntil is how long the forecast page
	// stays once the turn is over. sun caches today's sun times per minute for the frame loop.
	weatherArmed bool
	weatherUntil time.Time
	sun          sunCache

	// askedNight is a page Home Assistant asked for at night (askedAtNight), the forecast, the rain map
	// or the calendar: shown over the night for as long as it is up, however long a tap keeps it there,
	// and let go once it has closed (askedUp).
	askedNight bool

	// The calendar page (render_calendar.go): up until calUntil, on calMonth, as calDay's list when
	// that is set, or the coming days' agenda when calAgenda is, with calDetail's window open over it
	// when that is.
	calUntil  time.Time
	calMonth  time.Time
	calDay    time.Time
	calAgenda bool
	calDetail *hass.Event
	calScroll int // the day's list or the agenda, scrolled this many rows; the day's hours, this many hours
	// calPagedFrom is where the finger that last turned a page of it came down, and calPagedAt when its
	// last notch was: that finger's further notches turn no more (calendarGesture).
	calPagedFrom image.Point
	calPagedAt   time.Time
	calKept      int // the agenda's scroll while one of its days is open, for Done to return to
	// calWeek is the week view, of the week holding calDay; calFromWeek is a day opened from it, which its
	// Done goes back to.
	calWeek, calFromWeek bool
	// calChips is the list of every calendar open over the month, from its chips' "+N".
	calChips bool

	// lookEnts are the calendar's look in Home Assistant (calendar_look.go), in lookSwitches' order.
	lookEnts []esphome.Entity

	// nextUp is the clock's next-up card as last worked out (render_nextup.go), by the frame loop alone.
	nextUp nextUpKept

	// The slideshow's photo and the now-playing picture, scaled to the screen when home made them at
	// another size (screen_sized.go).
	bgSized, saverSized, artSized screenSized
	musicCoverSized               screenSized

	// press is the finger a press is shown under, pageShown the page the last frame drew, which a
	// finger lands on, and pressSeq counts the presses (press.go).
	press     pressState
	pageShown pageID
	pressSeq  uint64
	// seekF is a finger on a bar to seek on (seekbar.go).
	seekF seekFinger

	// The deck page (deck.go): up while deckUp, on deckPage, with deckPress the press being shown.
	deckUp    bool
	deckPage  int
	deckPress deckPress
	// deckOnScreen is whether the last frame drew the deck: a camera, the settings or a page asked
	// for by voice can be over it while it stays up, and then the touches are theirs. deckDrawn is
	// what that frame showed, so an unchanged deck isn't drawn again every second.
	deckOnScreen bool
	deckDrawn    string
	// clockDrawn is clockFrameKey of the last frame that drew the plain clock whole, at clockDrawnAt;
	// clockCalm is that frame having ended on nothing moving but the weather art's sky, so the frames
	// after it with the same key are drawn as it was (frame). calmNext is what such a frame asked for,
	// and poked is the loop woken by something happening rather than by the time it asked for.
	clockDrawn   string
	clockDrawnAt time.Time
	clockCalm    bool
	// picWholeAt is the second the page was last drawn whole in: the weather over a dashboard's picture
	// moves alone until it is over (picture_weather.go).
	picWholeAt int64
	// wordsMay is the last frame having ended with only the words over a photo moving (words_fade.go), drawn
	// whole in the second wordsWholeAt.
	wordsMay     bool
	wordsWholeAt int64
	// fades and picturesDrawn are the frame loop's own (picture_fade.go): a fade's cost, and whether the
	// frame being drawn got as far as a page.
	fades         fadeTally
	picturesDrawn bool
	calmNext      time.Duration
	poked         bool
	// A page's sliding lines (marquee.go) move alone after a frame drawn whole at marqWhole, which
	// asked of itself for its next frame in marqWait (before its lines' own pace): marqMay is the last
	// frame having been that one, or one that moved only the lines after it. marqDrew is the frame under
	// way having been drawn whole with lines that can so move, for the loop to take its wait. marqCalm is
	// that frame having been calm but for its lines (calmNext before they shortened its wait): only then
	// is a clock with the same key the same for as long as it keeps a frame (artStep).
	marqWhole                   time.Time
	marqWait                    time.Duration
	marqMay, marqDrew, marqCalm bool
	// clockKey is clockFrameKey as worked out at the Unix second clockKeyAt.
	clockKey   string
	clockKeyAt int64
	tintShown  screen.Tint // the night tint last given to the screen (night_warmth.go)

	// popup is an event popped up on the screen (calendar_popup.go), until popupUntil or a tap;
	// popupNext is when the calendar is next looked at (what was shown is kept in the config).
	popup      *hass.Event
	popupUntil time.Time
	popupNext  time.Time
	popupQueue []hass.Event         // due while another was up: shown next
	popupGone  map[string]time.Time // events tapped away on another device (popupMatch), and when; kept in the config too
	pop        popupEntities        // the pop-ups' settings in Home Assistant

	// The alert page (alerts.go): up until alertUntil, on alertIdx of the alerts at home, scrolled
	// alertScroll lines.
	alertUntil  time.Time
	alertIdx    int
	alertScroll int
	// radar is the rain map in place of the forecast, while the weather page is up.
	radar bool

	// away is the now-playing page put away by a swipe, and awayTrack/awayStation are what was playing
	// when it went: the next track brings it back, so a dismissal costs nothing and never strands the
	// buttons. awayPlaying is whether that track was playing at the last look, which is how a start
	// after a stop is told apart from the track simply going on.
	away        bool
	awayTrack   string
	awayStation string
	awayPlaying bool
	// awayQuiet is a page put away by the quiet (quietAway) rather than by a swipe: it goes into the strip
	// only until the music has been quiet for stripQuietAway (#150).
	awayQuiet bool
	// musicQuiet is how long the music on the page has been paused or stopped: past pausedAway the page
	// puts itself away, as a swipe would, and playing again brings it back.
	musicQuiet quietTimer

	// strip is the music strip's setting in Home Assistant; stripKey/stripSince are the track the strip
	// is timing and when it started, stripFullUntil a tap on the strip's song bringing the full page
	// back, and showingStrip whether the last frame had it, for the touch handler.
	strip          *esphome.Select
	stripKey       string
	stripSince     time.Time
	stripFullUntil time.Time
	showingStrip   bool

	// themeSel and lightThemeSel are the dark and light modes' themes in Home Assistant, and themeShown
	// what each was last set to (themeMu, held across the Set too, so an older name can't land last);
	// themeModeSel is Theme mode, which of them is worn (theme_mode.go).
	themeSel      *esphome.Select
	lightThemeSel *esphome.Select
	themeMu       sync.Mutex
	themeShown    [2]string
	themeModeSel  *esphome.Select

	// callShown is the Call button on the clock as last drawn, and callees who the drawer's Call tab
	// listed: a tap acts on what was on the screen.
	callShown bool
	callees   []phone.Callee

	// favedKey is the track the star was last pressed for, so the star shows it was saved.
	favedKey string

	// showingPlaying and showingWord are what the last painted screen was: whether the now-playing
	// page was on it, and whether the footer was drawing the word for the music. The touch handler acts
	// on what is on the screen, rather than working the same thing out a second way and drifting from
	// it — which is how a tap out of an empty corner came to send a play/pause.
	showingPlaying     bool
	showingPaused      bool
	showingModernMusic bool
	showingWord        bool
	// showingLibraryWord is the Now Playing page's Library button as last drawn: its word, or empty
	// for none.
	showingLibraryWord string
	// showingQueue is the Queue button as last drawn.
	showingQueue bool
	// showingModes is the Shuffle and Repeat buttons as last drawn.
	showingModes home.PlayModes
	// showingNoStar is Now Playing drawn without its star (starless).
	showingNoStar bool
	// showingSpoken is an audiobook or a podcast episode on the page or the strip as last drawn, with
	// back and forward 30 seconds, and showingSpeed the speed button's word.
	showingSpoken bool
	showingSeek   bool
	showingSpeed  string

	// ringPreview shows the ringing page silently until then.
	ringPreview time.Time

	// demoUntil puts placeholders where the sheet shows the owner's details (name, network,
	// address, SSH key names), for screenshots that are going to be published.
	demoUntil time.Time

	// The video page (video.go): its controls up until videoUntil; videoOnScreen the last frame having
	// drawn it, for the touch handler; videoTried the last video it showed, whose failure it says.
	// videoPainting and videoOver are the frame loop's alone: frames to paint after this frame, with
	// that of the canvas over them, and vp the frames themselves (video_shared.go).
	videoUntil    time.Time
	videoOnScreen bool
	// videoLive is the video page painting its own frames over the canvas (video.go), so the update
	// dialog drawn on the canvas underneath it is not on the screen: updateShown asks this.
	videoLive       bool
	videoTried      uint64
	streamHeldID    uint64    // the add-on stream streamHeldSince is for (video.State.ID); under mu
	streamHeldSince time.Time // when that stream was first on the panel; under mu
	streamWaitID    uint64    // the video waiting after a seek (streamWaitLocked) and since when; under mu
	// handBack is the panel having gone back to the add-on (addon_panel.go): the frame loop drops
	// the video frame it kept, never to put it up over the add-on's own screen.
	handBack        atomic.Bool
	streamWaitSince time.Time
	videoPainting   bool
	videoOver       image.Rectangle
	vp              videoPainter
	vask            askLatch
	cask            askLatch // the cast question drawn (castScene), so a tap answers that one once it has settled
	pask            askLatch // the setup page's asking, drawn (pageAsk)
	portalAsk       askLatch // the sign-in page drawn (portal_page.go), so a tap answers the page on the screen
	videoLit        uint64   // the last video that lit the panel (frame)
	castAskLit      bool     // the question a phone is waiting behind has lit the panel (castLights)

	// notifyLit is the last notification that lit the panel (frame), once per notification like
	// videoLit. notifySeen is the notification the screen may show at night: the one that came up by
	// day, or that a touch released. A notification at night waits for the touch (mu).
	notifyLit  string
	notifySeen string
	// crit is the panel's light in a critical notification's (relight, under mu). critSeen is the ring
	// the frame last saw, and critWoke the critical notification that turned the panel on, to turn it
	// off again (frame's alone).
	crit     critLit
	critSeen time.Time
	critWoke string
}

var (
	once   sync.Once
	shared *Display
)

func Get() *Display {
	once.Do(func() { shared = build() })
	return shared
}

func build() *Display {
	d := &Display{
		light: &esphome.Light{
			Base:                esphome.Base{ObjectID: "screen", Name: "Screen", Icon: "mdi:monitor"},
			SupportedColorModes: []esphome.ColorMode{esphome.ColorModeBrightness},
		},
		auto: &esphome.Switch{
			Base: esphome.Base{
				ObjectID: "screen_auto_brightness",
				Name:     "Screen auto-brightness",
				Icon:     "mdi:brightness-auto",
				Category: esphome.CategoryConfig,
			},
		},
		poke:  make(chan struct{}, 1),
		shots: make(chan chan *image.RGBA, 4),
		view:  voice.State{Phase: "idle"},
	}
	d.light.OnCommand = d.command
	d.auto.OnCommand = func(on bool) { d.setAuto(on, true) }
	d.buildRoomLights()
	d.clock = clockSelect(d.wake)
	// First run's language step sets the clock too, on the screen or the setup page.
	firstrun.OnClock(func(on bool) { setClockFormat(d.clock, on, config.Get().Screen.NoAMPM); d.wake() })
	d.clockStyleSel = clockStyleSelect(d)
	d.addonFaceStart(component.NewOptions(d.clockStyleSel))
	d.idleScreenSel = idleScreenSelect(d)
	d.standinStart()
	d.fontSel, d.fontOpts = fontSelect(d)
	fonts.Changed.Listen(func(struct{}) { d.syncFonts(); d.wake() })
	d.textSizeSel = textSizeSelect(d)
	setup.SetScreen(&setup.ScreenChoices{Todo: true, Styles: clockStyleOptions(), Current: clockStyleIndex, Choose: d.setClockStyle,
		StyleList: clockStyleOptions, StyleNow: func() string { return clockStyleChosen().label },
		ChooseStyle:  func(l string) { d.setClockStyleNamed(l) },
		WeatherPages: weatherPageLabels, WeatherPageNow: weatherPageNow, ChooseWeatherPage: d.setWeatherPage,
		Skins: skinOptions(), SkinList: skinOptions, SkinNow: func() string { return skinChosen().label }, ChooseSkin: func(l string) {
			if setSkinNamed(d.skinSl, l) {
				d.wake()
			}
		},
		Fonts: fonts.Names, FontNow: fontIndex, ChooseFont: d.setFont,
		OwnFonts: ownFonts, AddFont: d.addOwnFont, RemoveFont: d.removeOwnFont, MaxFont: fonts.MaxOwnFile,
		Taps: clockTapOptions(), TapNow: clockTapIndex, ChooseTap: func(i int) { setClockTap(d.clockTap, i) }, Places: maxWorld,
		Swipe: func(on bool) { setStyleSwipe(d.styleSwipeSw, on) }, VolumeSwipe: func(on bool) { setVolumeSwipe(d.volumeSwipeSw, on) },
		SwipeFaces: swipeFaceOptions, SwipeRotationChanged: d.swipeRotationChanged,
		IgnoreRoomLights: d.setRoomLightsIgnored, GlowNow: d.glowSetting, SetGlow: func(v int) { d.setGlow(v, false) },
		ShowMicOffHere: func() bool { return muteLightSaysIt() }, ShowMicOff: func(on bool) { setMicOffPillSaved(d.micOffSw, on, d.wake) },
		Calendar: d.lookChoices(),
		Themes:   &setup.ThemeChoices{LightNow: lightThemeShown, Changed: d.themesChanged, Auto: hasLightSensor()}})
	d.camTime = cameraTimeSelect()
	cameraFitSel, cameraBandsSel, cameraShadeSel = cameraFitSelect(), cameraBandsSelect(), cameraShadeSelect()
	d.answerTime = answerTimeSelect()
	d.clockPos, d.dateCol, d.weatherPos, d.glanceSz, d.glanceMus = clockLayoutSelects(d.wake)
	d.turnStyle = turnStyleSelect(d.wake)
	d.addonTurnStart(component.NewOptions(d.turnStyle))
	d.timerStyle = timerStyleSelect(d.wake)
	d.skinSl = skinSelect(d.wake)
	d.addonSkinStart(component.NewOptions(d.skinSl))
	d.clockTap = clockTapSelect()
	d.callBtn = callButtonSwitch(d.wake)
	d.micOffSw = micOffPillSwitch(d.wake)
	d.saverBtn, d.saverHideBtn = screensaverButton(d), screensaverHideButton(d)
	d.callScreenSel = callScreenSelect(d.wake)
	d.styleSwipeSw = styleSwipeSwitch()
	d.volumeSwipeSw = volumeSwipeSwitch()
	d.nightTapSw = nightTapSwitch(d)
	d.nightInfoSw = nightInfoSwitch(d)
	d.nightAlarmSw = nightAlarmSwitch(d)
	d.weatherFx = weatherAnimationSwitch(d.wake)
	d.strip = stripSelect(d.wake)
	d.themeSel, d.lightThemeSel = themeSelect(false, d.wake), themeSelect(true, d.wake)
	d.themeModeSel = themeModeSelect(d.wake)
	d.nightHours = nightHoursSelect(d)
	d.nightStart, d.nightEnd = nightEndSelect(d, true), nightEndSelect(d, false)
	d.weekendStart, d.weekendEnd = weekendEndSelect(d, true), weekendEndSelect(d, false)
	d.nightStyle = nightStyleSelect(d)
	d.nightBrightness = nightBrightnessSelect(d)
	d.warmthSw = nightWarmthSwitch(d)
	d.liftSw = adaptiveBacklightSwitch(d)
	d.buildPopupEntities()
	d.buildLookEntities()
	d.atNight = atNightSelect(d)
	d.nightMode = nightModeSwitch(d)
	d.glowLevel = glowNumber(d)
	d.dimmestNum = dimmestNumber(d)
	d.videoLightNum = videoBrightnessNumber(d)
	d.idleDimSel = idleDimSelect(d)
	d.dimBtn, d.dimSensor = dimButton(d), dimmedSensor()
	d.lang = langSelect()
	voice.Changed.Listen(d.changed)
	voice.SetShownHere(func(heard string) bool { return home.Get().MatchCamera(heard) != "" })
	media.Get().OnVolume.Listen(d.volumeMoved)
	home.Get().FollowVolume.Listen(d.followedVolumeHeard)
	ambient.Get().Lux.Listen(d.lux)
	// PANEL PORTRAIT SEAM: on a Panel the renderer is changed for another when the tablet is turned and
	// between a band's page and a tall one, and what a finger does is kept apart from that change
	// (touchHeld, portrait_panel.go). On every other device touchHeld gives back the function it got.
	touch.Get().Gestures.Listen(touchHeld(d.gesture))
	d.startKinetic()
	touch.Get().Contacts.Listen(touchHeld(d.panelContact))
	touch.Get().Landed.Listen(touchHeld(d.fingerLanded))
	touch.Get().Down.Listen(touchHeld(d.fingerDown))
	touch.Get().Down.Listen(func(down bool) {
		if !down {
			d.clearCameraClose()
		}
	})
	d.listenPowerKey()
	mute.Get().LiftedByButton.Listen(func(struct{}) { muteLiftedNote() })
	go d.watchLink()
	// The network wanting a sign-in is said as soon as it is found, not at the next look.
	portal.Changed.Listen(func(struct{}) {
		d.link.look(time.Now())
		d.wake()
	})
	// An add-on starting or stopping room audio (mic1) updates the header pill at once.
	addonhost.MicListeningChanged.Listen(func(struct{}) { d.wake() })
	// A device with no address a while after boot gets the Wi-Fi page without being asked: a
	// fresh unit, or one carried to another house (noAddress: an IPv6-only network is an address). The page ends the splash (frame), which would
	// otherwise wait for Home Assistant forever on a device that cannot reach it.
	go func() {
		time.Sleep(noAddressWait)
		if wifi.Available() && noAddress(wifi.Current(context.Background())) {
			d.mu.Lock()
			open := d.wifiOpen
			d.mu.Unlock()
			if !open {
				slog.Info("wifi: no address after boot, opening setup")
				d.openWifi()
			}
		}
	}()
	hastate.Get().Changed.Listen(func(u hastate.Update) {
		// The first value is the station that played last, sent when Home Assistant connects after
		// a start; only a change means a station is starting.
		if u.First || u.Attribute != "" || u.Entity == "" || u.Entity != config.Get().Home.Radio.Now {
			return
		}
		if u.Value == "" || u.Value == "unknown" || u.Value == "unavailable" {
			return
		}
		d.mu.Lock()
		d.radioCue = time.Now()
		d.mu.Unlock()
		d.wake()
	})
	media.Get().OnStop.Listen(func(struct{}) {
		if !home.Get().StationClaiming() {
			d.mu.Lock()
			d.radioCue, d.radioTapped = time.Time{}, time.Time{}
			d.mu.Unlock()
		}
		d.wake()
	})
	btaudio.Get().Changed.Listen(func(btaudio.State) { d.wake() })
	phone.Get().Changed.Listen(func(phone.State) { d.alarmWakeCheck(); d.wake() })
	doorbell.Get().Changed.Listen(func(struct{}) { d.wake() })
	camstream.Get().Changed.Listen(func(struct{}) {
		d.relight(true) // a dark panel keeps a little light while the camera is watched (watchedLight)
		d.wake()
	})
	babymon.Get().Changed.Listen(func(struct{}) {
		d.relight(true) // and while the room is listened to: the mark that says so has to be seen
		d.wake()
	})
	security.Get().Changed.Listen(func(struct{}) { d.wake() })
	talkback.Get().Changed.Listen(func(struct{}) { d.wake() })
	alarm.Get().Changed.Listen(func(struct{}) { d.wake() })
	remind.Get().Changed.Listen(func(struct{}) { d.wake() })
	announce.Get().PopupDismissed.Listen(func(m announce.Message) { d.popupDismissedElsewhere(m.ID, time.Now()) })
	notify.Get().Changed.Listen(func(struct{}) { d.wake() })
	notify.SetNight(nightNow)
	timer.Get().Changed.Listen(func(struct{}) { d.wake() })
	onMissed(d.wake)
	home.Get().Changed.Listen(func(struct{}) { d.wake() })
	d.watchRoom()
	dashboard.Get().Changed.Listen(func(struct{}) { d.wake() })
	cast.Get().Changed.Listen(func(struct{}) { d.wake() })
	tessera.Changed.Listen(func(struct{}) { d.alarmWakeCheck(); d.wake() })
	if !testing.Testing() {
		loadAlarmGuard(alarmGuardFile(), time.Now()) // the keypad's back-off from before a restart
	}
	tessCams.mu.Lock()
	tessCams.wake = d.wake
	tessCams.mu.Unlock()
	tessCovers.mu.Lock()
	tessCovers.wake = d.wake
	tessCovers.mu.Unlock()
	dashboard.Get().Asked.Listen(d.dashboardAsked)
	deck.Get().Changed.Listen(d.deckChanged)
	video.Get().Changed.Listen(func(struct{}) { d.wake() })
	houseword.Get().Changed.Listen(func(struct{}) { d.wake() })
	assistant.SetScreen(d.showPage)
	return d
}

func (d *Display) Name() string { return "screen" }

// styleCycleEligible reports whether a frame on a Show, Skylight or Panel is an unobstructed,
// daytime plain clock (or add-on home face) where auto-cycle may advance. It pauses during turns,
// sheets, alarm/timer rings, Now Playing, dimmed night light, or any overlay.
func styleCycleEligible(s *scene, boring, answerUp bool) bool {
	return boring &&
		!s.redClock && !s.nightDim &&
		s.sunrise == 0 && s.slideshowScreensaver == nil &&
		s.call.Phase == phone.Idle &&
		s.cue == "" && !s.turnOver && !answerUp &&
		!s.showDrawer && !s.appsPop &&
		!s.setupAsking && !s.pin.open &&
		!s.showNotification && !s.showReminder && s.popup == nil &&
		!s.showAnnouncement && !s.announceRecording &&
		s.addonCard == nil && s.photoHide == nil &&
		!s.updateActive && s.portal == nil && s.camtest == nil && s.qrscan == nil &&
		!s.showVolume && !s.volSlider.open && !s.showVideoAsk && !s.showCastAsk &&
		s.dashColor == nil && s.dashMedia == nil && s.dashClimate == nil &&
		s.dashFan == nil && s.dashAlarm == nil && s.dashLibrary == nil
}

// turnShown is whether the turn's picture is the page: nothing drawn before it in render.draw has the
// screen. Only then does it need its fast frames.
func turnShown(s scene) bool {
	return s.eq != nil && !s.callPageUp() && !s.ring.any() && !s.setupAsking && !s.bt.Pairing &&
		!s.showWifi && !s.showSheet && !s.showCamera && !s.showAlert && !s.showCalendar && !s.showRadar &&
		!s.showWeather && !s.showDash && !s.showDeck
}

// turnStyleSel is the Turn screen setting in Home Assistant.
func (d *Display) turnStyleSel() *esphome.Select { return d.turnStyle }

// timerStyleSel is the Timers setting in Home Assistant.
func (d *Display) timerStyleSel() *esphome.Select { return d.timerStyle }

// skinSel is the Screen skin setting in Home Assistant.
func (d *Display) skinSel() *esphome.Select { return d.skinSl }

// clockTapped is a tap on the clock itself, or beside the blocks of an add-on's home face: a voice turn,
// unless the Tap on the clock setting says the dashboard, the deck, a panel's apps, or nothing. A turn
// under way (idle false) still takes the tap either way, as the way to stop or answer it, and with no
// dashboard set up a tap meant for one starts a turn rather than doing nothing.
func (d *Display) clockTapped(idle bool) {
	if idle {
		switch config.Get().Screen.ClockTap {
		case "nothing":
			return
		case "dashboard":
			if d.openDashboard() {
				slog.Info("screen: dashboard by a tap on the clock")
				return
			}
		case "deck":
			if d.openDeck() {
				return
			}
		case "apps":
			if d.openTabletApps() {
				return
			}
		}
		// A screen without microphones has no voice turn to start: Assist there is the
		// dashboard when one is set up, and otherwise nothing.
		if !hasMicrophone() {
			d.openDashboard()
			return
		}
	}
	tapStartsTurn()
}

// faceTapped is a tap beside the blocks of an add-on's home face. The top band is the settings sheet's,
// as on the clock: a short swipe down that never made a notch arrives as a tap there.
func (d *Display) faceTapped(g touch.Gesture) {
	if g.Y < topEdge {
		return
	}
	d.mu.Lock()
	idle := d.pageIdleLocked()
	d.mu.Unlock()
	d.clockTapped(idle)
}

// clockTapSel is the Tap on the clock setting in Home Assistant.
func (d *Display) clockTapSel() *esphome.Select { return d.clockTap }

func (d *Display) Entities() []esphome.Entity {
	ents := append([]esphome.Entity{d.light, d.power, d.roomSw, d.auto, d.clock, d.clockStyleSel, d.clockPos, d.dateCol, d.weatherPos, d.glanceSz, d.glanceMus, d.camTime, cameraFitSel, cameraBandsSel, cameraShadeSel, d.answerTime, d.turnStyle, d.timerStyle, d.skinSl, d.callBtn, d.saverBtn, d.saverHideBtn, d.callScreenSel, d.weatherFx, d.warmthSw, d.lang, d.strip, d.themeSel, d.lightThemeSel, d.themeModeSel, d.nightHours, d.nightStart, d.nightEnd, d.weekendStart, d.weekendEnd, d.nightMode, d.atNight, d.nightStyle, d.nightBrightness, d.glowLevel, d.dimmestNum, d.videoLightNum, d.idleDimSel, d.dimBtn, d.dimSensor,
		d.pop.on, d.pop.lead, d.pop.chime, d.pop.allDay, d.pop.shown, d.pop.popping, d.clockTap, d.styleSwipeSw, d.volumeSwipeSw, d.nightTapSw, d.nightInfoSw, d.fontSel, d.textSizeSel}, d.lookEnts...)
	if !screen.CanTint {
		// Night warmth tints the frame on its way to the panel, which a tablet's screen does not take.
		ents = slices.DeleteFunc(ents, func(e esphome.Entity) bool { return e == esphome.Entity(d.warmthSw) })
	}
	if liftOffered() {
		ents = append(ents, d.liftSw)
	}
	if muteLightSaysIt() {
		ents = append(ents, d.micOffSw)
	}
	if nightAlarmHere() {
		ents = append(ents, d.nightAlarmSw)
	}
	if len(offeredScreens()) > 0 {
		ents = append(ents, d.idleScreenSel)
	}
	if weatherPageOffered() {
		ents = append(ents, d.weatherPageSel)
	}
	return ents
}

// Restore lights the panel the way it was left. Before the framebuffer is opened: the backlight is
// its own device.
func (d *Display) Restore(c config.Config) {
	setClockFormat(d.clock, c.Screen.Clock24, c.Screen.NoAMPM)
	setScreenLang(d.lang, c.Screen.Language)
	d.roomSw.Set(c.Screen.IgnoreRoomLights)
	d.describeScreen()
	d.clockStyleSel.Set(clockStyleChosen().label)
	d.idleScreenSel.Set(idleScreenOptions()[idleScreenIndex()])
	d.restoreFonts()
	d.textSizeSel.Set(textSizeOptions()[textSizeIndex()])
	d.camTime.Set(cameraTimes[cameraTimeIndex()].label)
	cameraFitSel.Set(cameraFits[cameraFitIndex()].label)
	cameraBandsSel.Set(cameraBandStyles[cameraBandsIndex()].label)
	cameraShadeSel.Set(cameraShades[cameraShadeIndex()].label)
	d.answerTime.Set(answerTimes[answerTimeIndex()].label)
	d.idleDimSel.Set(idleDims[idleDimIndex()].label)
	d.dimSensor.Set(false)
	d.clockPos.Set(clockPositions[clockPositionIndex()].label)
	d.dateCol.Set(dateColors[dateColorIndex()].label)
	d.weatherPos.Set(weatherPositions[weatherPositionIndex()].label)
	d.glanceSz.Set(glanceSizes[glanceSizeIndex()].label)
	d.glanceMus.Set(glanceMusic[glanceMusicIndex()].label)
	d.turnStyle.Set(currentTurnStyle().label)
	d.timerStyle.Set(timerStyles[timerStyleIndex()].label)
	d.skinSl.Set(skinChosen().label)
	d.clockTap.Set(clockTapChoices()[clockTapIndex()].label)
	setCallButton(d.callBtn, c.Screen.CallButton)
	setMicOffPill(d.micOffSw, !c.Screen.NoMicOffPill)
	showCallScreen(d.callScreenSel, callScreenIndex())
	d.styleSwipeSw.Set(!c.Screen.NoStyleSwipe)
	d.volumeSwipeSw.Set(!c.Screen.NoVolumeSwipe)
	d.nightTapSw.Set(c.Screen.NightTapLifts)
	d.nightInfoSw.Set(c.Screen.NightInfo)
	d.nightAlarmSw.Set(!c.Screen.NoNightAlarm)
	setWeatherAnimation(d.weatherFx, !c.Screen.WeatherStill)
	d.strip.Set(stripOptions[stripIndex()])
	d.themeModeSel.Set(themeModesHere()[themeModeIndex()].label)
	// Set now, not at the first lit frame: a Show that starts dark would show them unknown until then,
	// and settings sharing would take that first change for one made here.
	d.syncThemeSelects()
	d.nightHoursChanged()
	d.atNight.Set(atNightOptions[atNightIndex()])
	d.nightStyle.Set(nightStyleOptions[nightStyleIndex()])
	d.nightBrightness.Set(nightBrightnessOptions[nightBrightnessLevel(c.Screen.NightClockBrightness)-1])
	d.warmthSw.Set(c.Screen.NightWarm)
	d.liftSw.Set(c.Screen.AdaptiveBacklight)
	d.popupSettingsChanged()
	d.lookChanged()
	d.glowLevel.Set(float32(d.glowSetting()))
	d.dimmestNum.Set(float32(dimmestSetting()))
	d.videoLightNum.Set(float32(c.Screen.VideoBrightness))
	d.restoreLightOff(c.Alarms.HeldDark, time.Now())
	d.setAuto(c.Screen.Auto, false)
	d.apply(c.Screen.On, c.Screen.Brightness, false)
}

// command is Home Assistant changing the light. Without a brightness, on or off, the last one stays.
func (d *Display) command(s esphome.LightState) {
	pct := int(math.Round(float64(s.Brightness) * 100))
	if s.Brightness == 0 {
		pct = int(math.Round(float64(d.light.Get().Brightness) * 100))
		if pct == 0 {
			pct = config.DefaultScreenBrightness
		}
	}
	d.apply(s.On, pct, true)
}

// apply sets the light's state: the ceiling, and whether the panel is lit at all.
func (d *Display) apply(on bool, pct int, save bool) {
	presence.Hush()             // the screen's own light is about to change; the camera is not to take it for somebody
	pct = min(max(pct, 1), 100) // not 0, which reads as no brightness set (ceilingOrDefault)
	d.mu.Lock()
	d.on, d.ceiling = on, pct
	d.usedAt = time.Now() // turned on or its brightness set: in use, for Dim after idle
	// Somebody chose this, so the night no longer owns the screen: without this, a screen switched off
	// during the night was switched back on when the night ended.
	if save {
		d.nightDark = false
	}
	d.mu.Unlock()
	if !on {
		d.alarmSleep() // the screen is going to sleep: an alarm code half typed goes with it
	}
	if save && !on {
		d.turnedOff(time.Now())
	}
	d.relightNow()

	if d.light != nil {
		d.light.Set(esphome.LightState{On: on, Brightness: float32(pct) / 100, ColorMode: esphome.ColorModeBrightness})
	}
	if d.power != nil {
		d.power.Set(on)
	}
	d.wake()

	if save {
		if err := config.Set().Screen().On(on); err != nil {
			slog.Error("saving the screen state failed", "err", err)
		}
		if err := config.Set().Screen().Brightness(pct); err != nil {
			slog.Error("saving the screen brightness failed", "err", err)
		}
	}
	slog.Info("screen", "on", on, "brightness", pct)
}

func (d *Display) setAuto(on bool, save bool) {
	d.mu.Lock()
	d.autoOn = on
	d.mu.Unlock()
	d.auto.Set(on)
	d.relightNow()
	if save {
		if err := config.Set().Screen().Auto(on); err != nil {
			slog.Error("saving the auto-brightness setting failed", "err", err)
		}
		slog.Info("screen auto-brightness", "on", on)
	}
}

// relight works out the backlight from the ceiling, the room and whether the panel is on, and
// applies it. jump skips the smoothing, for a change that should land at once (undimming, lifting
// the night light, a ramp step), while keeping any active dimLux hold.
func (d *Display) relight(jump bool) {
	d.relightMode(jump, false)
}

// relightNow is relight with jump and a reset dimLux hold, for a setting change that should show
// itself whole against the room as it is right now rather than waiting out dimHold.
func (d *Display) relightNow() {
	d.relightMode(true, true)
}

func (d *Display) relightMode(jump, resetHold bool) {
	if d.videoLightChanged() {
		jump = true // a video's light comes on and goes back at once, whoever relights first
	}
	if jump {
		presence.Hush() // a sudden change of the screen's light, not somebody
	}
	// One at a time from working out the level to writing it: the settle ticker, a reading and a
	// setting changed on the screen all relight, and a level worked out first must not land last.
	d.lightMu.Lock()
	defer d.lightMu.Unlock()
	d.mu.Lock()
	target := 0.0
	raise := videoRaises()
	d.videoRaised = d.on && raise
	if resetHold || !d.on {
		// A setting change is shown whole against the room as it is, and a screen coming on starts
		// fresh. Other jumps (like undimming after idle) keep the hold so a hand reaching for the
		// screen does not shade the sensor and bring the panel back at the dark-room level.
		d.dimLux = luxHold{}
	}
	if d.on {
		lux, haveLux := roomLux()
		if haveLux {
			lux = d.dimLux.lux(lux, time.Now())
		}
		target = dayBacklight(d.ceiling, d.autoOn && haveLux, lux, dimmest())
		if d.idleDimmed {
			target = idleDimLevel(target, d.ceiling)
		}
		if nightNow(time.Now()) && time.Now().Before(d.glowUntil) {
			// A step of the night light's brightness in the settings sheet shows itself on the backlight
			// for glowPreview, then relight puts the sheet's own light back (#840).
			target = float64(d.glowBacklight())
		} else if d.nightGlow {
			// The night light turns the screen down, never up: a dark room can already have auto-brightness
			// under it (#335).
			target = math.Min(target, float64(d.glowBacklight())) // relight holds mu
		} else if (phone.Get().Busy() || video.Get().State().Active() || d.askedUp(time.Now())) && nightNow(time.Now()) {
			target = math.Min(target, screen.BacklightMax/2) // a call at night: enough to see who it is
		}
		if !time.Now().Before(d.glowUntil) {
			target = videoLight(target, raise, config.Get().Screen.VideoBrightness)
		}
	}
	// The light before an alarm takes the backlight over while it runs: it starts under anything the
	// room would otherwise ask for and ends at the screen's own brightness.
	if p := d.wakeLight(time.Now()); p > 0 && d.on {
		target = float64(d.ceiling) * screen.BacklightMax / 100 * sunriseLevel(p)
	}
	// A critical notification takes the backlight over while it rings, night and auto-brightness or
	// not: it is meant to be seen across a dark room (notify_buttons.go).
	if d.on {
		l, ringing := notify.Get().CriticalLight()
		target = d.crit.target(l, ringing, d.level, target, time.Now(), func(pct int) float64 {
			return float64(pct) * screen.BacklightMax / 100
		})
	}
	target = watchedLight(target, d.on, watched(), float64(glowSteps[0]))
	if jump || d.level == 0 {
		d.level = target
	} else {
		d.level += (target - d.level) * autoSmooth
	}
	// Close enough is the target itself: smoothing alone would stop up to half a step short, which
	// rounds a step under it (25% at the default dimmest settled on 7, not 8).
	if math.Abs(target-d.level) < 0.5 {
		d.level, d.settled = target, true
	} else {
		d.settled = false
	}
	level := int(math.Round(d.level))
	d.mu.Unlock()
	// A long press is the way up from the night light (gesture), and on the drawn dashboard what opens
	// a light's colors; this screen reports no holds otherwise. Every change to the night light comes
	// through here, and the dashboard's own change (dashScene) sets it too.
	d.applyHolds()

	if err := screen.SetBacklight(level); err != nil {
		slog.Warn("setting the backlight failed", "err", err)
	}
}

// dayBacklight is the backlight for a screen that is on, out of screen.BacklightMax: the Brightness
// setting (ceiling, in percent), scaled to the room when auto-brightness has a reading, never under
// the floor.
func dayBacklight(ceiling int, auto bool, lux, dark float64) float64 {
	target := float64(ceiling) * screen.BacklightMax / 100
	if auto {
		target *= allowed(lux, dark)
	}
	return math.Max(target, floor)
}

// allowed is the fraction of the ceiling a room this bright gets, dark the fraction a dark room gets.
// The curve starts at darkLux: these sensors read a dark room as 0, 1 or 2 depending on the unit, and a
// curve from 0 put a room at 1 lux a tenth of the ceiling above a room at 0, which is where a dark
// bedroom's panel stayed too bright (#78). Starting at 2 also keeps a reading that wavers between 1
// and 2 from stepping the panel up and down.
func allowed(lux, dark float64) float64 {
	f := dark + (1-dark)*math.Log10(math.Max(lux, darkLux)/darkLux)/math.Log10(brightLux/darkLux)
	return math.Min(math.Max(f, dark), 1)
}

// dimmest is the fraction of the ceiling auto-brightness allows a dark room.
func dimmest() float64 {
	return float64(dimmestSetting()) / 100
}

// dimmestSetting is the Dimmest setting in percent: the one set, kept in range however it got into
// the file, or the default.
func dimmestSetting() int {
	if v := config.Get().Screen.AutoDimmest; v > 0 {
		return min(v, 50)
	}
	return defaultDimmest
}

// dimmestSteps are the Dimmest row's steps on the screen: fine at the bottom, where a percent is the
// difference in a dark room.
var dimmestSteps = [...]int{1, 2, 3, 4, 5, 6, 8, 10, 12, 15, 20, 25, 30, 40, 50}

// stepDimmest moves the Dimmest setting one step on the screen and shows it at once.
func (d *Display) stepDimmest(by int) {
	d.setDimmest(nextDimmest(dimmestSetting(), by))
}

// nextDimmest is the step by steps from cur, which Home Assistant may have set between two steps.
func nextDimmest(cur, by int) int { return nextStep(dimmestSteps[:], cur, by) }

// setDimmest saves the Dimmest setting, tells Home Assistant and relights at once, so it can be set
// while looking at the screen in the dark.
func (d *Display) setDimmest(pct int) {
	if err := config.Set().Screen().AutoDimmest(pct); err != nil {
		slog.Error("saving auto-brightness dimmest failed", "err", err)
		return
	}
	if d.dimmestNum != nil {
		d.dimmestNum.Set(float32(dimmestSetting()))
	}
	slog.Info("auto-brightness dimmest", "percent", dimmestSetting())
	d.relightNow()
}

func dimmestNumber(d *Display) *esphome.Number {
	n := &esphome.Number{
		Base: esphome.Base{
			ObjectID: "screen_auto_brightness_dimmest",
			Name:     "Auto-brightness dimmest",
			Icon:     "mdi:brightness-4",
			Category: esphome.CategoryConfig,
		},
		Min: 1, Max: 50, Step: 1, Unit: "%",
		Mode: esphome.NumberBox,
	}
	// Rounded, and at least 1: a value under 1 would otherwise be 0, which means the default.
	n.OnCommand = func(v float32) { d.setDimmest(max(int(math.Round(float64(v))), 1)) }
	return n
}

// lux is a reading from the room, on the sensor's goroutine. Readings come only when the light
// changes, so this takes the first step and settle the rest.
func (d *Display) lux(float64) {
	d.mu.Lock()
	auto, on := d.autoOn, d.on
	d.mu.Unlock()
	if auto && on {
		d.relight(false)
	}
}

// changed is the conversation moving on. It runs on the conversation's goroutine, so it only
// records and wakes the loop.
func (d *Display) changed(s voice.State) {
	goHome := false
	var standin standinUI
	standinClosed := ""
	d.mu.Lock()
	now := time.Now()
	wasIdle := d.view.Phase == "" || d.view.Phase == "idle"
	newHeard := s.Heard != "" && s.Heard != d.view.Heard
	newTurn := s.Phase == "listening" && d.view.Phase != "listening"
	if newTurn || (wasIdle && s.Phase != "" && s.Phase != "idle") {
		d.turnBegan = now
		// An add-on page put up in answer to a turn stays under the turns that follow straight on from
		// it (a follow-up question, opened as the answer ends); a turn begun later, from a quiet
		// screen, is a new request, and the page waits behind it again, so its taps stop or answer the
		// turn rather than reaching a page drawn under it.
		if wasIdle && d.addon.voiced && now.Sub(d.viewAt) > voicedFollowUp {
			d.addon.voiced = false
		}
		// An answer's page has no room for a new request: that turn takes the screen as usual, and the
		// page waits behind it unless it is opened again.
		if newTurn && d.addon.answer {
			d.addon.voiced = false
		}
	}
	if newTurn || s.Failed != "" {
		// A request that failed is said whatever was put away before it: it is a new thing to say.
		d.quiet = false
	}
	if s.Phase != "idle" || d.view.Reply != s.Reply {
		d.reviewPage = 0
	}
	d.view = s
	if s.Longer != "" {
		d.addon.touched = now // talked to is used: its page does not go for want of a touch
	}
	d.viewAt = now
	// A question about the weather brings the forecast page up once the answer is done, for a
	// while, and then the screen goes back to whatever it was showing.
	// Not when the device answers directly: its assistant knows where a question was about and puts
	// the page up itself (showPage), and a forecast for another town is not this one's.
	if newHeard && aboutWeather(s.Heard) && !config.Get().Brain.Direct() {
		d.weatherArmed = true
		d.radar = aboutRadar(s.Heard)
	}
	// "Show the front door": the camera goes up at once, while the assistant answers. Once per
	// sentence: the state repeats the transcript on every phase change.
	if newHeard {
		if entity := home.Get().MatchCamera(s.Heard); entity != "" {
			d.quiet = true
			go home.Get().ShowCamera(entity, cameraVoiceShow)
		}
		// "Go home": whatever page is up comes down, back to the clock, and music stops rather than
		// holding the now-playing page.
		if aboutGoingHome(s.Heard) {
			d.weatherArmed, d.weatherUntil = false, time.Time{}
			standin, standinClosed = d.standinDropLocked() // an add-on's page in the forecast's place too
			d.calUntil, d.calDetail = time.Time{}, nil
			d.closeAlert()
			d.sheet, d.quiet = false, true
			d.dash, d.deckUp = false, false
			d.customs.up, d.customs.awayUntil = "", time.Time{} // home is the idle screen, when there is one
			go home.Get().HideCamera()
			go d.endMusic()
			goHome = true
			slog.Info("screen: home by voice")
		}
	}
	if s.Phase == "idle" && d.weatherArmed {
		d.weatherArmed = false
		// An add-on chosen for the weather page (addon_standin.go) puts its page up instead, and the
		// forecast comes up only if it does not.
		if !d.standinWeatherLocked(standinWhyQuestion, d.radar, d.showWeatherAnsweredLocked) {
			d.weatherUntil = time.Now().Add(weatherShow)
		}
	}
	d.mu.Unlock()
	d.standinDropped(standin, standinClosed)
	if goHome {
		dashboard.Get().ClearOverride()
	}
	if newTurn {
		resetAddonTurnPhase()
	}
	d.wake()
}

// showPage is the voice assistant putting a page up (feature/assistant): the forecast or the rain map
// once the answer has been said, as a question about the weather does, or the calendar now.
func (d *Display) showPage(page string) bool {
	switch page {
	case "weather", "radar":
		d.mu.Lock()
		d.weatherArmed, d.radar = true, page == "radar"
		d.mu.Unlock()
		d.wake()
		return true
	case "calendar":
		return d.OpenCalendar()
	}
	if _, ok := customByID(page); ok {
		return d.openCustom(page)
	}
	return false
}

// volumeMoved is the level changing on purpose; the screen shows it for a moment.
func (d *Display) volumeMoved(step int) {
	d.mu.Lock()
	d.volume, d.volAt, d.volFollowed = step, time.Now(), false
	d.mu.Unlock()
	d.wake()
}

// toggleTalk and toggleSound are what the camera page's Talk and sound controls do; variables only so
// that a test can see a tap reach them.
var (
	toggleTalk  = func(entity string) { talkback.Get().Toggle(entity) }
	toggleSound = func() { home.Get().ToggleCameraSound() }
)

// camSameFinger is how long after a vertical notch that closed the camera page another notch from the
// same starting point is still that finger's; matches calSameFinger.
const camSameFinger = 1500 * time.Millisecond

// camFingerDown is whether a finger is on the panel, which is when a vertical swipe's further notches
// arrive; a variable for the tests, which have no touchscreen.
var camFingerDown = func() bool { return touch.Get().Touched() }

// clearCameraClose forgets a vertical swipe that closed the camera page once its finger lifts.
func (d *Display) clearCameraClose() {
	d.mu.Lock()
	d.camClosedAt = time.Time{}
	d.mu.Unlock()
}

// swallowCameraClose reports whether g is a further vertical notch from the swipe that just closed
// the camera page (#930), and should be ignored rather than reaching the page underneath (the volume,
// the settings sheet, the deck or a scrollable page).
func (d *Display) swallowCameraClose(g touch.Gesture, now time.Time) bool {
	if g.Kind != touch.SwipeUp && g.Kind != touch.SwipeDown {
		d.clearCameraClose()
		return false
	}
	from := image.Pt(g.X, g.Y)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.camClosedAt.IsZero() {
		return false
	}
	if camFingerDown() && from == d.camClosedFrom && now.Sub(d.camClosedAt) < camSameFinger {
		d.camClosedAt = now
		return true
	}
	d.camClosedAt = time.Time{}
	return false
}

// cameraGesture is a finger on the camera page for view v (#930): taps reach the page's buttons, Talk
// and Mute before closing it (cameraTap); a sideways swipe in the full camera view steps to the next
// or previous camera in the Camera list order, leaving a captioned notification view and the grid
// alone (canStepCamera); and a swipe up or down closes the view the same way a tap does. It reports
// whether the gesture was handled, so on the night light a long press still falls through to lift it.
func (d *Display) cameraGesture(g touch.Gesture, v home.CameraView, now time.Time) bool {
	switch g.Kind {
	case touch.Tap:
		d.cameraTap(g, v)
		return true
	case touch.SwipeLeft:
		if canStepCamera(v) {
			go stepCameraView(v, +1)
		}
		return true
	case touch.SwipeRight:
		if canStepCamera(v) {
			go stepCameraView(v, -1)
		}
		return true
	case touch.SwipeUp, touch.SwipeDown:
		// A vertical swipe keeps reporting notches from the same starting point until the finger
		// lifts (touch.Screen.moved); remember it so the remaining notches do not change the volume
		// or open the settings or deck once the view is gone.
		d.mu.Lock()
		d.camClosedFrom, d.camClosedAt = image.Pt(g.X, g.Y), now
		d.mu.Unlock()
		// Off the touch goroutine, as in cameraTap: closing a notification's picture ends in a
		// network write.
		go closeCamera(v)
		return true
	}
	return false
}

// cameraTap is a tap on the camera page for view v: it takes the view down, unless it lands on the
// sound's control — that silences what the camera is saying and leaves the view up, which is the whole
// use of it at a doorbell — or on Talk, which starts or ends talking through the camera, or on one of
// the view's action buttons, which arms it or, armed, runs it. By day and on the night light all come
// here, so a hand reaching for Talk in the dark does not lose the view.
func (d *Display) cameraTap(g touch.Gesture, v home.CameraView) {
	if len(v.Grid) > 0 {
		// The grid: a camera tapped goes up on its own, live where it can be; the strips close it.
		if i := d.gridCellAt(image.Pt(g.X, g.Y), len(v.Grid)); i >= 0 {
			go showCameraAlone(v.Grid[i].Entity)
		} else {
			go closeCamera(v)
		}
		return
	}
	if i := d.cameraButtonAt(image.Pt(g.X, g.Y)); i >= 0 {
		d.camButtons.tap(v.Entity, i, cameraButtonsFor(v), time.Now())
		d.wake()
	} else if d.r != nil && d.r.cameraTalkTapped(image.Pt(g.X, g.Y)) {
		go toggleTalk(v.Entity)
	} else if d.r != nil && d.r.cameraSoundTapped(image.Pt(g.X, g.Y)) {
		// Silence it, or ask for it again: the control is a toggle, and the view stays either way. Inline,
		// as it always was: it only changes the player's own state, and two quick taps stay in order.
		toggleSound()
	} else {
		// Off the touch goroutine: closing a notification's picture ends in a network write.
		go closeCamera(v)
	}
}

// cameraButtonAt is which of the camera page's action buttons, as last drawn, p is on, or -1.
func (d *Display) cameraButtonAt(p image.Point) int {
	if d.r == nil {
		return -1
	}
	return d.r.cameraButtonTapped(p)
}

// liftNightLight brings the screen back from the night light as by day, until the room has been quiet
// for nightIdle and the night takes it down again (night).
func (d *Display) liftNightLight(by string) {
	d.mu.Lock()
	d.nightGlow = false
	d.mu.Unlock()
	slog.Info("screen: night light lifted by " + by)
	d.relight(true)
	d.wake()
}

// gesture is a finger on the panel. A dark screen only lights up; otherwise a tap is the action
// button and a vertical swipe the volume.
func (d *Display) gesture(g touch.Gesture) {
	if d.panelActive() {
		// The video page's controls over an add-on's hardware video take its fingers, when the add-on
		// carries them out (video.State.Controls); panelContact leaves those taps alone.
		if d.streamControlsUp() {
			d.videoGesture(g)
		}
		return
	}
	now := time.Now()
	// A ring or a call is never behind the update dialog: it is not drawn over them, and a tap has to
	// be able to stop the ring or work the call. So they are looked for before the dialog takes a tap.
	ringingOrCall := d.ringing(now).any() || phone.Get().State().Phase != phone.Idle
	d.mu.Lock()
	updateVisible := d.updateShown(now)
	on := d.on
	d.touchedAt = now
	if updateVisible && on && !ringingOrCall {
		// The dialog is not modal: a tap puts it away and the install carries on. A swipe or a hold
		// does nothing rather than reaching the page behind it. A screen that is off still falls
		// through to light up: there is no dialog drawn on it to dismiss.
		dismiss := g.Kind == touch.Tap
		if dismiss {
			d.updateDismissed = true
		}
		d.mu.Unlock()
		slog.Info("touch", "gesture", g.String(), "update dismissed", dismiss)
		if dismiss {
			d.wake()
		}
		return
	}
	d.mu.Unlock()
	if g.Kind != touch.Drag {
		// Not each step of a finger dragging the map or a dashboard: those come many a second.
		slog.Info("touch", "gesture", g.String())
	}
	// A finger that swipes or drags is not pressing what it came down on (press.go).
	switch g.Kind {
	case touch.SwipeUp, touch.SwipeDown, touch.SwipeLeft, touch.SwipeRight:
		if d.pressClear() {
			d.wake()
		}
	case touch.Drag:
		d.pressMoved(g.X, g.Y)
	}
	// A notification that came up at night waits for a touch (releaseNotice), but not for one that
	// stops a ring: that one is for the alarm. The touch that releases it only releases: whoever
	// touched the screen has not seen the card yet, so it is not a tap on anything.
	held := d.noticeHeld()

	if !on {
		if g.Kind == touch.Tap && d.ringing(time.Now()).any() {
			// A ring on a panel the night left dark: the tap stops it, and the panel stays dark.
			d.stopRing()
			return
		}
		d.releaseNotice()
		if g.Kind == touch.Tap {
			d.apply(true, d.ceilingOrDefault(), true)
			if held {
				return // the touch only releases the notification: it is what the screen lights up to
			}
			if nightNow(time.Now()) && nightTapOpensDashboard() && !addonHoldingNow() && !d.overNight() {
				d.openNightDashboard() // a light to turn on in the night, say: as a tap on the clock would
			}
		}
		return
	}
	// A night light stays a night light when it is touched: bright light is the last thing somebody
	// asleep or just waking wants, and a hand in the dark is more likely a knock than a request. A long
	// press is the way to the full screen, as the first touch used to be; nothing else on a night
	// light does anything, since nobody can see what they are pressing on a screen this dim.
	if d.longerTap(g) {
		return
	}
	if g.Kind == touch.Tap && d.kinCaughtTap() {
		return // the finger caught a thrown list: that is all it did
	}
	holding := addonHoldingNow()
	d.mu.Lock()
	_, _, _, asking := video.Get().Asking()
	if holding {
		asking = false
	}
	// Not on the video page either: its controls work at night as by day (the night light's rule is
	// the clock's, a hand in the dark more likely a knock than a request).
	// Nor on a phone waiting to be accepted: the night light is lit for the question (castLights), and a
	// tap on Accept is the answer, not a request to lift the night light.
	glowing := d.nightGlow && !d.wifiOpen && !asksAtDevice() && !asking && !d.videoOnScreen && (holding || cast.Get().Asking() == "")
	// A dashboard a tap on the night light opened is used as by day, at the night light's level. Only
	// that one: a dashboard left up from the day, or put up by Home Assistant, stays under the night.
	// And only while it is what is drawn: the settings or the drawer opened from it are not shown over
	// the night clock, so a tap on what looks like the clock must not reach them either.
	dashAtNight := glowing && !holding && d.dash && d.dashNight && d.dashShowing
	// So is a page Home Assistant asked for at night (askedAtNight): the forecast's Radar button and a
	// tap to put it away, at the night light's level. Only its taps: a swipe still opens nothing over
	// the night and a long press still lifts the night light. The calendar takes every finger, as by
	// day (calendarUp, which this holds mu for).
	calUp := time.Now().Before(d.calUntil) && d.pageIdleLocked()
	askedAtNight := glowing && !holding && d.askedUp(time.Now()) && (g.Kind == touch.Tap || calUp)
	d.mu.Unlock()
	if glowing && !dashAtNight && !askedAtNight {
		if g.Kind == touch.Tap {
			if st := d.ringing(time.Now()); st.any() {
				// An alarm or a timer rings over the night light, and the ringing page is drawn there with
				// its buttons (nightRingingPage): a tap is what it is by day, Snooze on the Snooze button
				// and Stop anywhere else (#646).
				d.ringTap(g.X, g.Y, st)
				d.wake()
				return
			}
		}
		if held {
			// Only released, by a tap or a long press alike: the night light stays, with the notification
			// on it.
			d.releaseNotice()
			d.wake()
			return
		}
		if g.Kind == touch.Tap {
			// What a touch released on the night light is tapped away like any other, and the red clock
			// comes back; without this it stayed until the notification ended. A text card only by its
			// own box.
			if n, up := notify.Get().Card(); up && (!holding || keptOverHeld(n)) && d.r != nil && image.Pt(g.X, g.Y).In(d.r.notifyBoxFor(n)) {
				d.r.tapNotifyCard(n, image.Pt(g.X, g.Y))
				d.wake()
				return
			}
		}
		// A camera view (a picture notification's, or one somebody asked for) works as by day: Talk,
		// Mute and action buttons keep the view up, a sideways swipe steps between cameras, and a tap
		// elsewhere or a vertical swipe takes it down (#930). A long press is not consumed here so it
		// still lifts the night light below.
		if v, up := home.Get().Camera(); up && !holding && d.cameraGesture(g, v, now) {
			d.wake()
			return
		}
		if g.Kind == touch.Tap {
			if nightTapLifts() {
				// Set to: the tap lifts the night light as a long press does, and is not a tap on
				// anything, since nobody could see what was under the finger.
				d.liftNightLight("a tap")
				return
			}
			if nightTapOpensDashboard() && !addonHoldingNow() && !d.overNight() && d.openNightDashboard() {
				// A tap on the clock opens the dashboard by day, and so it does on the night light: to
				// turn a light on in the night, say. It stays at the night light's level, and the night
				// clock comes back when it closes.
				slog.Info("screen: dashboard opened from the night light")
				return
			}
		}
		if g.Kind == touch.Hold {
			d.liftNightLight("a long press")
		}
		return
	}
	// A call: its page takes every tap. Drawn over the page instead (Call screen), as the frame last
	// drawn shows it, Hang up takes the taps on it, its details the touches on them, and the page under
	// them is used as it would be without the call. Never for a call ringing: a button left from the
	// call before it is not how that one is answered or declined.
	if st := phone.Get().State(); st.Phase != phone.Idle && st.Phase != phone.Ringing && d.r != nil && d.r.callBarDrawn() {
		if on, hang := d.r.callBarTapped(image.Pt(g.X, g.Y)); on {
			if g.Kind == touch.Tap && hang {
				phone.Get().Hangup()
			}
			d.wake()
			return
		}
	} else if st.Phase != phone.Idle {
		if g.Kind == touch.Tap {
			// Unless something is ringing behind it. The call keeps its buttons; the rest of the
			// page, the margins and the gap between the buttons included (callButtonAt), stops the
			// ring. Answering and hanging up are untouched — and a timer that finishes mid-call used
			// to have no way out at all, since this page took every tap and the stop word was off.
			if rs := d.ringing(time.Now()); rs.any() && d.r != nil && !d.onCallButton(g.X, g.Y, st) {
				d.stopRing()
			} else {
				d.callTap(g.X, g.Y, st)
			}
		}
		d.wake()
		return
	}

	// A timer or an alarm ringing: its page takes every tap.
	if st := d.ringing(time.Now()); st.any() {
		if g.Kind == touch.Tap {
			d.ringTap(g.X, g.Y, st)
		}
		d.wake()
		return
	}

	// The PIN pad of the settings lock takes every tap while it is up, under a call and a ring.
	if d.pinGesture(g) {
		return
	}

	// The setup page asking something of whoever is at the device: a browser to be let in, or takes of
	// a word to start, and Stop while they record. Its page takes every tap, and only the answers decide:
	// the answers on the page that was drawn, once it has been up long enough to have been read
	// (pageAsk), since the yes is in the same place on each of them.
	if asking, j, c := setup.Get().Asking(), houseword.Get().Asking(), takes.Get().Card(); asking != "" || j.Up() || c.Up() {
		if g.Kind == touch.Tap && d.r != nil {
			drawn, settled := d.pask.answerable(time.Now())
			switch {
			case !settled:
			case asking != "":
				if allow, answered := d.r.askTap(g.X, g.Y); answered && drawn == letInKey(asking) {
					answerSetup(allow, asking)
				}
			case j.Up():
				if allow, answered := d.r.askTap(g.X, g.Y); answered && drawn == joinKey(j) {
					answerJoin(allow, j.ID)
				}
			case drawn != takesKey(c):
			case c.Phase == takes.Armed:
				if start, answered := d.r.askTap(g.X, g.Y); answered {
					answerTakes(start, c.ID)
				}
			case d.r.actionDecided(g.Y):
				takes.Get().Stop()
			}
		}
		d.wake()
		return
	}

	// The sign-in page of a hotel's or guest network, the same way (portal_page.go); and the header's pill
	// that brings its notice back.
	if d.portalGesture(g) || d.portalPillGesture(g) {
		return
	}

	// An add-on holding the screen takes every finger below a call, a ring, the setup page's let-in and a
	// network sign-in, except a notification kept over it (keptOverHeld) or a cue turn's captions.
	if d.addonPageHeld() {
		if held {
			d.releaseNotice()
			d.wake()
			return
		}
		if n, up := notify.Get().Card(); up && keptOverHeld(n) && g.Kind == touch.Tap && d.r != nil && image.Pt(g.X, g.Y).In(d.r.notifyBoxFor(n)) {
			d.r.tapNotifyCard(n, image.Pt(g.X, g.Y))
			d.wake()
			return
		}
		if d.captionsTap(g) {
			return
		}
		d.addonGesture(g)
		d.wake()
		return
	}

	// A DLNA video asking to be shown, the same way; and then the video page, which takes every finger.
	if _, _, _, asking := video.Get().Asking(); asking {
		d.videoAskGesture(g)
		d.wake()
		return
	}
	if d.videoUp() {
		d.videoGesture(g)
		return
	}

	// The microphone open for an announcement: the strip along the bottom is the way to end it, a tap
	// sending what was said and a hold throwing it away. Only the strip — the rest of the screen is
	// the clock and the music, which an announcement deliberately does not take over.
	if announce.Get().Recording() && d.r != nil && onAnnounceStrip(g.X, g.Y, d.r.w, d.r.h) && !d.cardAt(image.Pt(g.X, g.Y)) {
		switch g.Kind {
		case touch.Tap:
			go announce.Get().Finish()
		case touch.Hold:
			go announce.Get().Cancel()
		}
		d.wake()
		return
	}

	// One that arrived: a tap on the strip puts it away, the same as on the round face. It does not
	// have to be put away here — the clock and the music are carrying on behind it and it goes by
	// itself — but having to wait out something already heard is the same annoyance on any screen.
	// The QR scan page is drawn over the strip and the cards (render.go), so none of them takes a tap
	// while it is up: a tap there is the page's, not a put-away of something out of sight.
	qrUp := d.qrScanUp()
	if _, showing := announce.Get().Showing(); showing && !qrUp && g.Kind == touch.Tap &&
		d.r != nil && onAnnounceStrip(g.X, g.Y, d.r.w, d.r.h) && !d.cardAt(image.Pt(g.X, g.Y)) {
		go announce.Get().Dismiss()
		d.wake()
		return
	}

	// On a lit night screen the touch that releases a held notification only releases it, rather than
	// falling through to the deck, the drawer, the dashboard or a button under the finger. A ring, a
	// call and the pages that take every tap have had their say above.
	if held {
		d.releaseNotice()
		d.wake()
		return
	}

	// An event's pop-up: a tap on it puts it away, here and on every other Show in the house. Only the
	// card, as with the strip, so a finger meant for the music behind it still reaches the music.
	if g.Kind == touch.Tap && d.r != nil && d.r.popupTapped(image.Pt(g.X, g.Y)) {
		d.tapPopupAway()
		d.wake()
		return
	}

	n, noticeUp := notify.Get().Card()
	if _, showing := remind.Get().Showing(); showing && !qrUp && !criticalOnTop(noticeUp, n) && g.Kind == touch.Tap &&
		d.r != nil && image.Pt(g.X, g.Y).In(d.r.reminderBox()) {
		go remind.Get().Stop()
		d.wake()
		return
	}

	// A notification's card, the same way: a tap on the card puts it away and tells Home Assistant;
	// anywhere else is a tap on what is behind it. Under the reminder, which is drawn over it, but for a
	// critical one, which is drawn over the reminder (criticalOnTop).
	if noticeUp && !qrUp && g.Kind == touch.Tap && d.r != nil && image.Pt(g.X, g.Y).In(d.r.notifyBoxFor(n)) {
		d.r.tapNotifyCard(n, image.Pt(g.X, g.Y))
		d.wake()
		return
	}

	// First run (firstrun.go) takes every touch, but for the Wi-Fi page and the settings it opens.
	if d.firstRunActive() {
		if g.Kind == touch.Tap {
			d.firstRunTap(g.X, g.Y)
		}
		return
	}

	// The pairing page: a tap on a row pairs or connects it, the bar at the bottom ends the page.
	// A swipe from the right opens it from the clock.
	bt := btaudio.Get()
	if bt.Pairing() {
		switch g.Kind {
		case touch.Tap:
			if d.r == nil {
				return
			}
			st := bt.State()
			switch row := d.r.btRowAt(g.Y); {
			case row == btRows:
				safe.Go("bt-unpair", func() { bt.SetPairing(false) })
			case row >= 0 && row < len(st.Devices) && !st.Devices[row].Busy:
				bt.Choose(st.Devices[row].Address)
			}
		case touch.SwipeUp:
			swipeVolume(+1)
		case touch.SwipeDown:
			swipeVolume(-1)
		case touch.SwipeRight:
			safe.Go("bt-unpair", func() { bt.SetPairing(false) })
		}
		d.wake()
		return
	}

	// A QR scan takes every finger while it is up; only Cancel means anything.
	if d.qrScanUp() {
		if g.Kind == touch.Tap && d.r != nil {
			d.qrScanTap(g.X, g.Y)
		}
		d.wake()
		return
	}

	// The camera test takes every finger while it is up; only Back means anything.
	if d.cameraTestUp() {
		if g.Kind == touch.Tap && d.r != nil {
			d.cameraTestTap(g.X, g.Y)
		}
		d.wake()
		return
	}

	// A cue turn's captions over the deck, the dashboard, the music or the clock: a tap on them puts
	// them away, and anywhere else is the page's (turn_cue.go).
	if d.captionsTap(g) {
		return
	}

	// Further vertical notches from the swipe that just closed the camera page do nothing rather than
	// reaching the page underneath (#930).
	if d.swallowCameraClose(g, now) {
		return
	}

	// The hide-photo sheet over a slideshow photo takes every finger while it is open (photo_hide.go).
	if d.photoHideGesture(g) {
		return
	}

	// The deck: every finger is its while it is up. A custom screen, the same way (custom_screens.go).
	if d.customShowing() {
		d.customGesture(g)
		d.wake()
		return
	}
	if d.deckShowing() {
		d.deckGesture(g)
		d.wake()
		return
	}
	// An add-on's page, the same way (addon_screen.go).
	if d.addonPageShowing() {
		d.addonGesture(g)
		d.wake()
		return
	}

	// A panel's apps list over the clock or the dashboard: every finger is its while it is up.
	d.mu.Lock()
	appsUp := d.appsPop && !d.sheet
	d.mu.Unlock()
	if appsUp {
		if d.r != nil && d.r.appsDrawn.Load() {
			d.appsPopGesture(g)
			d.wake()
			return
		}
		// Up but not on the screen: something else is drawn there, and the finger is for it.
		d.closeAppsPop()
	}

	// The volume slider over Now Playing: every finger is its while it is up (volume_slider_show.go).
	if d.volumeSliderUp() {
		d.volumeSliderGesture(g)
		return
	}

	// The cast page: nothing on it to press, and a swipe in from the left takes it away.
	d.mu.Lock()
	castUp := d.castShowing
	d.mu.Unlock()
	if castUp {
		d.castGesture(g)
		d.wake()
		return
	}

	// The dashboard: every finger is its, including the one that takes it away; unless the drawer has
	// slid in over it, when every finger is the drawer's, as it is over the clock.
	d.mu.Lock()
	dashUp, overDash := d.dashShowing, d.dashShowing && d.drawer
	d.mu.Unlock()
	if overDash {
		d.drawerGesture(g)
		d.wake()
		return
	}
	if dashUp {
		d.dashGesture(g)
		d.wake()
		return
	}

	// A live camera: see cameraGesture. Not while the settings are open: they are drawn over the
	// camera, so the touch is for them, as on the Spot.
	if v, up := home.Get().Camera(); up && !d.sheetUp() {
		d.cameraGesture(g, v, now)
		d.wake()
		return
	}

	// The Wi-Fi pages take every tap while they are up.
	d.mu.Lock()
	wifiOpen := d.wifiOpen
	d.mu.Unlock()
	if wifiOpen {
		if g.Kind == touch.Tap && d.r != nil {
			d.wifiTap(g.X, g.Y)
		}
		d.wake()
		return
	}

	// The drawer, Cameras and Radio: while it is in, every finger is its.
	d.mu.Lock()
	drawerIn := d.drawer
	d.mu.Unlock()
	if drawerIn {
		d.drawerGesture(g)
		d.wake()
		return
	}

	// The settings screen: taps land on what it drew, vertical swipes scroll it.
	d.mu.Lock()
	sheet := d.sheet
	d.mu.Unlock()
	if sheet {
		// Vertical swipes do nothing here: the swipe that opened the sheet keeps reporting notches
		// until the finger lifts, and those must not turn into volume steps. The Volume row has
		// buttons instead.
		switch {
		case d.r == nil:
		case g.Kind == touch.Tap:
			d.mu.Lock()
			d.openedBy = image.Point{-1, -1}
			d.mu.Unlock()
			// A stepper held until it repeated has made its steps: the lift is not one more.
			if !d.stepperTapped() {
				d.nextTap(g.X, g.Y)
			}
		case g.Kind == touch.SwipeUp || g.Kind == touch.SwipeDown:
			d.stepperStop()
			d.sheetSwipe(g)
		}
		d.wake()
		return
	}

	// The alert page takes its own taps and swipes while it is up; it is drawn over the calendar, so it
	// is asked first.
	if d.alertUp() {
		d.alertGesture(g)
		d.wake()
		return
	}
	if d.calendarUp() {
		d.calendarGesture(g)
		d.wake()
		return
	}
	// Now Playing's bar to seek on, where it is one: a finger on it is its, not a play or a pause.
	if d.seekGesture(g) {
		return
	}
	// An add-on's card over the clock: its chips, the way to its page, and a swipe to put it away.
	if d.addonCardGesture(g) {
		return
	}
	// A finished Classic answer turns its pages with sideways swipes. A tap still puts it away.
	if d.reviewAnswerGesture(g, now) {
		return
	}
	// An add-on home face: edge swipes keep opening the sheet, drawer and dashboard as on the clock;
	// taps on clock overlays drawn over the face (weather alert badge, running timers, music strip)
	// keep acting on them; taps on the face go to the add-on's blocks, and beside them do what Tap on
	// the clock says; sideways swipes step Clock style when "Swipe between clock styles" is on, or go to
	// the add-on as swipe when it is off.
	if d.addonFaceShowing() {
		pt := image.Pt(g.X, g.Y)
		switch {
		case g.Kind == touch.SwipeDown && g.Y < topEdge:
			// Top edge swipe opens the settings sheet, as on the clock.
		case g.Kind == touch.SwipeLeft && d.r != nil && g.X >= d.r.w-d.r.drawerEdge():
			// Right edge swipe opens the drawer, as on the clock.
		case g.Kind == touch.SwipeRight && d.r != nil && g.X < d.r.drawerEdge():
			if d.openDashboard() || d.openCustom("") {
				return
			}
			if d.addonFaceGesture(g) {
				return
			}
		case g.Kind == touch.Tap && d.r != nil && d.r.badgeTapped(pt):
			if !d.OpenAlert(0) {
				d.addonFaceGesture(g)
			}
			return
		case g.Kind == touch.Tap && d.r != nil && d.r.timersTapped(pt):
			if d.OpenSheet("alarms") {
				slog.Info("screen: timers by touch")
				return
			}
			d.addonFaceGesture(g)
			return
		case g.Kind == touch.Tap && d.r != nil && func() bool {
			d.mu.Lock()
			strip := d.showingStrip
			d.mu.Unlock()
			return strip && pt.In(d.r.stripRect())
		}():
			// Music strip along the foot takes its own taps over the face, as over the clock.
		default:
			if d.addonFaceGesture(g) || g.Kind == touch.Hold {
				return
			}
		}
	}
	switch g.Kind {
	case touch.Hold:
		d.mu.Lock()
		clockHolds := d.clockHolds
		d.mu.Unlock()
		if clockHolds {
			d.clockHeld()
		} else if !g.Moved {
			d.openPhotoHide(g.X, g.Y)
		}
	case touch.Tap:
		d.mu.Lock()
		weatherUp := time.Now().Before(d.weatherUntil)
		idle := d.pageIdleLocked() // under a cue, or a mid-turn add-on page, the page is up and the tap is its (turn_cue.go)
		d.mu.Unlock()
		// A finished turn's words: a tap puts them away. It used to start another turn, which is not
		// what a hand put on an answer to clear it means.
		if !weatherUp && d.answerUp(time.Now()) {
			d.clearAnswer()
			return
		}
		// The wake light's page's own button, while the light is coming up before an alarm: a tap on it
		// leaves that occurrence out, and is the button's whether or not the alarm feature agreed. Only
		// a button the finished frame drew is one to find, and only while the page is the light's.
		if idle && !weatherUp && d.sunriseSkipTap(image.Pt(g.X, g.Y), time.Now()) {
			return
		}
		// The wake light's page, held at full after an alarm with nothing ringing: a tap lets it go, as
		// stop does (#161). While it is only coming up before an alarm, the tap is the clock's as ever.
		if idle && !weatherUp && d.wakeLight(time.Now()) > 0 && tapLetsGoOfLight(time.Now()) {
			d.wake()
			return
		}
		// The alert badge on the clock opens the alert, and a pill over the rain map opens its alert.
		// Both sit in the top band too.
		if idle && !weatherUp && d.r != nil && d.r.badgeTapped(image.Pt(g.X, g.Y)) && d.OpenAlert(0) {
			return
		}
		d.mu.Lock()
		onRadar := d.radar
		d.mu.Unlock()
		if weatherUp && onRadar && d.r != nil {
			if i := d.r.pillTapped(image.Pt(g.X, g.Y)); i >= 0 && d.OpenAlert(i) {
				return
			}
		}
		// The Call button and the music strip are drawn over the clock, so a tap on them is theirs even
		// where a clock style's date or weather lies under them.
		overButtons := false
		if d.r != nil {
			d.mu.Lock()
			call, strip := d.callShown, d.showingStrip
			d.mu.Unlock()
			at := image.Pt(g.X, g.Y)
			overButtons = call && at.In(d.r.callButtonRect().Inset(-d.r.s(12))) || strip && at.In(d.r.stripRect())
		}
		// The weather on the home screen opens the forecast, the page a weather question brings up. It
		// sits in the top band, so it is looked for before that band's rule below.
		if idle && !weatherUp && !overButtons && d.r != nil && d.r.weatherTapped(image.Pt(g.X, g.Y)) {
			slog.Info("screen: forecast by touch")
			if !d.standinWeather(standinWhyTap, false, func() { d.showWeatherLocked(false) }) {
				d.ShowWeather(false)
			}
			return
		}
		// The running timers on the clock open Alarms & Timers, which lists every one (D#850).
		if idle && !weatherUp && !overButtons && d.r != nil && d.r.timersTapped(image.Pt(g.X, g.Y)) && d.OpenSheet("alarms") {
			slog.Info("screen: timers by touch")
			return
		}
		// The date under the clock opens the calendar, once this device shows one.
		if idle && !weatherUp && !overButtons && d.r != nil && d.r.dateTapped(image.Pt(g.X, g.Y)) && d.OpenCalendar() {
			slog.Info("screen: calendar by touch")
			return
		}
		// The clock's next-up card opens the calendar on its event's day.
		if idle && !weatherUp && !overButtons && d.r != nil {
			if day, ok := d.r.nextCardTapped(image.Pt(g.X, g.Y)); ok && d.OpenCalendarDay(day) {
				slog.Info("screen: calendar by touch, from the next event")
				return
			}
		}
		// The Dashboard's next events open the agenda: the coming days' events as one list.
		if idle && !weatherUp && !overButtons && d.r != nil && d.r.nextTapped(image.Pt(g.X, g.Y)) && d.OpenAgenda() {
			slog.Info("screen: agenda by touch")
			return
		}
		// A short swipe from the top edge that never made a notch arrives as a tap; it must not
		// start a turn. The top band is the sheet's, taps there do nothing.
		if g.Y < topEdge {
			return
		}
		if weatherUp {
			// The weather page: its button turns between the forecast and the rain map, and keeps the
			// page up a while longer; a tap anywhere else puts it away.
			d.mu.Lock()
			if d.r != nil && g.X >= 0 && image.Pt(g.X, g.Y).In(d.r.weatherButton()) {
				d.radar = !d.radar
				d.weatherUntil = time.Now().Add(weatherShow)
			} else {
				d.weatherUntil, d.radar = time.Time{}, false
			}
			d.mu.Unlock()
			d.wake()
			return
		}
		// The footer's word for the music is the way back to the page: it shows what is playing, so a
		// tap made to look at the music never leaves you looking at the clock, and it answers whether
		// the track is playing or paused. While it was paused only, a page swiped away during a song had
		// no way back at all. It brings the page back and does nothing else: playing or pausing is the
		// page's own button, and a tap made to look at the song should not stop it.
		d.mu.Lock()
		showing, away, inStrip, word := d.showingPlaying, d.away, d.showingStrip, d.showingWord
		modernMusic, libraryWord, queueOn := d.showingModernMusic, d.showingLibraryWord, d.showingQueue
		modes, noStar := d.showingModes, d.showingNoStar
		spokenOn, speedShown, seekOn := d.showingSpoken, d.showingSpeed, d.showingSeek
		d.mu.Unlock()
		// Only while the word is really drawn, and only when the page is really away: this is the way back
		// to it, so taking a tap out of the bottom-right corner of the clock is worth it only when there
		// is both something to come back to and something drawn there. Nothing playing leaves the corner
		// free, which is where a tap meant for a voice turn lands. Not with the strip up, either: the
		// word is not drawn then, and its corner is the strip's.
		if d.r != nil && idle && word && !showing && away && !inStrip &&
			(image.Pt(g.X, g.Y).In(d.r.playingButton()) ||
				clockStyle() == styleMusic && musicTapped(image.Pt(g.X, g.Y))) {
			d.mu.Lock()
			d.away, d.awayTrack, d.awayStation, d.awayPlaying = false, "", "", false
			d.musicQuiet.reopened(time.Now())
			d.mu.Unlock()
			d.wake()
			return
		}
		// The Call button, when it is on the clock: the list of devices and contacts to call.
		d.mu.Lock()
		callShown := d.callShown
		d.mu.Unlock()
		if idle && callShown && d.r != nil && image.Pt(g.X, g.Y).In(d.r.callButtonRect().Inset(-d.r.s(12))) {
			d.openDrawer(drawerCall)
			return
		}
		d.mu.Lock()
		strip := d.showingStrip
		d.mu.Unlock()
		if idle && strip && d.r != nil && image.Pt(g.X, g.Y).In(d.r.stripRect()) {
			// The strip: its buttons do what they say, the X ends the music, and the song brings the
			// full page back for a while. Anywhere else on the strip is nothing, so a thumb that
			// misses a button does not start a turn under it.
			back, play, next, _ := d.r.stripButtons(libraryWord != "")
			at := image.Pt(g.X, g.Y)
			switch {
			case at.In(d.r.stripCloseHit()):
				go d.endMusic()
			case at.In(d.r.stripVolume()):
				d.openVolumeSlider()
			case libraryWord != "" && at.In(d.r.stripLibrary()):
				d.reopenLibrary(false)
			case spokenOn && at.In(back):
				spokenSkipBy(-spokenSkip)
			case spokenOn && at.In(next):
				spokenSkipBy(spokenSkip)
			case at.In(back):
				d.skipMusic(-1)
			case at.In(play):
				d.toggleMusic()
			case at.In(next):
				d.skipMusic(+1)
			case at.In(d.r.stripSong(libraryWord != "")):
				d.mu.Lock()
				d.stripFullUntil = time.Now().Add(stripFull)
				d.away, d.awayTrack, d.awayStation, d.awayPlaying = false, "", "", false
				d.musicQuiet.reopened(time.Now())
				d.mu.Unlock()
				d.wake()
			}
			return
		}
		if idle && showing {
			// The now-playing screen: each button does what it says, and a tap anywhere else is
			// play/pause, because that is what a hand put on a screen like this means.
			if d.r != nil {
				shuf, back, _, next, vol, rep := d.r.musicRow(modernMusic, modes, libraryWord)
				back, next = d.r.buttonReach(back), d.r.buttonReach(next)
				fav, queue := d.r.musicSideButtons(queueOn, spokenOn)
				seekBackBtn, seekFwdBtn := d.r.seekButtons(modernMusic)
				at := image.Pt(g.X, g.Y)
				switch {
				case at.In(d.r.buttonReach(d.r.doneButton())):
					go d.endMusic()
				case at.In(d.r.buttonReach(vol)):
					d.openVolumeSlider()
				case !noStar && at.In(d.r.buttonReach(fav)):
					go d.favorite()
				case libraryWord != "" && at.In(d.r.buttonReach(d.r.libraryButton(libraryWord, modernMusic))):
					d.reopenLibrary(false)
				case !queue.Empty() && at.In(d.r.buttonReach(queue)):
					d.reopenLibrary(true)
				case spokenOn && at.In(d.r.buttonReach(d.r.speedButton(speedShown, libraryWord, modernMusic))):
					d.spokenSpeedUp()
				case spokenOn && at.In(back):
					spokenSkipBy(-spokenSkip)
				case spokenOn && at.In(next):
					spokenSkipBy(spokenSkip)
				case modes.ShuffleShown() && at.In(d.r.buttonReach(shuf)):
					go home.Get().ToggleShuffle()
					d.wake()
				case modes.RepeatShown() && at.In(d.r.buttonReach(rep)):
					go home.Get().CycleRepeat()
					d.wake()
				case at.In(back):
					d.skipMusic(-1)
				case at.In(next):
					d.skipMusic(+1)
				case seekOn && at.In(d.r.buttonReach(seekBackBtn)):
					spokenSkipBy(-seekBack)
				case seekOn && at.In(d.r.buttonReach(seekFwdBtn)):
					spokenSkipBy(seekForward)
				default:
					d.toggleMusic()
				}
				return
			}
			d.toggleMusic()
			return
		}
		d.clockTapped(idle)
	case touch.SwipeLeft:
		// From the right edge it brings the drawer in, on the tab it was last on; across the clock it is
		// the next clock style.
		if d.r != nil && g.X >= d.r.w-d.r.drawerEdge() {
			d.mu.Lock()
			tab := d.drawerTab
			d.mu.Unlock()
			d.openDrawer(tab)
			return
		}
		if d.saverSwipe(+1) {
			return
		}
		if d.styleSwipe() {
			d.stepClockStyle(+1)
		}
	case touch.SwipeUp:
		// From the bottom edge of the clock it is the deck, once there is one; anywhere else, and on the
		// pages the clock's swipes also reach (now playing, the weather), it is the volume, while Swipe for
		// volume is on.
		if d.fromBottomEdge(g.Y) && d.onClock() && (d.openDeck() || d.openCustom("")) {
			return
		}
		d.pageSwipeVolume(+1)
	case touch.SwipeDown:
		// From the top edge it is the sheet; anywhere else it is the volume, while Swipe for volume is on.
		if g.Y < topEdge {
			d.mu.Lock()
			d.openedBy = image.Pt(g.X, g.Y)
			d.mu.Unlock()
			d.askFirst(func() { d.showSheet(true) })
			return
		}
		d.pageSwipeVolume(-1)
	case touch.SwipeRight:
		// From the left edge it brings the dashboard up, the drawer's gesture mirrored; with no
		// dashboard set up, the custom screens (custom_screens.go).
		if d.r != nil && g.X < d.r.drawerEdge() && (d.openDashboard() || d.openCustom("")) {
			return
		}
		if d.saverSwipe(-1) {
			return
		}
		// Across the clock it is the clock style before.
		if d.styleSwipe() {
			d.stepClockStyle(-1)
			return
		}
		// Right puts the now-playing page away until the track changes. It is the one gesture left on that
		// page that cannot be taken for play or pause, which a tap there has to be. It is not the drawer's
		// way out: the drawer has closed on this swipe since long before there was a page to put away,
		// because while it is in every finger belongs to drawerGesture.
		d.mu.Lock()
		sheet, showing, idle := d.sheet, d.showingPlaying, d.viewIdleLocked()
		d.mu.Unlock()
		_, camera := home.Get().Camera()
		if sheet || camera || !idle || !showing {
			return
		}
		rd := home.Get().Radio()
		// Whether the music is playing, not whether the page says so: a carried stream that has stopped
		// still has a page, and a dismissal made on one of those is over too.
		playing, _ := media.Get().ScreenState()
		d.mu.Lock()
		d.away, d.awayTrack, d.awayStation, d.awayPlaying, d.awayQuiet = true, rd.Title, nowKey(rd), playing, false
		d.stripFullUntil = time.Time{}
		d.mu.Unlock()
		d.wake()
	}
}

// styleSwipe is whether a swipe left or right lands on the clock itself, where it turns the clock
// style: idle, the clock page on the screen (not now playing, the weather, the screensaver or the
// light before an alarm), no sheet, camera view or finished turn's words over it.
func (d *Display) styleSwipe() bool {
	d.mu.Lock()
	sheet, idle, up := d.sheet, d.viewIdleLocked(), d.clockUp
	d.mu.Unlock()
	_, camera := home.Get().Camera()
	return styleSwipeOn() && idle && up && !sheet && !camera && d.onClock() && !d.answerUp(time.Now())
}

// favorite saves what is playing to favorites, and marks the star once it is saved. A track Music
// Assistant has said about is added to its favorites or, with the star filled, taken out (star_ma.go).
func (d *Display) favorite() {
	if handled, _, err := maStarPress(favKey(home.Get().Radio())); handled {
		if err != nil {
			slog.Warn("changing the favorite failed", "err", err)
		}
		d.wake()
		return
	}
	if err := home.Get().FavoriteNow(); err != nil {
		slog.Warn("saving to favorites failed", "err", err)
		return
	}
	rd := home.Get().Radio()
	d.mu.Lock()
	d.favedKey = favKey(rd)
	d.mu.Unlock()
	d.wake()
}

// endMusic is "go home" and the now-playing screen's Done: the music stops, a held track is let go,
// and the page goes back to the clock.
func (d *Display) endMusic() {
	// Nothing playing is nothing to ask: "go home" on an idle clock with a remote merely holding the
	// speaker sent a stop to Music Assistant's queue when it was the last remote. What a stop means for
	// whoever has the music is home's to decide: a stream this device did not start is asked to stop, and
	// its own is ended rather than paused.
	if home.Following() {
		// Another room's player: Done puts it away until its next track, and leaves it playing.
		home.Get().DismissFollowed()
	} else if playing, paused := media.Get().ScreenState(); playing || paused {
		home.Get().Stop()
	}
	// And the page goes, as a swipe puts it away: a track somebody else is holding paused is still a
	// page. It comes back for the next track, and after a stop the next start counts as one, so the
	// music just ended is not playing however the page went.
	rd := home.Get().Radio()
	d.musicPendingEnd()
	d.mu.Lock()
	d.away, d.awayTrack, d.awayStation, d.awayPlaying, d.awayQuiet = true, rd.Title, nowKey(rd), false, false
	d.stripFullUntil = time.Time{}
	d.mu.Unlock()
	d.wake()
}

// nowKey is the part of what the page names that stays for the whole track: Music Assistant's name
// without the live station that can join it a moment after the track starts (home.Radio.NowBase). Keyed
// on Now itself, that late station brought a page just swiped away back and emptied a star just
// pressed (#676).
func nowKey(rd home.Radio) string {
	if rd.NowBase != "" {
		return rd.NowBase
	}
	return rd.Now
}

// favKey is the track the star is pressed for: its title and nowKey.
func favKey(rd home.Radio) string { return rd.Title + "\x00" + nowKey(rd) }

// putAway is whether the now-playing page is staying out of the way. A swipe puts it away and it stays
// away only for the track it was put away on: a dismissal is temporary without needing a timer, and the
// page comes back for the next song. Nothing playing at all clears it, so what comes next is not hidden
// by a gesture made about something else.
//
// A start after a stop is a next song as much as a different one is, which is why awayPlaying is
// remembered: the quiet while that track is stopped keeps the page away, and playing it again brings the
// page back. Reading the track's name alone made restarting the station somebody had just put away look
// like the same track going on, so the one deliberate press that should never leave you looking at the
// clock was the one that did.
func (d *Display) putAway(rd home.Radio, wanted, playing bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !wanted || !d.away || rd.Title != d.awayTrack || nowKey(rd) != d.awayStation {
		d.away, d.awayTrack, d.awayStation, d.awayPlaying = false, "", "", false
		return false
	}
	switch {
	case playing && !d.awayPlaying:
		d.away, d.awayTrack, d.awayStation = false, "", ""
		return false
	case !playing:
		d.awayPlaying = false
	}
	return true
}

// quietAway puts the page away once the music on it has been quiet for pausedAway, the way a swipe does
// while nothing plays: putAway then keeps it away until the track plays again or another comes. Only a
// page brought back by hand restarts the time (quietTimer.reopened), so setting it again each frame
// while the time is over is the same as setting it once. The time runs on through a turn (music, not
// only the idle page's wants), so a question asked while paused does not bring the page back for
// another half minute after its answer.
func (d *Display) quietAway(now time.Time, rd home.Radio, music, wants, playing bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.musicQuiet.over(now, music, playing) && wants {
		d.away, d.awayTrack, d.awayStation, d.awayPlaying, d.awayQuiet = true, rd.Title, nowKey(rd), false, true
		d.stripFullUntil = time.Time{}
	}
}

// ownPlaying is this player's own stream playing or paused (media's Playing); a variable for the tests.
var ownPlaying = func() (playing, paused bool) { return media.Get().Playing() }

// followsRoom is whether Now Playing shows another room's player.
var followsRoom = home.Following

// musicAssistantShowing is whether Music Assistant has something for the screen: a track carried here
// over Sendspin, or one paused from here and held. Only Sendspin carries a remote's stream; AirPlay,
// Spotify, DLNA and Bluetooth are this player's own (ownPlaying).
var musicAssistantShowing = func() bool {
	if media.Get().ExternalShowing() {
		return true
	}
	_, _, _, held := media.Get().Held()
	return held
}

// nowPlayingUp is whether the last screen painted was the Now Playing page, idle and with nothing
// over it, for a swipe's volume to be the followed player's.
func (d *Display) nowPlayingUp() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.showingPlaying && !d.sheet && d.viewIdleLocked()
}

// nowPlaying is whether the idle screen should be what is playing rather than the clock: something
// on the speaker, and a name to put on the page.
//
// A stream this player did not start says so itself - Music Assistant over Sendspin - and it is the
// reason the page exists at all, so it is asked first: its audio never passes through this player's own
// stream, which is what Playing() reports on.
func (d *Display) nowPlaying() bool {
	if followsRoom() {
		return true
	}
	if musicAssistantShowing() {
		// A face that shows Music Assistant's music itself (face3) stays up over it, playing or paused.
		// Not over what this player plays while Music Assistant waits paused: that is not the face's.
		playing, paused := ownPlaying()
		return playing || paused || !faceShowsMusic()
	}
	// An add-on home face stays up over media it started itself (media.play), and (with radio1)
	// built-in radio when it also holds radio.control. External streams, followed rooms and held
	// streams still win above.
	if faceID, ok := addonFaceID(clockStyle()); ok && faceShowsMedia(faceID) {
		return false
	}
	// Music asked for here (a play in the library, a resume) and not heard yet: the page stays up for it
	// rather than the clock showing for the second or two the stream takes (musicPending).
	pending, _ := d.musicPending()
	// This player's own stream is music whether or not the device has a station list: AirPlay, a phone
	// over Bluetooth, a track Home Assistant plays. Asked after the list, a device with none (no Home
	// Assistant token, no place, no favorites) kept the clock up under AirPlay, with only the footer's
	// word saying anything played (#732). The Spot's face has always asked this first.
	if playing, paused := ownPlaying(); playing || paused {
		return true
	}
	rd := home.Get().Radio()
	if !rd.Configured {
		return pending
	}
	// Home Assistant named a station a moment ago: the stream is on its way, show the page now. And a
	// station tapped here, while it is still starting: the page says so, and when the start comes to
	// nothing the clock is back with a note that says why (home.Hint).
	d.mu.Lock()
	cued := time.Since(d.radioCue) < radioCueFor
	tapped := time.Since(d.radioTapped) < radioCueFor
	d.mu.Unlock()
	return cued || (tapped && radioStarting(rd) != "") || pending
}

// radioStarting is the station that was asked for and is not playing yet, the one the station list
// marks "Starting…"; empty when there is none.
func radioStarting(rd home.Radio) string {
	if rd.Chosen != rd.Now {
		return rd.Chosen
	}
	return ""
}

// radioCueFor is how long the now-playing page is shown on Home Assistant's word alone, before
// the stream itself has to be playing to keep it.
const radioCueFor = 20 * time.Second

// showSheet puts the sheet up or takes it down. The settings lock does not keep it shut: the rows
// behind the lock ask for the PIN as they are tapped (gate, pin.go).
func (d *Display) showSheet(on bool) {
	d.mu.Lock()
	d.sheet, d.sheetAt = on, time.Time{}
	d.restartArm, d.picker, d.cardScroll, d.pickScroll, d.colors = time.Time{}, "", 0, 0, false
	d.mu.Unlock()
	slog.Info("settings sheet", "open", on)
	d.wake()
}

// showWeatherAnsweredLocked puts the forecast or rain map up for a question answered, when the add-on
// chosen for the weather page did not (addon_standin.go): d.radar is as the question left it. Under d.mu.
func (d *Display) showWeatherAnsweredLocked() {
	d.weatherUntil = time.Now().Add(weatherShow)
}

// ShowWeather puts the weather page up, the forecast or the rain map, as a question would.
func (d *Display) ShowWeather(radar bool) {
	d.mu.Lock()
	d.showWeatherLocked(radar)
	d.mu.Unlock()
	d.wake()
}

// showWeatherLocked is ShowWeather under d.mu, without the wake.
func (d *Display) showWeatherLocked(radar bool) {
	d.weatherUntil, d.radar, d.sheet = time.Now().Add(weatherShow), radar, false
	d.calUntil, d.calDetail = time.Time{}, nil // the forecast comes up over the calendar, not under it
	d.closeAlert()                             // and over an alert
}

func (d *Display) ceilingOrDefault() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ceiling == 0 {
		return config.DefaultScreenBrightness
	}
	return d.ceiling
}

// night puts the screen out inside the night window once nothing has happened for a while, and
// brings it back when the window ends. It reports true when it changed the screen, so the frame
// is redrawn from the new state.
// wakeLight is the light before an alarm as this screen shows it: sunriseProgress, or nothing once
// somebody turned the screen off while the light was held after an alarm (lightOff). Turned off is
// what they wanted, and the light coming back on the panel by itself undid it a moment later.
func (d *Display) wakeLight(now time.Time) float64 {
	if d.lightOff.Load() {
		return 0
	}
	return sunriseProgress(now)
}

// turnedOff is the screen turned off by somebody (apply, saved). While the wake light is held at full
// after an alarm it stays off for that light (#161).
func (d *Display) turnedOff(now time.Time) {
	if until, _, ok := sunriseHold(now); ok && !d.lightOff.Swap(true) {
		slog.Info("screen: turned off under the held wake light; it stays off for this light")
		// While a lit alarm rings there is no moment to keep; the ring ends this one anyway.
		if !until.IsZero() {
			saveHeldDark(until)
		}
	}
}

// lightOffOver lets the screen show the wake light again once the light it was turned off under is
// over: gone altogether, or an alarm ringing, after which any light held is a new one. One brought
// back by a restart waits to see its light again first, or for the moment it waited for to go by.
func (d *Display) lightOffOver(now time.Time, alarmRinging bool) {
	if !d.lightOff.Load() {
		return
	}
	lit := sunriseProgress(now) > 0
	gone := false
	if w := d.lightOffWaits.Load(); w != 0 {
		// Only the hold it was turned off under brings it back for good. Anything else lit first, like
		// another alarm's own ramp, is a new light and is shown; so is nothing once the moment is past.
		until, _, held := sunriseHold(now)
		switch {
		case held && until.Equal(time.Unix(0, w)):
			d.lightOffWaits.Store(0)
		case lit || now.After(time.Unix(0, w).Add(time.Minute)):
			gone = true
		case !alarmRinging:
			return
		}
	}
	if gone || alarmRinging || !lit {
		d.lightOff.Store(false)
		d.lightOffWaits.Store(0)
		saveHeldDark(time.Time{})
	}
}

// restoreLightOff brings back a screen turned off under the held wake light before a restart, unless
// the moment that light waited for has gone by, in which case the saved one goes.
func (d *Display) restoreLightOff(until, now time.Time) {
	if until.IsZero() {
		return
	}
	if now.After(until.Add(time.Minute)) {
		saveHeldDark(time.Time{})
		return
	}
	d.lightOff.Store(true)
	d.lightOffWaits.Store(until.UnixNano())
	slog.Info("screen: stays off for the held wake light, as it was", "until", until.Format("15:04"))
}

// saveHeldDark writes down the screen turned off under the held wake light (lightOff), zero for none.
// Only a change is written: the whole config is fsynced on every set.
func saveHeldDark(until time.Time) {
	if config.Get().Alarms.HeldDark.Equal(until) {
		return
	}
	if err := config.Set().Alarms().HeldDark(until); err != nil {
		slog.Warn("saving the screen turned off under the wake light failed", "err", err)
	}
}

func (d *Display) night(now time.Time, on bool, view voice.State) bool {
	in := nightNow(now)
	d.showNightMode(in)
	d.mu.Lock()
	dark, touched, viewAt, wifiUp, asked := d.nightDark, d.touchedAt, d.viewAt, d.wifiOpen, d.askedUp(now)
	updateVisible := d.updateShown(now)
	d.mu.Unlock()
	if !in {
		d.mu.Lock()
		glowing := d.nightGlow
		d.nightGlow = false
		d.mu.Unlock()
		if glowing {
			slog.Info("screen: night over, night light off")
			d.relight(true)
		}
	}
	switch {
	case in && on:
		// Only a call lifts the night light, and only to half brightness (relight): somebody has to
		// see who it is. The light before an alarm lifts it too, since that light is what was asked
		// for. Everything else stays at the night light's level: an alarm or a timer rings over the
		// night clock, and the words of an answer, an announcement or a reminder are shown dim, the
		// clock coming back after, rather than the main screen at full brightness for somebody asleep
		// or just waking.
		// The Wi-Fi page too: it is the one page that fixes a device with no network, and a clock
		// that has never been set (no network, no time) can put a new device in its night.
		// And a browser asking to be let in to the setup page: its Allow has to be seen and pressed,
		// and whoever is asking is standing at the device.
		// A talk through a camera is a conversation at the door: the screen it needs stays lit.
		// And a video: somebody asked for it to be watched.
		lift := phone.Get().Busy() || talkback.Get().Busy() || d.wakeLight(now) > 0 || wifiUp || asksAtDevice()
		// A video playing keeps the screen as it is: lit at the night light's level if it came on at
		// night (frame), not put out under it.
		// A page Home Assistant asked for keeps it while it is up (askedAtNight).
		active := updateVisible || view.Phase != "idle" ||
			now.Sub(touched) < nightIdle || now.Sub(viewAt) < nightIdle ||
			video.Get().State().Active() || d.panelActive() || asked
		// Something playing is not somebody using the screen. At night it is rain or music to sleep
		// to, and it kept a guest room's screen at full brightness all night.
		if !lift && active {
			// Left as it is: a night light stays one, and a screen a long press brought up stays up
			// until the room has been quiet a while.
			return false
		}
		if lift {
			// A call at night is seen at half brightness (relight), and the light before an alarm at
			// its own; neither at the night light's.
			d.mu.Lock()
			glowing := d.nightGlow
			d.nightGlow = false
			d.mu.Unlock()
			if glowing {
				d.relight(true)
				return true
			}
			return false
		}
		if config.Get().Screen.NightLight {
			d.mu.Lock()
			already := d.nightGlow
			d.nightGlow = true
			d.mu.Unlock()
			if already {
				return false
			}
			slog.Info("screen: night, down to a night light")
			d.relight(true)
			return true
		}
		if addonCameraUp() {
			return false
		}
		slog.Info("screen: night, going dark")
		d.mu.Lock()
		// Dark, not a night light: a glow left set (a video lit the screen at the night light's level)
		// would have the next tap light it at that level, with only a long press doing anything.
		d.nightDark, d.nightGlow = true, false
		d.mu.Unlock()
		d.goDark()
		return true
	case !in && dark && !on:
		slog.Info("screen: night over, back on")
		d.mu.Lock()
		d.nightDark = false
		d.mu.Unlock()
		d.apply(true, d.ceilingOrDefault(), false)
		return true
	case !in && dark:
		d.mu.Lock()
		d.nightDark = false
		d.mu.Unlock()
	}
	return false
}

// inNight is whether now falls in the window, which may cross midnight.

// ---- Wi-Fi pages ----

// OpenWifi shows the Wi-Fi pages; demo puts the keyboard up for a made-up network, for a look at
// the layout from afar. CloseWifi takes them down.
func (d *Display) OpenWifi(demo bool) {
	d.openWifi()
	if demo {
		d.mu.Lock()
		d.wifi.pick = &wifi.Network{SSID: "Example Network", Secured: true}
		d.wifi.text = "correct horse"
		d.mu.Unlock()
		d.wake()
	}
}

func (d *Display) CloseWifi() { d.closeWifi() }

// openWifi shows the network list and starts a scan.
func (d *Display) openWifi() {
	d.mu.Lock()
	d.wifiOpen = true
	d.wifi = wifiState{scanning: true}
	glowing, dark := d.nightGlow, d.nightDark
	d.nightGlow, d.nightDark = false, false
	d.mu.Unlock()
	// Over the night, as a call is: the page has to be seen and pressed.
	if dark {
		d.apply(true, d.ceilingOrDefault(), false)
	} else if glowing {
		d.relight(true)
	}
	wifi.SettingUp(true)
	slog.Info("wifi page", "open", true)
	go d.refreshWifi()
	go d.wifiScan()
	d.wake()
}

func (d *Display) closeWifi() {
	d.mu.Lock()
	d.wifiOpen = false
	d.wifi = wifiState{}
	d.mu.Unlock()
	wifi.SettingUp(false)
	slog.Info("wifi page", "open", false)
	d.wake()
}

func (d *Display) refreshWifi() {
	st := wifi.Current(context.Background())
	mac := wifi.MAC()
	d.mu.Lock()
	d.wifi.status, d.wifi.mac = st, mac
	d.mu.Unlock()
	d.wake()
}

func (d *Display) wifiScan() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	nets, err := wifi.Scan(ctx)
	d.mu.Lock()
	d.wifi.scanning = false
	if err != nil {
		// Leave an active join or QR error in place rather than overwriting it with a background scan.
		if d.wifi.err == "" && d.wifi.busy == "" {
			d.wifi.err = tr("ui_wifi_scan_failed") + ": " + err.Error()
		}
	} else {
		d.wifi.nets = nets
		if strings.HasPrefix(d.wifi.err, tr("ui_wifi_scan_failed")) {
			d.wifi.err = ""
		}
	}
	d.mu.Unlock()
	d.wake()
}

// wifiTap is a finger on the Wi-Fi pages.
func (d *Display) wifiTap(x, y int) {
	d.mu.Lock()
	w := d.wifi
	d.mu.Unlock()
	if w.addr != nil {
		d.addressTap(x, y)
		return
	}
	if w.pick != nil {
		d.wifiKey(d.r.keyAt(x, y, w.symbols))
		return
	}
	h := d.r.wifiListHit(x, y)
	switch {
	case h.done:
		d.closeWifi()
	case h.rescan:
		d.mu.Lock()
		d.wifi.scanning, d.wifi.err = true, ""
		d.mu.Unlock()
		go d.wifiScan()
	case h.scanQR:
		d.openWifiQR(false)
	case h.row >= 0:
		start, end, more := pageWith(len(w.nets), w.page, wifiRows)
		if more && h.row == wifiRows-1 {
			d.mu.Lock()
			d.wifi.page++
			d.mu.Unlock()
			return
		}
		if start+h.row >= end {
			return
		}
		n := w.nets[start+h.row]
		if !n.Secured {
			d.wifiJoin(n, "")
			return
		}
		d.mu.Lock()
		d.wifi.pick, d.wifi.text, d.wifi.shift, d.wifi.symbols, d.wifi.err = &n, "", false, false, ""
		d.wifi.step, d.wifi.login = loginUser, wifi.Login{}
		d.mu.Unlock()
	}
}

// wifiKey is a key on the passphrase keyboard.
func (d *Display) wifiKey(k string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.wifi.busy != "" || d.wifi.pick == nil {
		return
	}
	switch k {
	case "":
	case "shift":
		d.wifi.shift = !d.wifi.shift
	case "symbols":
		d.wifi.symbols = !d.wifi.symbols
	case "space":
		d.wifi.err = ""
		d.wifi.text += " "
	case "backspace":
		d.wifi.err = ""
		if _, size := utf8.DecodeLastRuneInString(d.wifi.text); size > 0 {
			d.wifi.text = d.wifi.text[:len(d.wifi.text)-size]
		}
	case "cancel":
		d.wifi.pick, d.wifi.text, d.wifi.err, d.wifi.login = nil, "", "", wifi.Login{}
	case "join":
		n := *d.wifi.pick
		text := d.wifi.text
		if n.Enterprise {
			switch d.wifi.step {
			case loginUser:
				if strings.TrimSpace(text) == "" {
					return
				}
				d.wifi.login.Identity, d.wifi.text, d.wifi.step, d.wifi.err = text, "", loginPass, ""
				return
			case loginPass:
				if text == "" {
					return
				}
				d.wifi.login.Password, d.wifi.text, d.wifi.step, d.wifi.err = text, "", loginServer, ""
				return
			}
			// The server's name, or none: the title says an empty one is not checked. PEAP, the usual
			// one; another method is on the setup page.
			l := d.wifi.login
			l.Server = strings.TrimSpace(text)
			l.NoCheck = l.Server == ""
			d.mu.Unlock()
			d.wifiJoinLogin(n, l)
			d.mu.Lock()
			return
		}
		d.mu.Unlock()
		d.wifiJoin(n, text)
		d.mu.Lock()
	default:
		d.wifi.err = ""
		if d.wifi.shift && !d.wifi.symbols {
			k = strings.ToUpper(k)
			d.wifi.shift = false
		}
		d.wifi.text += k
	}
}

// loginUser, loginPass and loginServer are the steps of typing a school or work network's login.
const (
	loginUser = iota
	loginPass
	loginServer
)

// wifiJoin joins a network in the background and shows how it went.
func (d *Display) wifiJoin(n wifi.Network, passphrase string) {
	d.wifiJoining(n, func() error { return wifiJoinFunc(context.Background(), n.SSID, passphrase) })
}

// wifiJoinLogin is wifiJoin for a school or work network. A failed join starts its login again from
// the username, all of it shown as typed for another go.
func (d *Display) wifiJoinLogin(n wifi.Network, l wifi.Login) {
	d.wifiJoining(n, func() error { return wifi.JoinLogin(context.Background(), n.SSID, l) })
}

func (d *Display) wifiJoining(n wifi.Network, join func() error) {
	d.mu.Lock()
	d.wifi.busy, d.wifi.err = fmt.Sprintf(tr("ui_wifi_connecting_s"), n.SSID), ""
	d.mu.Unlock()
	d.wake()
	go func() {
		err := join()
		d.mu.Lock()
		d.wifi.busy = ""
		if err != nil {
			d.wifi.err = err.Error()
			if n.Enterprise {
				d.wifi.step, d.wifi.text = loginUser, d.wifi.login.Identity
			}
			slog.Warn("wifi: join failed", "ssid", n.SSID, "err", err)
		} else {
			d.wifi.pick, d.wifi.text, d.wifi.login = nil, "", wifi.Login{}
			slog.Info("wifi: joined", "ssid", n.SSID)
		}
		d.mu.Unlock()
		d.refreshWifi()
	}()
}

// answerShots hands a copy of the canvas to whoever asked for a screenshot.
func (d *Display) answerShots() {
	for {
		select {
		case ch := <-d.shots:
			var img *image.RGBA
			if d.r != nil {
				img = skinnedCopy(d.r.dst, d.shotPlain)
				d.r.hideSecrets(img)
			}
			ch <- img
		default:
			return
		}
	}
}

// Screenshot is the next frame drawn, for a look at the panel from afar.
func (d *Display) Screenshot(ctx context.Context) (*image.RGBA, error) {
	ch := make(chan *image.RGBA, 1)
	select {
	case d.shots <- ch:
	default:
		return nil, errors.New("too many screenshot requests")
	}
	d.wake()
	select {
	case img := <-ch:
		if img == nil {
			return nil, errors.New("the screen is not up")
		}
		return img, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// SetTheme switches to a preset by name and saves it, as the theme of the mode in force.
func (d *Display) SetTheme(name string) {
	if err := config.Set().Screen().ThemeFor(lightShown(config.Get().Screen), themes[themeIndex(name)].name); err != nil {
		slog.Warn("saving the theme failed", "err", err)
	}
	d.wake()
}

// Demo puts placeholders in for the owner's details for a while, for published screenshots, and waits up
// to wait for a frame drawn with them (demoDrawn), reporting whether one was.
func (d *Display) Demo(for_, wait time.Duration) bool {
	d.mu.Lock()
	d.demoUntil = time.Now().Add(for_)
	d.mu.Unlock()
	return d.demoDrawn(wait)
}

// OpenSheet puts the settings sheet up on the named tab, or takes it down for "off". It reports whether
// the name meant anything.
func (d *Display) OpenSheet(name string) bool {
	if strings.EqualFold(name, "off") {
		d.showSheet(false)
		return true
	}
	switch strings.ToLower(name) {
	case "cameras":
		d.showSheet(false)
		d.openDrawer(drawerCameras)
		return true
	case "radio":
		d.showSheet(false)
		d.openDrawer(drawerRadio)
		return true
	case "dashboard":
		d.showSheet(false)
		d.closeDrawer()
		return d.openDashboard()
	}
	cat, ok := catByName(name)
	if !ok {
		return false
	}
	// Asked for from Home Assistant or by voice, the rows behind the lock ask for the PIN all the same,
	// and so does the screen itself with Ask for the PIN to open Settings on (askFirst).
	d.askFirstFor(cat, func() {
		d.closeDrawer()
		d.mu.Lock()
		d.sheet, d.cat, d.picker, d.restartArm = true, cat, "", time.Time{}
		d.draft, d.cardScroll, d.pickScroll, d.sheetAt = nil, 0, 0, time.Time{}
		d.mu.Unlock()
		d.wake()
	})
	return true
}

// updateStale is how long the update dialog waits with no word from the installer before it drops
// itself: if Install dies after the dialog goes up, its "done" never comes, and this is what keeps a
// dialog that can never finish from staying until echod restarts.
const updateStale = 3 * time.Minute

// clearUpdateLocked forgets the update dialog entirely, for a message that has been up long enough
// or an install that has gone quiet. Caller holds d.mu.
func (d *Display) clearUpdateLocked() {
	d.updateActive = false
	d.updateProgress = 0
	d.updatePhase = ""
	d.updateTarget = ""
	d.updateMessage = ""
	d.updateErrorUntil = time.Time{}
	d.updateDismissed = false
}

// updateShown reports whether the update dialog is on the screen: an install running, or a failure
// still inside its window, unless a tap has put it away. Caller holds d.mu.
func (d *Display) updateShown(now time.Time) bool {
	if d.updateDismissed {
		return false
	}
	// What the panel blends over the canvas is not the canvas: a live video's frames are painted over
	// it, so the dialog drawn there is not on the screen. Counting it as up would take the first tap
	// on the picture for a dialog nobody can see, and leave the picture's own swipes dead for the
	// whole install. It comes back once the video is gone.
	if d.videoLive {
		return false
	}
	return d.updateActive || (d.updateMessage != "" && now.Before(d.updateErrorUntil))
}

// expireUpdateLocked forgets the update dialog when a failure's message has been up long enough, or
// when the installer has gone quiet for updateStale: if Install dies after the dialog goes up, its
// "done" never comes, and this is what keeps a dialog that can never finish from staying until echod
// restarts. Caller holds d.mu.
func (d *Display) expireUpdateLocked(now time.Time) {
	if !d.updateErrorUntil.IsZero() && !now.Before(d.updateErrorUntil) {
		d.clearUpdateLocked()
	}
	if d.updateActive && !d.updateSeen.IsZero() && now.Sub(d.updateSeen) > updateStale {
		slog.Warn("screen: update dialog dropped, no word from the installer",
			"since", now.Sub(d.updateSeen).Round(time.Second))
		d.clearUpdateLocked()
	}
}

// updateChanged receives firmware progress and wakes the renderer when it changes.
func (d *Display) updateChanged(active bool, progress float32, phase, target, message string) {
	if progress < 0 {
		progress = 0
	}
	if progress > 1 {
		progress = 1
	}

	now := time.Now()
	d.mu.Lock()
	// A new install shows itself again even if the last dialog was tapped away, and so does an error,
	// which is the very thing the dialog was there to say.
	if (!d.updateActive && active) || (!active && message != "") {
		d.updateDismissed = false
	}
	d.updateActive = active
	d.updateProgress = progress
	d.updatePhase = phase
	d.updateTarget = target
	d.updateMessage = message
	d.updateSeen = now

	d.updateErrorUntil = time.Time{}
	if !active && message != "" {
		// Show the failure long enough to read without trapping the user on the dialog.
		d.updateErrorUntil = now.Add(12 * time.Second)
	}
	d.mu.Unlock()

	// The panel is left as it is. An install that starts while the screen is off — the night's, or
	// one Home Assistant turned off — must not light it, least of all at full brightness in a bedroom
	// at 4am; it shows when the screen is next on. The dialog itself is drawn by the frame loop.
	d.wake()
}

func (d *Display) wake() {
	select {
	case d.poke <- struct{}{}:
	default:
	}
}

// Start opens the framebuffer.
func (d *Display) Start(context.Context) error {
	dev, err := screen.Open()
	if err != nil {
		return err
	}
	d.dev = dev
	d.r = newRenderer(dev.Canvas())
	firmware.Get().SetProgressListener(d.updateChanged)
	w, h := dev.Size()
	// PANEL PORTRAIT SEAM (portrait.go, portrait_panel.go): a Panel stood on end draws its pages on a
	// band of its landscape shape, and what goes by the panel's size goes by that shape; what home and
	// Tessera are told is the Panel's to say (surfaceSize, tesseraSize). On every other device these
	// are w and h. The sizing below is run again when a Panel is turned (resized, portrait_panel.go):
	// keep the two in step.
	lw, lh := landscapeSize(dev, w, h)
	d.mu.Lock()
	d.wide = lw > 1000 || lh > 1000
	glowWide.Store(d.wide)
	d.mu.Unlock()
	// A panel's canvas is only known now: photos and the rest are made at it from here on.
	home.SetPanelSize(surfaceSize(dev, w, h))
	tessera.SetPanelSize(tesseraSize(dev, w, h))
	addonhost.SetScreenSize(w, h) // what hello tells an add-on
	d.tellAddonScreen()
	d.addonStart()
	// The calendar's two switches that go by the panel's size are shown for this one from now on.
	panelWide.Store(wideScreen(lw, lh))
	d.lookChanged()
	if d.glowLevel != nil {
		d.glowLevel.Set(float32(d.glowSetting()))
	}
	d.logo = newSplash(w, h)
	fw, fh := dev.FrameSize()
	video.Get().UseScreen(video.Screen{W: w, H: h, Rotated: dev.Rotated(), PixFmt: dev.PixFmt()}, fw, fh)
	video.Get().UseGPU(dev.UsingGPU)
	d.mu.Lock()
	d.booting, d.started = true, time.Now()
	d.mu.Unlock()
	d.settleScreen(dev)
	slog.Info("screen open", "fb", dev.String())
	return nil
}

func (d *Display) Close() error {
	d.mu.Lock()
	if d.glowTimer != nil {
		d.glowTimer.Stop()
		d.glowTimer = nil
	}
	d.glowUntil = time.Time{}
	restarting := d.updateActive && updateBarSpins(d.updatePhase)
	d.mu.Unlock()
	if d.dev == nil {
		return nil
	}
	// The last frame goes black (#560), unless it is an update's own screen saying it is restarting or
	// rebooting, which is what somebody looking needs to see for the next minute: a few seconds of it
	// do not mark the glass.
	if !restarting {
		d.dev.Blank()
	}
	err := d.dev.Close()
	d.dev = nil
	return err
}

// Run redraws the screen until ctx is canceled: on the second while idle, faster while a turn is
// on or the volume is showing, and at once when something changes.
func (d *Display) Run(ctx context.Context) error {
	btCtx, stopBT := context.WithCancel(ctx)
	btDone := make(chan struct{})
	go func() {
		defer close(btDone)
		d.watchBTInputs(btCtx)
	}()
	defer func() {
		stopBT()
		<-btDone
	}()
	go d.settle(ctx)
	go d.watchCalendarLists(ctx)
	defer func() {
		if d.boost.on {
			d.boost.set(false)
		}
	}()
	for {
		d.calmNext = -1
		n := d.frameStarts.Add(1) // before the frame reads anything (Demo)
		d.r.marq.next = 0         // a frame that draws nothing leaves no line sliding
		d.marqDrew = false
		wait := d.frame()
		if d.marqDrew {
			d.marqWait = wait // the page's own, its lines' pace not yet in it
			d.marqCalm = wait == d.calmNext
		}
		if next := d.r.marq.next; next > 0 && next < wait {
			// A line too long for its room sliding (marquee.go): the page moves, so it is not one kept
			// as it was (clockCalm).
			wait, d.calmNext = next, -1
		}
		d.frameDone.Store(n)
		// A frame whose wait something lengthened or shortened on the way out (Rainbow, a cue, an
		// add-on's pictures) moves more than the clock does.
		d.clockCalm = wait == d.calmNext
		if d.boost.on && wait > boostLinger {
			wait = boostLinger // a dark panel's next frame may be an hour off: it gives the cores back
		}
		if d.videoPainting {
			// The video's frames, until the frame loop has to look again.
			d.paintVideo(ctx, wait, d.videoOver)
			if ctx.Err() != nil {
				return nil
			}
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-d.poke:
			d.poked = true
			continue
		case <-time.After(wait):
		}
		d.poked = false
	}
}

// lightForEvents lights a dark panel for what wants to be seen (a call, a ring or a reminder by day, a
// pop-up, a notice, a video starting), and says whether the panel is lit. Not under a closed cover
// (cover.go): what it shows waits there until the cover opens.
func (d *Display) lightForEvents(now time.Time, on, night bool, call phone.State, ring ringState, reminding bool) bool {
	if coverClosed() {
		return on
	}
	if !on && d.alarmUrgent() {
		// An alarm going off keeps the screen lit for its keypad, day or night: the entry delay is short.
		d.apply(true, d.ceilingOrDefault(), false)
		on = true
	}
	if !on && (call.Phase != phone.Idle || (!night && (ring.any() || reminding))) {
		// A call lights a dark panel, at night to half brightness (relight): its page is how it is
		// answered. By day a ring and a reminder do too, the ring's page being how it is stopped and a
		// reminder being its words. At night they leave the panel dark: "stop" or a tap ends a ring.
		d.apply(true, d.ceilingOrDefault(), false)
		on = true
	}
	if !on && d.popupUp() != nil && !night {
		// A pop-up lights a dark panel by day. At night it waits there, dark, until the screen is woken.
		d.apply(true, d.ceilingOrDefault(), false)
		on = true
	}
	on = d.noticeLights(on, night)
	on = d.castLights(on, night)
	// Not an add-on's stream: its panel lease lit the screen, and a seek's restart is a new stream, so a
	// screen turned off under it would come back on at every seek.
	if vs := video.Get().State(); vs.Active() && !vs.Stream && vs.ID != d.videoLit && (vs.Phase != video.Asking || !nightNow(now)) {
		// A video starting lights a dark panel, day or night: somebody asked for it to be watched. Once
		// per video, so a screen turned off while one plays stays off. A DLNA video asking first lights it
		// only by day: anybody on the network can ask, and at night the question waits out unseen.
		d.videoLit = vs.ID
		if !on {
			// At night at the night light's level, as a turn's words are: a video asked for at 2 a.m.
			// is not the room lit up.
			// With no night light set, it is the night's half brightness (relight), as for a call.
			if night && config.Get().Screen.NightLight {
				d.mu.Lock()
				d.nightGlow, d.nightDark = true, false
				d.mu.Unlock()
			}
			d.apply(true, d.ceilingOrDefault(), false)
			on = true
		}
	}
	return on
}

// frame draws what the moment calls for and says how long until the next one is due.
// wanter is what the clock's skip asks of the screen (screen.Device's Wants).
type wanter interface{ Wants() bool }

// clockKept is whether this frame is the plain clock as the last frame that drew it whole (ckey is
// clockDrawn), which ended calm within artStep: then frame does not draw it again, only lays the
// weather on it again where some falls. Not when the screen wants a frame of its own (Wants): a
// Panel's app connected again, whose surface is blank until a frame goes, or the GPU helper gone,
// whose falling back happens in Present. Then the frame is drawn and presented.
func (d *Display) clockKept(ckey string, now time.Time, dev wanter) bool {
	return ckey != "" && ckey == d.clockDrawn && d.clockCalm && now.Sub(d.clockDrawnAt) < artStep && !dev.Wants()
}

// linesAlone is whether this frame moves only the sliding lines of the page drawn whole last (frame):
// may is the last frame having been that one or one that did so, ckey the clock's key. kept is the
// calm clock, the same for as long as it keeps a frame (artStep); any other page, the clock with
// something else moving on it too (a photo's crossfade, the C64 cursor, an add-on's pictures), is the
// same only until something wakes the loop, the second turns or its own next frame is due.
func (d *Display) linesAlone(may bool, ckey string, now time.Time, dev wanter) (ok, kept bool) {
	if !may || d.r.skyKept || dev.Wants() || ckey != d.clockDrawn {
		return false, false
	}
	if ckey != "" && d.marqCalm {
		return now.Sub(d.clockDrawnAt) < artStep, true
	}
	return !d.poked && now.Unix() == d.marqWhole.Unix() && now.Before(d.marqWhole.Add(d.marqWait)), false
}

// linesWait is how long after a frame that moved only the sliding lines the next is due: when the
// first line next moves a pixel (next), but no later than the page's own next frame. For the calm clock
// (kept) that is the next whole second, when what counts the seconds (a timer's chip) or turns the
// minute changes its key, and not the end of a line's rest at either end (marqueeRest). For any other
// page it is the frame the page asked for, drawn whole, which is due at once when moving the lines took
// it past its time.
func (d *Display) linesWait(kept bool, next time.Duration) time.Duration {
	now := time.Now()
	second := time.Until(now.Truncate(idleFrame).Add(idleFrame))
	if kept {
		if next > 0 {
			return min(next, second)
		}
		return second
	}
	own := time.Until(d.marqWhole.Add(d.marqWait))
	if own <= 0 {
		return 0
	}
	if next > 0 {
		return min(next, own)
	}
	return min(own, second)
}

// turnEq builds the equalizer view for a turn on its own page, or resets an add-on turn look's
// phase timer once the turn is no longer shown (its own page, a cue, a mid-turn add-on page, or
// Rainbow's fading light).
func (d *Display) turnEq(phase, cue string, turnOver bool, now time.Time) *eqView {
	if equalizerOn() && (phase == "listening" || phase == "thinking" || phase == "replying" || phase == "lingering") {
		eq := eqFor(phase, nightNow(now), now)
		eq.wave = waveOn()
		return eq
	}
	if !turnOver && cue == "" && !(d.r != nil && rainbowOn() && !nightNow(now) && d.r.rainbow.Light() >= 0.01) {
		resetAddonTurnPhase()
	}
	return nil
}

func (d *Display) frame() (next time.Duration) {
	began := time.Now()
	marqMay := d.marqMay // the last frame's, for this one's lines to move alone (marquee.go)
	d.marqMay = false
	wordsMay := d.wordsMay
	d.wordsMay = false
	// PANEL PORTRAIT SEAM: a Panel turned since the last frame is sized again here. Nothing elsewhere.
	d.portraitBegin()
	// What of the add-ons is in view is settled as the frame ends, whichever way it ends.
	d.addonFrameBegin()
	defer d.addonSettle()
	d.picturesDrawn = false
	defer d.picturesDone()
	d.videoPainting, d.vp.dark, d.vp.keep = false, false, false
	if d.handBack.Swap(false) {
		d.vp.drop() // the panel went back to the add-on: what it showed is not the video's any more
	}
	d.mu.Lock()
	on, view, at := d.on, d.view, d.viewAt
	reviewPage := d.reviewPage
	volume, volAt, volFollowed := d.volume, d.volAt, d.volFollowed
	touched := d.touchedAt
	d.mu.Unlock()

	now := time.Now()
	d.alarmFrameCheck() // an episode that began under a call or an add-on's page opens once they let go
	d.boost.update(on && (view.Phase != "idle" || now.Sub(touched) < boostLinger))

	d.mu.Lock()
	d.expireUpdateLocked(now)
	upd := d.updateShown(now)
	d.mu.Unlock()

	d.popupTick(now)
	ring := d.ringing(now)
	call := phone.Get().State()
	if d.panelFrame(now, view.Phase, d.panelBoardBusy(ring.any(), upd)) {
		d.styleCycle.pause()
		if video.Get().State().Active() {
			video.Get().Covered(true)
		}
		d.answerShots()
		return 250 * time.Millisecond
	}
	_, reminding := remind.Get().Showing()
	night := nightNow(now)
	if d.dev != nil {
		// The tint is laid on in Present, so a deck kept as it was would keep the old one: a change
		// draws it again.
		if t := d.nightTint(now, night); t != d.tintShown {
			d.tintShown, d.deckDrawn, d.clockDrawn = t, "", ""
			d.dev.SetTint(t)
		}
		d.dev.SetLift(config.Get().Screen.AdaptiveBacklight && liftOffered())
	}
	// A closed cover puts the screen out first, so nothing below lights it under the cover only for this
	// to put it out again, frame after frame (cover.go).
	if d.coverTick(on) {
		d.mu.Lock()
		on = d.on
		d.mu.Unlock()
	}
	on = d.lightForEvents(now, on, night, call, ring, reminding)
	d.lightOffOver(now, ring.alarm != nil)
	if !on && !coverClosed() && d.wakeLight(now) > 0 {
		// The light before an alarm: the panel comes on dim and rises, so the room is lit before the
		// sound starts. relight decides how much of the screen's brightness it is using. Not once
		// somebody turned the screen off while it was held after an alarm (lightOff).
		d.apply(true, d.ceilingOrDefault(), false)
		on = true
	}
	if d.night(now, on, view) {
		// The panel put out: nothing to draw. The glow lifted or lowered: this frame shows the change,
		// rather than the old page for a minute at the new brightness.
		d.mu.Lock()
		lit := d.on
		d.mu.Unlock()
		if !lit {
			d.styleCycle.pause()
			d.addonFaceOff()
			d.saverDown()
			return time.Minute
		}
		on = lit // the night may have just turned the panel back on: this frame is its first
	}
	d.mu.Lock()
	sheetUp, wifiUp, camUp := d.sheet, d.wifiOpen, d.camtest != nil || d.qrscan != nil
	updateVisible := d.updateShown(now)
	d.mu.Unlock()
	busy := updateVisible || view.Phase != "idle" || call.Phase != phone.Idle || ring.any() || reminding || sheetUp || pinIsOpen() ||
		d.wakeLight(now) > 0 || d.popupUp() != nil || asksAtDevice() || wifiUp || camUp || video.Get().State().Active() ||
		d.panelActive() || keepawake.Held() || d.alarmUrgent()
	if d.coverTick(on) { // the night may have lit the panel under a closed cover
		d.mu.Lock()
		on = d.on
		d.mu.Unlock()
	}
	if d.awayTick(now, on, busy, view.Phase != "idle", night) {
		d.mu.Lock()
		on = d.on
		d.mu.Unlock()
	}
	d.idleDimTick(now, on, busy, night)
	if !on || d.firstRunActive() {
		d.styleCycle.pause()
		d.saverDown() // the frames below that draw no screensaver return before it is looked for
	}
	if d.firstRunActive() {
		// First run ignores a stale deck and draws its own frame; the update dialog still goes over it,
		// or the screen would look normal while every tap was taken by an invisible dialog. The Wi-Fi
		// page and the settings it opens are drawn the usual way below.
		sc := scene{now: now}
		d.r.firstRun(sc, d.firstRunView(now))
		d.mu.Lock()
		sc.updateActive = d.updateShown(now)
		sc.updateProgress = d.updateProgress
		sc.updatePhase = d.updatePhase
		sc.updateTarget = d.updateTarget
		sc.updateMessage = d.updateMessage
		d.mu.Unlock()
		if sc.updateActive {
			d.r.updateOverlay(sc)
		}
		if err := d.dev.Present(); err != nil {
			slog.Warn("presenting the frame failed", "err", err)
		}
		d.answerShots()
		if sc.updateActive {
			return 250 * time.Millisecond
		}
		return time.Second
	}
	if !on {
		d.addonFaceOff()
	}
	if !on && !video.Get().State().Active() {
		d.vp.drop() // a video that ended while the panel was dark: its frame goes with it
	}
	playing := !on && video.Get().State().Frames
	if playing {
		// A dark panel with a video playing: its frames are still taken as they fall due, so its sound
		// goes on (the decoder makes both), and nothing is drawn.
		video.Get().Covered(false)
		d.videoPainting, d.vp.dark, d.videoOver = true, true, image.Rectangle{}
	}
	if !on && watched() {
		// Dark, with the camera watched over the network: the dot that says so, alone on black (not a
		// video's last frame), at the panel's lowest light (relight), so the room can tell. Looked at
		// again until the watching ends.
		d.r.watchedDark()
		unskinned(d.dev, true)
		d.shotPlain = true
		if err := d.dev.Present(); err != nil {
			slog.Warn("presenting the frame failed", "err", err)
		}
		if playing {
			return videoRecheck
		}
		return 5 * time.Second
	}
	if playing {
		return videoRecheck
	}
	if !on {
		// Dark panel: nothing to draw, and nothing to redraw until told, or until the night ends.
		d.answerShots()
		if config.Get().Screen.Night != "" || config.Get().Screen.NightWeekend != "" {
			return time.Minute
		}
		return time.Hour
	}
	followRoom(now)
	applyTheme(current())
	if d.dev != nil {
		w, h := d.dev.Size()
		applySkin(d.dev, w, h)
	} else {
		applySkin(nil, 0, 0)
	}
	d.syncThemeSelects()

	d.mu.Lock()
	booting, started := d.booting, d.started
	// The splash ends once Home Assistant is listening. A ring ends it whatever else is or is not
	// ready: an alarm going off behind a logo is a screen that will not say what is making the noise or
	// where to press to stop it. So does the Wi-Fi page, which opens by itself on a device with no
	// address, over a splash that would otherwise wait for a Home Assistant it cannot reach. And so does
	// a Home Assistant that does not come, with access to one or without: the clock, the alarms and the
	// settings, the way to the setup page among them, were all behind the logo (splashGivesWay).
	if booting && !d.tried && hass.Get().Ready() && now.Sub(started) >= splashMin {
		d.tried = true
		safe.Go("asking Home Assistant whether it takes the token", func() { _, _ = hass.Get().Fetch("/api/") })
	}
	if booting {
		if ends, why := splashGivesWay(now.Sub(started), homeAssistantHere(), ring.any(), d.wifiOpen,
			hass.Get().Ready(), hass.Get().Refused(), asksAtDevice()); ends {
			d.booting, booting = false, false
			if why == "done" {
				slog.Info("splash done", "after", now.Sub(started).Round(time.Millisecond))
			} else {
				slog.Info("splash cut short: "+why, "after", now.Sub(started).Round(time.Millisecond))
			}
		}
	}
	d.mu.Unlock()
	if booting {
		d.styleCycle.pause()
		d.r.drawSplash(d.logo, now.Sub(started))
		if err := d.dev.Present(); err != nil {
			slog.Warn("presenting the frame failed", "err", err)
		}
		return 80 * time.Millisecond
	}

	s := scene{now: now, phase: view.Phase, heard: view.Heard, reply: view.Reply, since: at, ring: ring, call: call, reviewPage: reviewPage}
	s.atDoor = call.Phase != phone.Idle && doorbell.Get().AtDoor(now)
	s.callBar = callBarOn(call)
	s.snooze = config.Get().Alarms.Snooze()
	s.alarms = alarm.Get().View(now)
	s.timers = timer.Get().List(now)
	s.glance = home.Get().Glance()
	if view.Phase == "idle" && (view.Heard != "" || view.Reply != "" || view.Failed != "") && now.Sub(at) < linger() {
		s.phase = "lingering"
		s.failed = failedShown(view.Failed)
	}
	d.mu.Lock()
	quiet := d.quiet
	d.mu.Unlock()
	if quiet && (s.phase == "thinking" || s.phase == "replying" || s.phase == "lingering") {
		// A screen command: the screen it asked for is the answer, not the words.
		s.phase, s.heard, s.reply, s.failed = "idle", "", "", ""
	}
	s.cue, s.phase, s.heard, s.reply, s.turnOver = d.turnScene(s.phase, s.heard, s.reply, s.failed)
	s.longer = longerOf(view, now)
	s.said = voice.Spoken(s.reply, now)
	s.eq = d.turnEq(s.phase, s.cue, s.turnOver, now)
	// A stream this player is carrying is the room's when it is what is being heard: the page names it,
	// and says what it is doing, though the audio never passes through this player's own stream. Both,
	// not just playing: the page tests paused first, so a station left paused underneath would label
	// somebody else's track as Paused - and a remote merely holding the speaker, with a station playing
	// underneath it, is not the room's at all (see media.Player.Carried). A remote's track paused from
	// here and since let go is shown paused too (see media.Player.Held).
	s.playing, s.paused = media.Get().ScreenState()
	s.muted, _ = mute.Get().Muted()
	s.unlitMute = s.muted && mute.Get().UnlitMute()
	s.linkDown = d.link.down(now)
	s.addonListening = !s.muted && addonMicListening()
	if !volAt.IsZero() && now.Sub(volAt) < volumeShow {
		s.volume, s.showVolume, s.volumeOf = volume, true, followedVolumeOf(volFollowed)
	}
	s.bt = btaudio.Get().State()
	d.mu.Lock()
	d.sheetIdleLocked(now)
	s.showSheet = d.sheet
	s.updateActive = updateVisible
	s.updateProgress = d.updateProgress
	s.updatePhase = d.updatePhase
	s.updateTarget = d.updateTarget
	s.updateMessage = d.updateMessage
	s.pin = pinNow(now)
	// The network address page is one of the settings, opened from them and going back to them: the
	// lock stays open behind it. So is the camera test.
	// The apps list over the clock is behind the lock too (openTabletApps): it closing locks again.
	relockOnClose(s.showSheet || (d.wifiOpen && d.wifi.addr != nil) || d.camtest != nil || d.appsPop)
	s.showWifi, s.wifi = d.wifiOpen, d.wifi
	if d.wifi.addr != nil {
		// The page's form as it is now: the taps and the change running in the background write it
		// under the lock, and the frame is drawn without it.
		form := *d.wifi.addr
		s.wifi.addr = &form
	}
	restartArm := d.restartArm
	wifiAt := d.wifiAt
	d.mu.Unlock()
	if (s.showSheet || s.showWifi) && now.Sub(wifiAt) > 5*time.Second && wifi.Available() {
		d.mu.Lock()
		d.wifiAt = now
		d.mu.Unlock()
		go d.refreshWifi()
	}
	if s.showSheet {
		s.sheet = d.gather(s, restartArm)
		// The category gather already took under the lock, rather than d.cat again: the sheet is
		// opened on a category from whatever goroutine took the tap or the voice command, and
		// reading it unlocked here is a race that would also let the frame disagree with itself.
		if s.sheet.cat == catSecurity {
			s.security = security.Get().State()
		}
		d.mu.Lock()
		demo := now.Before(d.demoUntil)
		d.mu.Unlock()
		if demo {
			s.sheet.name, s.sheet.wifi, s.sheet.address = "Kitchen", "HomeWiFi  ·  192.168.1.50", "192.168.1.50"
			if s.sheet.ipv6 != "" {
				s.sheet.ipv6 = "fd00::50"
			}
			s.sheet.wifiName, s.sheet.weather, s.sheet.demo = "HomeWiFi", "Home", true
			for i := range s.security.Keys {
				s.security.Keys[i] = "laptop"
			}
		}
		d.mu.Lock()
		if d.draft != nil && d.cat == catAlarms {
			c := *d.draft
			s.draft = &c
		}
		d.mu.Unlock()
	}
	s.streaming, s.listening = camstream.Watching(), babymon.Shown()
	s.camera, s.showCamera = home.Get().Camera()
	s.camera, s.showCamera = d.gateCamera(s.camera, s.showCamera, nightNow(now))
	s.cameraSound, s.cameraSoundLive = home.Get().CameraSoundOn(), home.Get().CameraSoundLive()
	if s.showCamera {
		s.talkOffered, s.talk = talkback.Offered(s.camera.Entity), talkback.Get().State()
		s.camButtons = d.camButtons.faces(s.camera.Entity, cameraButtonsFor(s.camera), now)
	}
	// Whether the idle screen wants to be what is playing. It is asked even when the page has been put
	// away, because the track is what brings it back, so the radio is read either way.
	music := d.nowPlaying()
	wants := (s.phase == "idle") && music
	d.mu.Lock()
	s.showDrawer, s.drawerTab, s.drawerScroll, s.drawerPick, s.pickScroll = d.drawer && !s.showSheet && !s.showCamera, d.drawerTab, d.drawerScroll, d.drawerPick, d.pickScroll
	// The apps list goes away for good, not only out of sight, once something covers it or nobody has
	// touched it for a while: left up, it would wait behind the lock for whoever taps it next.
	turn := s.phase == "listening" || s.phase == "thinking" || s.phase == "replying"
	if d.appsPop && (s.showSheet || s.showCamera || turn || now.Sub(d.appsPopAt) > appsPopFor) {
		d.appsPop, d.pickScroll = false, 0
	}
	s.appsPop = d.appsPop
	d.mu.Unlock()
	holdingNow := addonHoldingNow()
	d.mu.Lock()
	s.demo = now.Before(d.demoUntil)
	// A page Home Assistant asked for at night is shown on the night light, not under the red clock,
	// unless an add-on holds the screen.
	askedNight := !holdingNow && d.askedUp(now)
	s.redClock = d.nightGlow && config.Get().Screen.NightRed && !askedNight
	s.redStyle = config.Get().Screen.NightClockStyle
	s.redBrightness = nightBrightnessSet()
	s.nightInfo = s.redClock && config.Get().Screen.NightInfo
	s.nightAlarm = s.redClock && nightAlarmHere() && !config.Get().Screen.NoNightAlarm
	s.nightDim = d.nightGlow
	d.mu.Unlock()
	s.camtest = d.cameraTestView(now)
	s.qrscan = d.qrScanView(now)
	s.portal = d.portalViewAt(now)
	if s.showDrawer && s.drawerTab == drawerCameras {
		s.cameras = home.Get().Cameras()
	}
	if s.showDrawer && s.drawerTab == drawerCall {
		s.callees = phone.Get().Callees()
		d.mu.Lock()
		d.callees = s.callees
		d.mu.Unlock()
	}
	if (s.showDrawer && s.drawerTab == drawerTodo) || clockStyle() == styleShopping {
		// The drawer's to-do tab, and the shopping page, which is the tab's words as a home face.
		s.todo = todoSections()
	}
	if (s.showDrawer && s.drawerTab == drawerRadio) || wants {
		s.radio = home.Get().Radio()
		if s.radio.Followed {
			s.playing, s.paused = s.radio.Playing, s.radio.Paused
		}
	}
	if pending, fresh := d.musicPending(); wants && pending && fresh && !musicAudible() {
		// Music just chosen in the library and not yet playing: the page says it is starting, not the
		// song that was playing before.
		s.radio.Title, s.radio.Artist, s.radio.Now, s.radio.Chosen = "", "", "", tr("music")
		s.radio.Art, s.radio.Thumb, s.radio.Logo, s.radio.Followed = nil, nil, false, false
		s.playing, s.paused = false, false
	}
	d.quietAway(now, s.radio, music, wants, s.playing)
	s.nowPlaying = wants && !d.putAway(s.radio, wants, s.playing)
	// How a place chosen on Now Playing's bar would be sent (seekbar.go), worked out before d.mu: it
	// asks the player and the DLNA renderer, which have locks of their own.
	var musicRoute seekView
	if s.nowPlaying {
		pos, _ := home.TrackPosition(s.radio)
		musicRoute = musicSeekRoute(s.radio, s.paused, pos)
	}
	if wants && !s.nowPlaying && clockStyle() == styleMusic {
		// The music page has the song's bar too, and this is the frame it is the face on: the music
		// is on but Now Playing is put away, so the position is asked here, before d.mu like above.
		pos, _ := home.TrackPosition(s.radio)
		s.musicPosition = pos
		if !s.playing || s.paused {
			s.musicPosition.Rate = 0
		}
	}
	// What the volume slider sets, read before d.mu as the seek's way is.
	volTarget := nowPlayingVolume()
	d.mu.Lock()
	s.musicAway = d.away
	if wants {
		d.applyStripLocked(&s, now, d.wakeLight(now) > 0)
	}
	s.faved = d.favedKey != "" && d.favedKey == favKey(s.radio)
	if s.nowPlaying || s.strip {
		// Music Assistant's own word on the track, when it has one (star_ma.go).
		known, fav := d.maStarNow(s.radio, favKey(s.radio))
		if known {
			s.faved = fav
		}
		s.noStar = starless(s.radio, known)
		// The Library button, on the page and in the strip both.
		s.libraryWord = nowPlayingLibraryWord()
		s.queue = queueShown(s.libraryWord, s.radio)
		s.spoken, s.speed = d.spokenWord(s.radio, s.paused, now)
	}
	if s.nowPlaying {
		// The one place that asks for this device's Music Assistant player's shuffle and repeat: the page
		// that draws them, on a screen that is on.
		s.radio = home.Get().OwnModes(s.radio, on)
		s.lyric, s.hasLyric = home.Get().LyricNow(s.radio, now)
		s.modernMusic = config.Get().Screen.ModernNowPlaying && d.r.h >= d.r.s(380)
		pos, _ := home.TrackPosition(s.radio)
		// Both styles have the bar now, and it is one to seek on when what plays can be moved through
		// from here (seekbar.go).
		s.musicPosition = pos
		if !s.playing || s.paused {
			s.musicPosition.Rate = 0
		}
		s.musicSeek = d.seekShowLocked(musicRoute, s.musicPosition.Now(now), now)
		// Skip back and forward, where the track has a length and Music Assistant has it on a queue.
		s.seek = !s.spoken && pos.Dur > 0 && seekable(s.radio, s.paused)
	}
	d.showingPlaying, d.showingStrip, d.showingWord = s.nowPlaying, s.strip, playingWord(s) != ""
	d.showingPaused = s.paused
	d.showingModernMusic = s.modernMusic
	d.showingLibraryWord, d.showingQueue = s.libraryWord, s.queue
	d.showingModes, d.showingNoStar = s.modes(), s.noStar
	d.showingSpoken, d.showingSpeed, d.showingSeek = s.spoken, speedWord(s.speed), s.seek
	unfollow := d.volumeSliderSceneLocked(&s, now, volTarget)
	d.mu.Unlock()
	if unfollow {
		touch.Get().SetFollow(false)
	}
	if s.modernMusic {
		cover, _ := d.r.modernMusicLayout()
		s.radio.Thumb = d.musicCoverSized.of(s.radio.Thumb, cover.Dx(), cover.Dy())
	}
	if !s.modernMusic || s.showDrawer {
		s.radio.Art = d.artSized.of(s.radio.Art, d.r.w, d.r.h)
	}
	s.weather = home.Get().Weather()
	s.style = styleFactsFor(clockStyle(), now)
	s.style.named = d.styleName(now)
	d.calendarScene(&s, now)
	d.alertScene(&s, now)
	d.mu.Lock()
	s.showWeather = (s.phase == "idle" || s.phase == "lingering") && now.Before(d.weatherUntil)
	s.showRadar = s.showWeather && d.radar
	d.mu.Unlock()
	if s.showWeather {
		s.forecast = home.Get().Forecast()
		// Asked for while the forecast is up, so the rain map is there by the time its button is
		// pressed rather than starting then; it fetches only when due.
		s.radar = home.Get().Radar()
		if !s.showRadar {
			s.sky = skyNow(weatherNow(s.weather, s.forecast, s.now))
			s.sunRise, s.sunSet, s.sunOK, s.sunPlaced = d.sun.get(s.now)
		}
	}
	if !s.showRadar {
		s.radar = home.RadarView{}
	}

	// boring is the plain idle page — the same set of pages draw() checks before falling through to
	// bigClock/nowPlaying. Background mode rides along with it; Screensaver only takes over once it
	// has held for the configured wait, tracked by how long it has run continuously.
	d.castAsked(&s)
	d.castScene(&s, s.showSheet || ring.any() || s.callPageUp())
	d.addonScene(&s, now)
	d.deckScene(&s, now)
	d.customScene(&s, now)
	// A call drawn over the page leaves the page as it was: the dashboard, the photos, the
	// screensaver.
	d.dashScene(&s, s.showSheet || ring.any() || s.callPageUp() || s.showCast)
	boring := s.phase == "idle" && !s.callPageUp() && !ring.any() && !s.bt.Pairing &&
		!s.showWifi && !s.showSheet && !s.showCamera && !s.showRadar && !s.showWeather && !s.showCalendar && !s.showAlert && !s.nowPlaying &&
		!s.showDash && !s.showCast && !s.showDeck && s.custom.name == "" && s.addonPage == nil
	// A browser waiting to be let in is a page of its own, over whatever is on the screen: asking for
	// the setup page is done from the settings screen, so the answer has to reach somebody who is
	// still standing in it. It was set only on the idle page once, and the press could not be given
	// without leaving settings first.
	s.setupAsking = setup.Get().Waiting()
	// An offer of the house word is the same kind of page, behind a browser asking to be let in, and
	// takes of a word asked for there behind both.
	if !s.setupAsking {
		s.join = houseword.Get().Asking()
		s.setupAsking = s.join.Up()
	}
	if !s.setupAsking {
		s.takes = takes.Get().Card()
		s.setupAsking = s.takes.Up()
	}
	// What draw() puts over the page (a call, a ring, the PIN pad) leaves it undrawn, and so unanswerable.
	drawnPage := uint64(0)
	if s.setupAsking && !s.callPageUp() && !s.ring.any() && !s.pin.open {
		drawnPage = pageKey(s.takes, s.join)
	}
	d.pask.drawn(drawnPage, now)
	d.videoScene(&s, now)
	d.addonCovered(&s)
	d.castLatch(&s, cast.Get().AskID(), now) // after the scene says what is over the question
	d.portalLatch(&s, now)
	if s.showVideo {
		boring = false
	}
	// The announcement state is read every frame like the setup page's, for the same reason: the
	// drawer's button, the page an arriving one puts up and the line that says this microphone is
	// open all have to be right wherever the screen happens to be.
	s.announceReady = config.Get().Home.HouseWord != ""
	s.announceRecording = announce.Get().Recording()
	s.announcePeers = len(announce.Peers())
	s.announcement, s.showAnnouncement = announce.Get().Showing()
	s.reminder, s.showReminder = remind.Get().Showing()
	s.notification, s.showNotification = notify.Get().Card()
	d.gateNotice(&s, nightNow(now))
	if s.showNotification {
		s.notifyPulse = notifyPulse(s.notification, now)
	}
	d.followCriticalLight()
	s.popup, s.popupWaiting = d.popupUp(), d.popupsWaiting()
	if s.reminder.From != config.Get().Device.Name {
		s.reminderFrom = s.reminder.From
	}
	s.missed = missedNote(now, false)
	d.addonHeldSuppress(&s)
	if s.addonPage != nil {
		boring = false
	}

	// Asked before the photo is: a fade that ends while this frame is drawn still gets the frame after it,
	// which has the whole photo and its date and place (home.SlideshowCaptions).
	photoFading := home.Get().SlideshowTransitioning()
	if boring {
		s.sunrise, s.sunriseFace = d.wakeLight(now), config.Get().Alarms.SunriseFace
		// The weather art only where it will be seen: not under the night clock or the light before an
		// alarm, which take the whole screen, where composing it each second is work for nothing.
		artSeen := !s.redClock && s.sunrise == 0
		s.slideshow = d.bgSized.of(home.Get().SlideshowBackground(), d.r.w, d.r.h)
		if home.Get().SlideshowMode() == config.SlideshowBackground && artSeen {
			if art, fx := sceneArt(now, d.r.w, d.r.h); art != nil {
				s.slideshow, s.artFx = art, fx
			}
		}
		if s.slideshow == nil {
			s.slideshowTrouble = home.Get().SlideshowTrouble()
		} else if !home.Get().SlideshowArtActive() {
			s.slideshowCollageTitle = home.Get().SlideshowCollageTitle(screenLang())
		}
	} else if s.showDash && s.dashMode == config.DashboardDrawn {
		if p := skinPack(); p != nil && p.Background.Kind == "slideshow" {
			s.slideshow = d.bgSized.of(home.Get().SlideshowBackground(), d.r.w, d.r.h)
			if home.Get().SlideshowMode() == config.SlideshowBackground && !s.redClock {
				if art, _ := sceneArt(now, d.r.w, d.r.h); art != nil {
					s.slideshow = art
				}
			}
		}
	}
	wait := home.Get().SlideshowIdleTimeout()
	d.mu.Lock()
	// Whether the screensaver is up is only known further down; clockUp is finished there.
	d.clockUp = boring && s.sunrise == 0 && !s.redClock
	if !boring {
		d.slideshowIdleSince = time.Time{}
	} else if d.slideshowIdleSince.IsZero() || (s.cue != "" && now.Sub(d.slideshowIdleSince) < wait) {
		// A turn under a cue is somebody at the screen, as any turn is: the screensaver's wait starts
		// again from it. One already up stays up under the light, as any page under a cue does.
		d.slideshowIdleSince = now
	}
	idleSince := d.slideshowIdleSince
	d.mu.Unlock()
	// The clock's next-up card, only for a frame that draws the clock with an empty glance strip.
	if boring && s.sunrise == 0 && !s.redClock && len(s.glance) == 0 {
		s.nextUp = d.nextUp.card(s.style.style(), now)
	} else if boring && s.nightInfo && len(s.glance) == 0 {
		// The night clock with Night clock shows Next up and notifications: the card, whatever clock
		// style the day uses (night_info.go).
		s.nextUp = d.nextUp.card(nightInfoStyle, now)
	}
	if boring && !idleSince.IsZero() && now.Sub(idleSince) >= wait {
		s.slideshowScreensaver = d.saverSized.of(home.Get().SlideshowScreensaverPhoto(), d.r.w, d.r.h)
		if home.Get().SlideshowMode() == config.SlideshowScreensaver && !s.redClock && s.sunrise == 0 {
			if art, fx := sceneArt(now, d.r.w, d.r.h); art != nil {
				s.slideshowScreensaver, s.artFx = art, fx
			}
		}
		s.slideshowOverlay, s.slideshowClockAt = home.Get().SlideshowOverlay(), home.Get().SlideshowClockAt()
		s.saverWeather = home.Get().SlideshowWeather()
		if s.slideshowScreensaver != nil {
			if !home.Get().SlideshowArtActive() {
				s.slideshowCaptions = home.Get().SlideshowCaptions()
				s.slideshowCollageTitle = home.Get().SlideshowCollageTitle(screenLang())
			}
			if !home.Get().SlideshowArtInstead() {
				var whole time.Duration
				s.saverDone, whole, s.saverCountdown = home.Get().SlideshowTimeGone(now)
				s.saverStep = countdownStep(whole, d.r.w)
			}
		}
	}
	// The words over a photo that has just faded in, fading in themselves (words_fade.go).
	var wordsNext time.Duration
	if len(s.slideshowCaptions) > 0 || s.slideshowCollageTitle != "" {
		s.photoWordsShort, wordsNext = home.Get().SlideshowWords()
	}
	if s.photoWordsShort > 0 {
		defer func() { next = min(next, wordsNext) }()
	}
	// Only while the screensaver is what shows: under the red night clock or the light before an alarm
	// the photo is still picked but never drawn, and the countdown would redraw the night for nothing.
	if s.saverCountdown && !s.redClock && s.sunrise == 0 {
		// The line fills a step at a time; drawn only on the second it moved in jumps (#656).
		defer func() { next = min(next, s.saverStep) }()
	}
	// Under the screensaver the clock is not up, and a swipe is for its photos (#502). clockUp used to be
	// settled before the screensaver was looked for, so a swipe over the photos turned the clock style.
	d.mu.Lock()
	d.saverUp = s.slideshowScreensaver != nil && !home.Get().SlideshowArtInstead()
	d.clockUp = d.clockUp && s.slideshowScreensaver == nil
	d.mu.Unlock()
	// An add-on home face in the clock's place (addon_face.go), before its own card is suppressed.
	d.addonFaceScene(&s, boring && !s.nowPlaying, now)
	// The newest add-on card, on the clock or the night clock (addon_screen.go).
	d.addonCardScene(&s, boring && !s.nowPlaying && !s.strip)
	// Holds go to Home Assistant only on the plain clock: not over the screensaver, the light before an
	// alarm, the night clock, a card, an answer, an announcement or any page of its own.
	// When a real slideshow photo is up (screensaver or background), holds are also asked for so a
	// long press opens the hide sheet (photo_hide.go).
	photoUp := (s.slideshowScreensaver != nil || s.slideshow != nil) && !home.Get().SlideshowArtActive()
	// The sheet goes when anything that could not have opened over a photo comes up (photoHoldable):
	// an alert or a prompt is not drawn under it, nor its taps taken by it.
	s.photoHide = d.photoHideScene(now, boring && photoUp && !s.redClock && s.sunrise == 0 && s.addonFace == nil && !s.showDrawer && !d.overDashboard(&s) &&
		!s.setupAsking && !s.pin.open && !s.showNotification && !s.showReminder && s.popup == nil && !s.showAnnouncement &&
		!d.answerUp(now) && d.wakeLight(now) == 0)
	if s.photoHide != nil {
		// Drawn again when it times out, or a still photo would leave it up long past photoHideIdle.
		left := photoHideIdle - now.Sub(s.photoHide.opened) + 10*time.Millisecond
		defer func() { next = min(next, max(left, 0)) }()
	}
	d.recordHoldScene(s.announceRecording)
	d.clockHoldScene(plainClock(&s, boring) && s.addonFace == nil && s.photoHide == nil && !d.overDashboard(&s) && !d.answerUp(now) && d.wakeLight(now) == 0)
	d.photoHoldScene(photoHoldable(&s, boring) && !home.Get().SlideshowArtActive() && !d.overDashboard(&s) && !d.answerUp(now) && d.wakeLight(now) == 0)

	// The Call button is on the clock itself and only there: on any other page a tap where it would be
	// still does what that page does.
	s.callButton = callButton.Load() && hasMicrophone() && s.call.Phase == phone.Idle && s.phase == "idle" && !s.nowPlaying && !s.strip && !s.showWeather && !s.showCalendar && !s.showDeck && s.custom.name == "" && s.addonPage == nil && s.addonFace == nil &&
		s.sunrise == 0 && s.slideshowScreensaver == nil && !s.showDrawer && !s.showSheet
	d.mu.Lock()
	d.callShown = s.callButton
	d.mu.Unlock()

	cycleEligible := styleCycleEligible(&s, boring, d.answerUp(now))
	if d.styleCycleStep(now, cycleEligible) {
		d.wake()
	} else if wait, ok := d.styleCycleWait(cycleEligible); ok {
		defer func() { next = min(next, max(wait, 10*time.Millisecond)) }()
	}

	if s.videoHeld {
		// An add-on's stream before its first frame (at its start, or restarted by a seek): what the
		// panel shows (the add-on's page, or the last picture) stays rather than the loading page.
		// Its controls are not drawn while it is held: none of the last drawn ones answers a tap.
		d.r.zmu.Lock()
		d.r.videoZones = nil
		d.r.zmu.Unlock()
		d.r.seekBars.begin() // nor the bar to seek on
		d.r.seekBars.publish()
		d.answerShots()
		return videoHeldRecheck
	}
	if s.showVideo && s.videoLive && s.videoWaiting {
		// The waiting view: the kept picture with the controls over it (streamWaitLocked).
		d.r.draw(s)
		d.vp.forStream(s.video.ID, true) // the waiting view keeps the picture on the panel
		d.vp.still(d.dev, d.r.videoOver)
		d.deckDrawn = ""
		d.answerVideoShots()
		return videoWaitRecheck
	}
	if s.showVideo && s.videoLive {
		// The picture's own frames go to the panel (paintVideo); the canvas holds only the controls.
		d.r.draw(s)
		d.videoPainting, d.videoOver = true, d.r.videoOver
		d.vp.forStream(s.video.ID, s.videoKeep)
		d.deckDrawn = "" // the deck under it is drawn again once the video is gone
		d.answerVideoShots()
		return d.videoNext(now)
	}
	if d.panelOwned() && !s.showVideo {
		// An add-on still owns the panel (its stream ended mid-frame, before or after
		// ResumePanelFromVideo ran): leave the panel untouched rather than flashing TECHO5's
		// clock or dashboard onto techo5-gpu. Use panelOwned rather than panelActive so a
		// top-edge swipe exit paints the reclaimed screen while the finger is still swallowed.
		// While the panel is still the video's (a seek's restart on its way), its last frame stays
		// for the waiting view (streamWaitLocked); it goes at the hand-back (handBack).
		if !d.panelVideoSuspended() {
			d.dropVideoFrame()
		}
		d.answerShots()
		return 250 * time.Millisecond
	}
	if !s.showVideo && !s.video.Active() {
		// Kept while the video is only covered: uncovered, paused, the frame it stopped on is put back.
		d.dropVideoFrame()
	}
	d.pressScene(&s, now)
	// PANEL PORTRAIT SEAM: a Panel stood on end draws this frame on its band or, for a tall dashboard
	// (streamed or Tessera), on the whole of it; when that changes the frame is made again for the new
	// size. Never true elsewhere.
	if d.portraitAim(&s) {
		return 0
	}
	key := deckFrameKey(s, ring.any(), call.Phase != phone.Idle)
	if key == "" {
		key = customFrameKey(s, ring.any(), call.Phase != phone.Idle)
	}
	if rainbowHere(s) && d.r.rainbow.Busy() {
		key = "" // the Rainbow light still going out over the deck, or its card going away
	}
	if key != "" && key == d.deckDrawn {
		// The deck as it was last drawn, and nothing over it: drawing it again would only cost.
		d.answerShots()
		return 2 * time.Second
	} else {
		d.deckDrawn = key
	}
	// The plain clock as the last frame that drew it whole, and nothing woke the loop since: a frame
	// that only moves the weather art's rain or snow lays it over the frame kept then (skyAgain), and
	// one with nothing moving is not drawn at all. Whole again at least every artStep, when the art's
	// clouds move on anyway, so nothing the key misses stays wrong for longer than that.
	// The key is worked out once a second: it is the whole scene printed, which a Skylight takes about
	// 9 ms over, too much for each of the sky's eight frames a second. Within the second, what wakes
	// the loop draws whole anyway, and nothing else the key holds changes faster than the second.
	ckey := ""
	if d.clockUp && !d.poked {
		if now.Unix() != d.clockKeyAt {
			d.clockKey, d.clockKeyAt = clockFrameKey(s), now.Unix()
		}
		ckey = d.clockKey
		if rainbowHere(s) && d.r.rainbow.Busy() {
			ckey = "" // Rainbow's light still going out over the clock
		}
	} else {
		d.clockKeyAt = 0
	}
	// The page as the last frame drew it whole, but for its lines too long for their room, sliding: only
	// the lines move (marquee.go). The clock knows its page is the same by its key, for as long as it
	// keeps a frame (artStep); any other (Now Playing) by nothing having woken the loop since, within the
	// second the page was drawn in, and before the page's own next frame.
	if alone, kept := d.linesAlone(marqMay, ckey, now, d.dev); alone {
		if ok, moved := d.r.marqueeAgain(now); ok {
			d.marqMay = true
			if moved {
				if err := d.dev.Present(); err != nil {
					slog.Warn("presenting the frame failed", "err", err)
				}
			}
			d.answerShots()
			return d.linesWait(kept, d.r.marq.next)
		}
	}
	if d.clockKept(ckey, now, d.dev) {
		if !d.r.skyKept {
			d.answerShots()
			d.calmNext = time.Until(now.Truncate(idleFrame).Add(idleFrame))
			return d.calmNext
		}
		if d.r.skyAgain(s) {
			if err := d.dev.Present(); err != nil {
				slog.Warn("presenting the frame failed", "err", err)
			}
			d.answerShots()
			d.calmNext = skyPace(artFxFrame, time.Since(began))
			return d.calmNext
		}
	}
	// A dashboard's picture with the weather over it, or fading, nothing else moving (clockCalm: no cue's
	// light, no Rainbow, no add-on's pictures) and nothing woke the loop: only that moves, until the second
	// is over and the page is drawn whole again.
	drawing := time.Now()
	if wordsMay && (len(s.slideshowCaptions) > 0 || s.slideshowCollageTitle != "") && !skyCovered(s) && !d.poked && now.Unix() == d.wordsWholeAt && !d.dev.Wants() && d.r.wordsAgain(s.photoWordsShort, s.slideshowScreensaver, now.Unix()) {
		d.wordsMay = s.photoWordsShort > 0
		if err := d.dev.Present(); err != nil {
			slog.Warn("presenting the frame failed", "err", err)
		}
		d.answerShots()
		return time.Until(now.Truncate(idleFrame).Add(idleFrame))
	}
	if s.showDash && !d.poked && d.clockCalm && now.Unix() == d.picWholeAt && !d.dev.Wants() && d.r.picturesAgain(s.now, func() { d.r.dashHandle(s) }) {
		drawn := time.Since(drawing)
		if err := d.dev.Present(); err != nil {
			slog.Warn("presenting the frame failed", "err", err)
		}
		d.fadeFrame(true, true, began, drawn)
		d.answerShots()
		return d.dashNext(s, now, began, false)
	}
	d.picWholeAt = now.Unix()
	d.clockDrawn, d.clockDrawnAt = ckey, now
	d.r.draw(s)
	drawn := time.Since(drawing)
	if !d.r.plainDrawn {
		d.clockDrawn = "" // something drew instead of the clock: its frames are not the clock's to keep
	}
	d.r.marqueeSettle()
	if d.r.marq.settled && !d.r.skyKept {
		// The next frames move only the sliding lines (marqueeAgain), as each pixel comes due. Not under
		// the sky kept in front of the clock (skyAgain), whose frames would put back the lines' old place.
		d.r.marq.quick()
		d.marqMay, d.marqDrew, d.marqWhole = true, true, now
	}
	beside := false // something of a turn moves over the page: only whole frames move it
	if every, ok := d.r.packOverEvery(s); ok {
		beside = true
		// An add-on's pictures over the page, as fast as their frames play (render_pack_over.go). Set
		// first so that it runs last: the cue's or rainbow's faster pace still counts, but never below
		// the rest a slow frame of the pack has earned.
		defer func() { next = packPace(next, every, time.Since(began)) }()
	}
	if light, _ := cueOver(s); light && cueLit(s.cue) {
		// The cue's light breathes and runs over whatever page is up; a page that moves faster (a
		// photo changing, rain falling) keeps its own pace.
		beside = true
		defer func() { next = min(next, cueFrame) }()
	}
	if rainbowHere(s) && d.r.rainbow.Busy() {
		// Rainbow moves at the turn screens' pace, and on after the turn while its light goes out. The
		// pace is from one frame's start to the next's: a frame that took most of it waits only for
		// the rest, and one that took all of it waits only long enough to let the rest of the device
		// have the processor for a moment.
		beside = true
		defer func() { next = min(next, max(rainbowFrame-time.Since(began), rainbowBreath)) }()
	}
	if s.photoWordsShort > 0 && s.slideshowScreensaver != nil && s.phase == "idle" && !beside && !s.saverCountdown && !skyCovered(s) && !d.r.artDrawn {
		// Nothing but the words over the photo moves until the clock does (words_fade.go). Something over the
		// page may go by itself within the second, so with it the frames are drawn whole.
		d.r.wordsSettle()
		d.wordsMay, d.wordsWholeAt = d.r.wordsFade.alone, now.Unix()
	}
	d.shotPlain = s.redClockFace() || d.r.marked
	unskinned(d.dev, d.shotPlain)
	if err := d.dev.Present(); err != nil {
		slog.Warn("presenting the frame failed", "err", err)
	}
	d.fadeFrame(s.showDash, false, began, drawn)
	d.answerShots()
	if s.updateActive {
		return 250 * time.Millisecond
	}
	if d.r.flipBusy(time.Now()) {
		// A card is flipping: the night's flip clock, or the Flip clock style. Paced from one frame's
		// start to the next's, as Rainbow is, so a frame that took a while does not also hold back
		// the next one.
		return max(flipFrame-time.Since(began), rainbowBreath)
	}
	if s.showCamera && stillOnly(s.camera) {
		return time.Until(time.Now().Truncate(idleFrame).Add(idleFrame)) // its picture arriving wakes the loop itself
	}
	if s.showCamera {
		return 250 * time.Millisecond // frames arrive as they are fetched; this keeps up
	}
	if s.showCast {
		return time.Second // a frame wakes it as it arrives
	}
	if s.showDash {
		return d.dashNext(s, now, began, beside)
	}
	if ring.any() || call.Phase != phone.Idle {
		return 500 * time.Millisecond
	}
	if s.notifyPulse > 0 {
		return pulseFrame // a critical notification's card pulses while it rings
	}
	if s.bt.Pairing || s.showSheet || s.showWifi || s.showDrawer {
		return 500 * time.Millisecond
	}
	if s.custom.name != "" {
		return customNext(s)
	}
	if s.showRadar && len(s.radar.Frames) > 1 {
		return radarStep
	}
	if s.showWeather && s.sky != fxNone && !s.setupAsking {
		if wait := fxPace(s.sky, now); wait > 0 && wait < idleFrame {
			return skyPace(wait, time.Since(began))
		}
	}
	if d.r.artDrawn {
		d.calmNext = skyPace(artFxFrame, time.Since(began)) // rain or snow is falling over the weather art on the screen
		return d.calmNext
	}
	if (s.slideshow != nil || s.slideshowScreensaver != nil) && (photoFading || home.Get().SlideshowTransitioning()) {
		return home.SlideshowFrame
	}
	if turnShown(s) && !(s.phase == "lingering" && s.eq.quiet && faceSettled(s.eq) && turnPackSettled(s.eq, s.failed != "", s.now)) {
		if every, ok := turnPackEvery(s.eq.style); ok {
			return turnPace(every, time.Since(began)) // an add-on's look, as fast as its frames play
		}
		if s.eq.wave || s.eq.style == "orb" || s.eq.style == "face" {
			return waveFrame // ten a second: the orb and the face are soft and need no more
		}
		return eqFrame // the bars are moving
	}
	if s.showWeather || s.nowPlaying {
		wait := time.Until(now.Truncate(idleFrame).Add(idleFrame))
		if s.hasLyric && s.lyric.In > 0 && s.lyric.In < wait {
			wait = s.lyric.In + 20*time.Millisecond // the next line, as it is sung
		}
		return wait
	}
	if (s.phase == "idle" || s.phase == "lingering") && !s.showVolume {
		if d.r.c64Drawn {
			// The cursor blinks (skin_c64.go), on the same grid of Unix milliseconds its phase is read on.
			return c64Blink - time.Duration(now.UnixMilli()%c64Blink.Milliseconds())*time.Millisecond
		}
		// On the next whole second, so the clock changes when the second does.
		d.calmNext = time.Until(now.Truncate(idleFrame).Add(idleFrame))
		return d.calmNext
	}
	return activeFrame
}

// dashNext is the wait before the dashboard's next frame, after one that began at began. With something
// beside its pictures moving, the next frame is whole however soon it is (calmNext): one that drew the
// pictures alone would leave that standing.
func (d *Display) dashNext(s scene, now, began time.Time, beside bool) time.Duration {
	if wait, ok := d.r.picSky.next(time.Since(began), beside); ok {
		if !beside {
			d.calmNext = wait
		}
		return wait
	}
	if len(nowPlayingTimers(s)) > 0 {
		return time.Until(now.Truncate(idleFrame).Add(idleFrame)) // the timers' chip counts, a second at a time
	}
	return time.Second // a streamed picture wakes it as it arrives
}

// reviewAnswerGesture turns the pages of a finished Classic answer with more than one, by what the last
// frame drew, and starts its time on the screen again, so it does not go away while it is read. Swipes
// in from the sides are still the drawer's and the dashboard's.
func (d *Display) reviewAnswerGesture(g touch.Gesture, now time.Time) bool {
	if g.Kind != touch.SwipeLeft && g.Kind != touch.SwipeRight {
		return false
	}
	if d.r == nil || !d.answerUp(now) || g.X < d.r.drawerEdge() || g.X >= d.r.w-d.r.drawerEdge() {
		return false
	}
	pages, at := int(d.r.reviewPages.Load()), int(d.r.reviewAt.Load())
	if pages <= 1 {
		return false
	}
	d.mu.Lock()
	if d.view.Phase != "idle" || d.quiet || now.Before(d.weatherUntil) || now.Sub(d.viewAt) >= linger() {
		d.mu.Unlock()
		return false
	}
	step := 1
	if g.Kind == touch.SwipeRight {
		step = -1
	}
	if d.reviewPage > 0 {
		at = d.reviewPage // a second swipe before the first is drawn
	}
	d.reviewPage = max(1, min(at+step, pages))
	d.viewAt = now
	d.mu.Unlock()
	d.wake()
	return true
}
