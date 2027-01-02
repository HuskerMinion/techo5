//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/remind"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
	"github.com/HuskerMinion/techo5/echod/internal/feature/takes"
	"github.com/HuskerMinion/techo5/echod/internal/feature/talkback"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/rainbow"
)

// The palette (walnut ground, amber accent, cream text, dim text, ember rules) is in sheet_widgets.go,
// shared with the Spot's settings screen; the theme in force sets it.

// shade is a translucent strip for text over a picture.
var shade = color.RGBA{0x00, 0x00, 0x00, 0x90}

// scene is one frame's worth of facts.
type scene struct {
	// notifyPulse is how strongly a ringing critical notification's card pulses red (notifyPulse), 0
	// for none.
	notifyPulse float64

	streaming bool // the camera is being streamed (feature/camstream)
	listening bool // the room is being listened to in a browser (feature/babymon)

	now        time.Time
	phase      string     // idle, listening, thinking, replying, lingering
	eq         *eqView    // a turn's bars, when turns are drawn as the equalizer
	cue        string     // a turn's phase, when turns are a cue over the page and phase is idle (turn_cue.go)
	turnOver   bool       // a page-replacing turn screen drawn over an add-on's page opened during this turn (turn_cue.go)
	longer     longerView // longer listening under way, its sign (turn_longer.go)
	heard      string
	reply      string
	failed     string  // why the request failed, while its line lingers in the answer's place (turn_failed.go)
	said       float64 // how much of the reply the voice has said, 0 to 1 (voice.Spoken)
	reviewPage int     // the finished Classic answer's page to show, from 1; 0 is the one the voice ended on
	since      time.Time
	playing    bool
	paused     bool
	muted      bool
	// unlitMute is a mute on that no mute light shows: the software mute on a Show whose red light is
	// the button's latch alone (mute.UnlitMute). Show Microphone off never takes the pill away for it
	// (micOffSaid).
	unlitMute bool
	// linkDown is what the device has lost, for the header to say: its Wi-Fi or Home Assistant
	// (link_status.go). Empty while it has both.
	linkDown string
	// addonListening is an add-on receiving room audio right now (mic1, addon_mic.go), shown as a
	// small mark in the header's pill whenever the microphones are not muted.
	addonListening bool

	// glance is the glance strip's chips (feature/home/glance.go), drawn at the foot of the clock page.
	glance []home.Chip

	// volume is shown while it moves: the step out of media.VolumeSteps.
	volume     int
	showVolume bool
	// volumeOf is the top of volume: this device's steps, or 100 for a followed player's percentage.
	volumeOf int
	// volSlider is the volume slider over Now Playing (volume_slider_show.go).
	volSlider volumeSliderView

	// update is the native firmware update dialog, shown above the current page.
	updateActive   bool
	updateProgress float32
	updatePhase    string
	updateTarget   string
	updateMessage  string

	// The dashboard page, drawn instead of the clock while showDash is set: how it is shown, and
	// when streamed, what arrived.
	showDash    bool
	showCast    bool // a phone is casting to the screen (cast.go)
	showCastAsk bool // and the page is the question about a phone waiting to be accepted, for the tap's latch (castLatch)
	dashHide    bool // the Show dashboard handle setting is off: no bar on the edge (#564)
	dashAsked   bool // the dashboard a tap on the night screen opened (dashNight): shown over the night clock
	dashMode    config.DashboardMode
	dash        dashboard.View
	dashKbd     dashKeyboard // the keyboard over the streamed page, while a field on it has focus
	drawn       dashboard.Drawn
	picFx       skyFx // the weather over its pictures that ask for it (picture_weather.go)
	dashScroll  int
	dashAdjust  dashAdjusting         // a level a finger is sliding
	dashTiles   string                // the Dashboard tiles setting: "", "large" or "fill"
	dashLayout  string                // the Dashboard tile layout setting: "" or "below"
	dashColor   *dashboard.LightColor // the color sheet over the page, while it is up
	dashMedia   *mediaView            // the media sheet over the page, while it is up
	dashClimate *climateView          // the thermostat sheet over the page, while it is up
	dashFan     *fanView              // the fan sheet over the page, while it is up
	dashAlarm   *alarmView            // the alarm sheet over the page, while it is up
	dashVacuum  *vacuumView           // the vacuum sheet over the Tessera page, while it is up
	dashLibrary *libraryView          // the music library over the page, while it is up
	// The Tessera layout, when that is the dashboard: whether Tessera screen is on, and the page shown.
	tessera  tessera.View
	tessOn   bool
	tessPage int

	// bt is the Bluetooth audio state: the pairing page replaces everything while it is on, and a
	// connected device is named in the footer.
	bt btaudio.State

	// sheet is the settings sheet, drawn instead of everything else while showSheet is set.
	showSheet bool
	sheet     settings
	// security feeds the settings screen's Privacy & Security card.
	security security.State

	// call is the phone: while one rings, is placed or is up, its page is over everything. atDoor is
	// the doorbell pressed during it, which the call's page says rather than ringing (feature/doorbell).
	// callBar is how the call is drawn over the page instead, by Call screen (render_callbar.go).
	call    phone.State
	atDoor  bool
	callBar callBarStyle

	// ring is a timer or an alarm sounding: the ringing page is over everything. snooze is its length.
	ring   ringState
	snooze int

	// alarms feeds the Alarms card and the next alarm on the clock; draft is the editor's alarm, when
	// one is open. timers are the running timers, soonest first.
	alarms alarm.View
	draft  *alarmDraft
	timers []timer.Countdown

	// showWifi is the Wi-Fi pages, over everything but pairing.
	showWifi bool
	wifi     wifiState

	// camtest is the camera test page while it is up (camtest_page.go), over the settings and
	// everything under them.
	camtest *camTestView

	// qrscan is the QR scan while it is up (qrscan_page.go), over everything but a call.
	qrscan *qrScanView

	// portal is the sign-in page of a hotel's or guest network while it is up (portal_page.go), over
	// everything but a call, a ring, the PIN pad and the setup page's questions.
	portal *portalView

	// radio feeds the drawer's Radio side and the now-playing screen; weather is on the clock when known.
	radio   home.Radio
	weather home.Weather

	// showWeather is the forecast page, for a while after a weather question; nowPlaying is the
	// idle screen while the radio plays or sits paused.
	showWeather bool
	forecast    forecastDays
	// showRadar is the rain map in place of the forecast.
	showRadar     bool
	radar         home.RadarView
	nowPlaying    bool
	modernMusic   bool
	musicPosition media.Position
	// musicSeek is how a place chosen on the page's bar is sent, if it can be (seekbar.go).
	musicSeek seekView

	// showDrawer is Cameras and Radio, in from the right over the idle page: drawerTab is which,
	// drawerScroll how far its list is scrolled, drawerPick a list of choices open over it, and
	// pickScroll how far that list is scrolled.
	showDrawer   bool
	drawerTab    int
	drawerScroll int
	drawerPick   string
	// appsPop draws a panel's apps list over the page (tablet_apps_panel.go).
	appsPop    bool
	pickScroll int

	// popup is an event popped up over the screen (calendar_popup.go).
	popup *hass.Event
	// popupWaiting is how many more events' pop-ups are due and waiting for the one up to go.
	popupWaiting int

	// nextUp is the clock's next event, when one is coming up and the switch is on (render_nextup.go).
	nextUp *nextUpCard
	// nightDim is the screen turned down to the night light: the card drops its filled accent.
	nightDim bool

	// showCalendar is the calendar page, cal what it shows (render_calendar.go).
	showCalendar bool

	// showDeck is the deck page, deck what it shows (render_deck.go).
	showDeck bool
	custom   customView // a custom screen, when custom.name is set (custom_screens.go)
	// addonPage is an add-on's page, when one is up and nothing more pressing is; addonFace is an
	// add-on's page drawn in the clock's place as the home screen (face1); addonCard the newest
	// add-on's card over the clock or the night clock (addon_screen.go).
	addonPage *addonPageView
	addonFace *addonFaceView
	addonCard *addonCardView
	deck      deckView

	// alerts are the weather alerts at home and nearby (the clock's badge, the rain map's pills and
	// outlines); showAlert is the alert page, on alertIdx of them, scrolled alertScroll lines (alerts.go).
	alerts      home.AlertView
	showAlert   bool
	alertIdx    int
	alertScroll int
	cal         calendarView

	// redClock is the night light as the red clock alone, in redStyle at redBrightness (render_night.go).
	redClock      bool
	redStyle      string
	redBrightness int
	// nightInfo adds the Next up card, the glance chips and a notification to the red clock, drawn in the
	// night's palette (render_night_info.go).
	nightInfo bool
	// nightAlarm adds the next alarm under the red clock, on an Echo Show 5 or Show 8 (night_alarm.go).
	nightAlarm bool

	// demo puts placeholders in for the owner's details, for screenshots that will be published.
	demo bool

	// showCamera is a live camera view, over everything but the sheet; cameras feeds the drawer.
	showCamera bool
	camera     home.CameraView

	// cameraSound is whether that view has a sound of its own at all, which is when its control is drawn;
	// cameraSoundLive is whether that sound is playing or on its way, which is what the control says: Mute
	// while it is, and Unmute when it is not. Drawn for both, because a sound that is not playing has to
	// be askable-for from the screen — muting it must not be a door that only closes.
	cameraSound     bool
	cameraSoundLive bool
	cameras         []config.Camera

	// notification is a notification of words from Home Assistant (feature/notify), with
	// showNotification saying one is up; a picture notification is the camera page instead.
	notification     notify.Notification
	showNotification bool

	// talkOffered is whether that view has Talk (feature/talkback), and talk is where a talk is.
	talkOffered bool
	talk        talkback.State

	// camButtons are that view's action buttons as this frame draws them (camera_buttons.go).
	camButtons []camButtonFace

	// callees are who the drawer's Call tab offers; callButton is the clock's Call button showing.
	callees    []phone.Callee
	callButton bool

	// todo are the lists the drawer's To-do tab shows (todo.go).
	todo []todoSection

	// sky is the forecast page's weather moving (weatherfx.go), fxNone for a still one; sunRise,
	// sunSet, sunOK and sunPlaced are today's sun times and whether home's place is known, for its
	// warm sunrise and sunset tint.
	sky             skyFx
	sunRise, sunSet time.Time
	sunOK           bool
	sunPlaced       bool

	// slideshow is Background mode's current photo, drawn under the idle clock in place of the
	// flat background; nil off that mode or before a first photo arrives.
	slideshow *image.RGBA

	// slideshowScreensaver is Screensaver mode's current photo, taking the whole screen once set
	// (the idle wait has already been checked); slideshowOverlay is its clock/date size.
	slideshowScreensaver *image.RGBA
	slideshowOverlay     string
	// slideshowClockAt is where the clock sits (config.Slideshow.OverlayAt); the photo's date and place go to
	// the other side (#573).
	slideshowClockAt string
	// slideshowCaptions are when and where the screensaver's photos were taken, to write over them.
	slideshowCaptions []home.PhotoCaption
	// slideshowCollageTitle is the "On this day · 2018 · 2015" strip for a memories collage.
	slideshowCollageTitle string
	// photoWordsShort is how far short of there slideshowCaptions and slideshowCollageTitle are, in 256ths,
	// while they fade in (words_fade.go); 0 when they are there.
	photoWordsShort int
	// photoHide is the long-press hide sheet over a slideshow photo (photo_hide.go).
	photoHide *photoHideView
	// saverWeather puts the weather with the screensaver's clock (#502).
	saverWeather bool
	// saverCountdown draws how much of the photo's time has gone, saverDone of it (#656).
	saverCountdown bool
	saverDone      float64
	// saverStep is how often the countdown has moved far enough to be drawn again (countdownStep).
	saverStep time.Duration

	// slideshowTrouble is why the slideshow has no photo, once it has given up looking; it sits in
	// the footer so a folder that went away is visible rather than silently retried.
	slideshowTrouble string

	// missed is a ring that fell due while the device could not sound it, said in the footer.
	missed string

	// strip is the music in a strip at the foot of the clock page, rather than on its own page; faved
	// is the star having been pressed for what is playing.
	strip bool
	faved bool
	// noStar leaves the star off Now Playing (starless).
	noStar bool
	// musicAway is the music's page put away, so that the footer's word for it is the way back to it
	// (Display.gesture): a press shows on the word only then.
	musicAway bool
	// libraryWord is the word on the Now Playing page's Library button, back to the music library;
	// empty for no button (no Music Assistant set up).
	libraryWord string
	// queue is the Queue button beside the star: Library is there and what plays is Music Assistant's
	// (queueShown).
	queue bool
	// spoken is an audiobook or a podcast episode playing, as Music Assistant says (listening.go): the
	// page's back and forward go 30 seconds, and Now Playing has its speed, as fast as speed.
	spoken bool
	speed  float64
	// seek is a song, an episode or a stream with a length that Music Assistant can move through, which
	// is not spoken word (that has back and forward in the transport row): Now Playing has buttons to
	// go back seekBack seconds and forward seekForward (listening.go).
	seek bool

	// pin is the settings lock's PIN pad (pin.go), drawn over everything but a call or a ring while open.
	pin pinView

	// lyric is the words of the song on the full now-playing page, when hasLyric (home/lyrics.go).
	lyric    home.Lyric
	hasLyric bool

	// announceReady is whether this house has a word set, without which announcements go nowhere;
	// announceRecording whether this device has its microphone open for one now; announcePeers how
	// many other devices are listening for them.
	announceReady     bool
	announceRecording bool
	announcePeers     int

	// announcement is one that arrived and is still being shown, with showAnnouncement saying so.
	announcement     announce.Message
	showAnnouncement bool

	// reminder is one going off, with showReminder saying so; reminderFrom is the device it was set
	// on when that was another one, and empty for this device's own.
	reminder     remind.Reminder
	showReminder bool
	reminderFrom string

	// setupAsking is the setup page asking something of whoever is at the device: a browser waiting to
	// be let in, or takes of a word to start or a recording of them running (takes, when nobody is
	// waiting to be let in). It is said on the screen so that a request for a press is never something
	// only the browser knows about. join is an offer of the house word waiting for an answer here
	// (feature/houseword), when no browser is waiting to be let in.
	setupAsking bool
	takes       takes.Card
	join        houseword.Ask

	// sunrise is how far the light before an alarm has come, 0 to 1, and sunriseFace whether the sun
	// is drawn with a face on it.
	sunrise     float64
	sunriseFace bool

	// style is what the clock style in force shows beyond the time (clock_style.go).
	style styleFacts

	// artFx is the weather moving over the weather art, when the slideshow shows it (weather_art.go).
	artFx skyFx

	// video is the video player (feature/video); showVideo is its page, over everything but what covers
	// it (videoCovered), and videoLive that page with its picture coming, when only its controls are
	// drawn on the canvas; videoControls is the controls being up. showVideoAsk is the question about a
	// DLNA video, videoAsk what it asks (render_video.go). videoSkip is a back and a forward on the
	// controls, for a DLNA video whose controller is listening for them (dlna.VideoSkippable), and
	// videoSeek the bar over them, for a video somebody can move through (seekbar.go). videoFit is the
	// button for the way the picture takes the screen, for a video the player can start again where it
	// is (videoFittableNow).
	video     video.State
	showVideo bool
	videoLive bool
	// videoHeld is an add-on's stream restarting (a seek from the controls) whose first frame has not
	// come yet, over the picture the stream before it left: the frame loop leaves the panel as it is.
	videoHeld     bool
	videoKeep     bool // the painter puts no black up for it before its first frame (streamHeldLocked)
	videoWaiting  bool // the waiting view of an add-on's video after a seek (streamWaitLocked)
	videoControls bool
	videoSkip     bool
	videoSeek     seekView
	videoFit      bool
	showVideoAsk  bool
	videoAsk      videoAsk

	// press is the finger a press is shown under, while there is one (press.go).
	press pressView
}

// renderer draws scenes onto one canvas. Faces are made once: parsing a font is cheap, but
// building a face at each size is not something to do per frame.
type renderer struct {
	// under is the page kept under the drawer (under_drawer.go), underDimmed whether the frame under
	// way has it put back dimmed already, and drawerUnder the drawer's copy of the frame before its rows.
	under       underKept
	underDimmed bool
	drawerUnder []byte
	// drawerHead is the drawer's frame before its rows, kept while the page under it is (drawerHead).
	drawerHead drawerHeadKept
	// sheetFrames counts the settings screens drawn, under zmu, for a held stepper to tell a frame
	// drawn since its step from one that was under way already (zoneFrameAt). The Show's alone: the
	// Spot's settings have no held stepper.
	sheetFrames uint64
	// appsDrawn is whether the last frame drew a panel's apps list (apps_pop.go): only then do fingers go
	// to it, since a page drawn instead of it (a camera, an alert, a turn) is what they are for. It is
	// the last finished frame's, published as the frame ends: a tap while the next frame is still being
	// drawn finds the list the screen shows (appsNext).
	appsDrawn atomic.Bool
	// appsNext is whether the frame being drawn has drawn the list, published to appsDrawn when it is done.
	appsNext bool
	// reviewPages is how many pages the finished Classic answer in the last frame has, 0 with none, and
	// reviewAt the one it shows, from 1. The Next ones are the frame being drawn's.
	reviewPages, reviewAt         atomic.Int32
	reviewPagesNext, reviewAtNext int

	nightBuf     *image.RGBA // the night layer kept between frames (nightLayerFor)
	bands        bandPaints  // the paints of the drawn dashboard's bands after the first (paint_bands.go)
	paint                    // the canvas, its size, and the settings screen's tap zones
	climateParts             // the thermostat sheet's, where it was last drawn (climate_sheet.go)
	fanParts                 // the fan sheet's, where it was last drawn (fan_sheet.go)
	alarmParts               // the alarm sheet's, where it was last drawn (alarm_sheet.go)
	vacuumParts              // the vacuum sheet's, where it was last drawn (vacuum_sheet.go)

	// marq is the playing page's lines too long for their room, sliding (marquee.go).
	marq marquees

	// portalPill is where the header's pill said the network wants a sign-in, in the last frame that drew
	// it (portal_page.go): a tap there brings the notice back.
	portalPillMu sync.Mutex
	portalPill   image.Rectangle
	// secrets is where the last frame showed the hotspot's password and code, covered in screenshots.
	secrets  []image.Rectangle
	libParts // the music library's, where it was last drawn (library_sheet.go)
	// glow is the Glow style's images, kept between frames (glow.go).
	glow glowBuffers
	// nixie is the Nixie style's tubes, kept between frames (nixie.go).
	nixie nixieTubes
	// figures is the Stack and Overlap styles' figures, likewise (figures.go).
	figures figureShapes

	// flip is the flip clock's cards, at night or as a day style: what they show, and a flip under
	// way; ink is what the LED and flip clocks are drawn in for the frame in hand.
	flip flipState
	ink  clockInk
	// flipPics is the flip clock's card faces and hinges, each drawn once and kept (flipKept).
	flipPics map[flipKey]*image.RGBA
	// cornered is whether the day style in hand is drawn small in a corner at the foot (Clock
	// position), for the frame in hand.
	cornered bool
	// footTop is the top of the clock drawn at the foot in the frame in hand that keeps its place there
	// (the compact clock, a style's small version), for a line card to sit just above it; 0 for none.
	footTop int
	// lcarsDrawn is whether LCARS's frame, its top bar included, was drawn in the frame in hand: only
	// around the home clock (lcarsFrame).
	lcarsDrawn bool

	// addon is the add-on page's and card's layouts, and where they were last drawn (addon_screen.go);
	// cardUp is a styled clock drawn this frame over one by day, whose box is short for it (render_styles.go).
	addon  addonDrawn
	cardUp bool

	// deckZones are the deck's buttons where they were last drawn, in order, read by the touch
	// goroutine under zmu (render_deck.go).
	deckZones []image.Rectangle
	// deckClose is the deck's way back to the clock where it was last drawn, as wide as the foot is
	// tall and more: a tap there puts the deck away.
	deckClose image.Rectangle

	// videoZones are the video page's controls where they were last drawn, under zmu, and videoOver
	// what of the canvas goes over the picture (render_video.go).
	videoZones []videoZone
	videoOver  image.Rectangle
	// seekBars is the bar to seek on that a page drew, the video's or Now Playing's (seekbar.go).
	seekBars seekBars

	// callBarAt and hangAt are the call over the page and its Hang up where they were last drawn, under
	// zmu, and empty when the frame drew none (render_callbar.go).
	callBarAt, hangAt image.Rectangle
	// callBarNext and hangNext are the same for the frame being drawn, published when it is done.
	callBarNext, hangNext image.Rectangle

	// styleFaces are the clock styles' faces, made as they are first needed (render_styles.go).
	styleFaces map[styleFaceKey]font.Face
	// calCapped are the faces the month and the week are drawn in above calendarMost, made for the
	// font calCappedFor (calendar_cap.go).
	calCapped    *faceSet
	calCappedFor fontKey

	// washed is the weather art with its wash on, kept for the frames drawn in the same second;
	// artDrawn is weather moving over the art in the frame last drawn, which wants the next one soon.
	washed   washedArt
	artDrawn bool

	// skyLast is a frame whose rain or snow over the weather art goes on last, over the page (skyOver);
	// skyKept is the frame last drawn having kept in skyUnder what it was before the sky went on, so
	// the frames between that only move the sky lay it again over that, and draw nothing else.
	skyLast  bool
	skyKept  bool
	skyUnder *image.RGBA
	// plainDrawn is the frame last drawn having been the clock page itself, not a page drawn instead of
	// it (the sign-in page, a QR scan, a camera test): only such a frame is kept by its key.
	plainDrawn bool

	// c64Drawn is the Commodore 64 skins' screen in the frame last drawn, whose cursor blinks
	// (skin_c64.go); c64Faces are its pixel font at the sizes it has drawn in.
	c64Drawn bool
	c64Faces map[int]font.Face

	// wb is the wave turn screen's working memory, made the first time it is drawn.
	wb *waveBuf

	// skipDrawn and skipDrawnOffer are the light before an alarm's button as the frame in hand draws
	// it, by the drawing goroutine alone; skipAt and skipShown are the finished frame's, what a finger
	// acts on, under skipMu (sunrise_skip.go).
	skipMu         sync.Mutex
	skipDrawn      image.Rectangle
	skipDrawnOffer skipOffer
	skipAt         image.Rectangle
	skipShown      skipOffer

	// rainbow is the Rainbow turn screen, kept between frames, and the page under it, kept while it
	// does not change (render_rainbow.go).
	rainbow       rainbow.Screen
	rainbowPage   *image.RGBA
	rainbowKey    rainbowPageKey
	rainbowDrew   rainbowDrew
	rainbowPageOK bool
	rainbowReused bool

	// packPreview is an add-on's look drawn over the page in place of the chosen one's, for a preview
	// (renderTurnPackOver).
	packPreview *turnPackView

	// customCache is each custom screen's own state between frames, by its id (customCache): a page
	// kept while it does not change, so a frame draws only what moved.
	customCache map[string]any
	// customAlone is the custom screen whose page alone the last frame left on the canvas, nothing
	// over it, and customKept that it is still there for this frame to draw on (customScreen.keeps).
	customAlone string
	customKept  bool

	// weatherAt is where the home screen's weather was drawn in the frame last drawn, for a tap there
	// to open the forecast; empty when it was not drawn. Written while drawing, read by the touch
	// goroutine, so under its own lock.
	weatherMu sync.Mutex
	weatherAt image.Rectangle

	// tempAt is the Dashboard's temperature now, drawn apart from its coming days: a tap there opens the
	// forecast too. Under weatherMu, like weatherAt.
	tempAt image.Rectangle

	// weatherRight is this frame having drawn the weather at the top right (Weather position): the alert
	// badge goes beside it, from the middle to weatherLeft (under it, from weatherFoot, when there is no
	// room), and a Corner timer in the row under that, so together they take no more of the corner than
	// the badge and the timer did. weatherDrawn is this frame having drawn the weather at all, in either
	// corner, so the Corner timer can level with it where it is at the top left. The drawing
	// goroutine's alone.
	weatherRight    bool
	weatherDrawn    bool
	weatherLeft     int
	weatherBaseLeft int
	weatherFoot     int

	// cameraSoundAt is where the camera page's sound control was drawn in the frame last drawn, for a
	// tap there to silence the sound rather than take the view down; empty when there was no control to
	// draw. Under the same lock and for the same reason as weatherAt.
	cameraSoundAt image.Rectangle

	// cameraTalkAt is the same for the camera page's Talk control.
	cameraTalkAt image.Rectangle

	// cameraButtonsAt is the same for the camera page's action buttons, in their order.
	cameraButtonsAt []image.Rectangle

	// drawnSound, drawnTalk and drawnButtons are those in the frame being drawn, by the drawing
	// goroutine alone; they become cameraSoundAt, cameraTalkAt and cameraButtonsAt when the frame is
	// done. Clearing the published ones at the start of a frame would leave a gap, while the frame
	// draws, in which a tap on Talk finds nothing there and closes the view.
	drawnSound, drawnTalk image.Rectangle
	drawnButtons          []image.Rectangle

	// badgeAt, pillsAt and pillsIdx are where the alert badge and the rain map's alert pills were drawn
	// in the frame last drawn, and the alert each pill opens, for a tap there.
	alertMu  sync.Mutex
	badgeAt  image.Rectangle
	pillsAt  []image.Rectangle
	pillsIdx []int
	alertMax int             // how far the alert page could scroll in the frame last drawn
	shapes   alertOverlay    // the alert shapes drawn over the rain map, kept while they stay the same
	dateAt   image.Rectangle // the date under the clock, the same way: a tap there opens the calendar
	timersAt image.Rectangle // the running timers on the clock, the same way: a tap there opens Alarms & Timers
	nextAt   image.Rectangle // the Dashboard's next events, the same way: a tap there opens the agenda
	popupAt  image.Rectangle // an event's pop-up, the same way: a tap on it takes it down
	// cardsUnder is how many cards wait under the one this frame draws (cardsUnder), for its heading
	// row to say; set by the frame before it draws the card.
	cardsUnder int
	// hintOff leaves the card's "tap to dismiss" out, for a card a tap does not put away (a critical
	// notification's).
	hintOff bool

	// calHits are the calendar page's buttons, days and events as last drawn (render_calendar.go).
	calMu         sync.Mutex
	calHits       []calHit
	calAgendaMax  int      // how far the agenda could scroll, in rows
	calTimeline   timeline // the day's hours, as they could be moved (render_calendar_time.go)
	calAgendaStep int      // how many rows a swipe moves the agenda, as last drawn
	// nextCardAt is the clock's next-up card, the same way as dateAt, and nextCardDay its event's day,
	// which a tap there opens (render_nextup.go).
	nextCardAt  image.Rectangle
	nextCardDay time.Time

	// weatherKept is the forecast page as last drawn, and weatherKey/weatherDays what it showed:
	// while the sky moves the page is drawn several times a second, and the page itself changes once
	// a minute. When a cloudy sky drifts behind the forecast, weatherBg holds the static background,
	// weatherSky each row's base sky color before the faded sun or moon, weatherTrans the foreground's
	// per-pixel transmittance, and weatherCloud the cached cloud shape. All are dropped when the page
	// closes so they do not hold several megabytes between visits.
	weatherKept     []byte
	weatherBg       []byte
	weatherSky      []color.RGBA
	weatherTrans    []uint8
	weatherCloud    *image.Alpha
	weatherCloudKey weatherCloudKey
	weatherKey      weatherCacheKey
	weatherDays     []hass.Day

	clock font.Face // the big time
	big   font.Face // a large reading, like today's temperature
	ampm  font.Face
	title font.Face // "Listening…"
	body  font.Face // transcript and reply
	small font.Face // date, corner clock, footer
	tiny  font.Face
	micro font.Face // an event's words on a day of the month
	// nightAlarmFace is the next alarm under the night clock (night_alarm.go): half as large again as
	// small, and bold, so it reads from the pillow.
	nightAlarmFace font.Face
	margin         int

	// ringClock and ringAmpm are the ringing page's time at 100% whatever the text size: it already
	// fills the band between the title and the buttons.
	ringClock, ringAmpm font.Face
	// cornerTime and cornerWords are the compact clock's time and its date and AM/PM in a corner on a
	// Show 8 (show8Corner): larger than the Show 5's, whose sizes looked lost on its taller panel (#873).
	cornerTime, cornerWords font.Face
	// show8Corner is the clock page's compact clock being drawn in a corner with them (bigClock), not
	// the slideshow's.
	show8Corner bool

	// playArt is the now-playing page's drawn picture, kept between frames (standIn), and playCover the
	// cover behind it with its wash on (background).
	playArt   playArt
	playCover playCover

	// base keeps the settings screen's unchanging part.
	base    *image.RGBA
	baseKey baseKey

	// shell keeps what every category of the settings screen shares, for as long as the theme holds.
	shell    *image.RGBA
	shellKey baseKey
}

// The two large answers at the foot of a page that demands one: Stop and Snooze, Decline and
// Answer, Not now and Allow. All three pages put them in the same place, so a finger learns one
// position, and all three draw them with the same rounded button. In the Show 5's pixels.
const (
	actionGap    = 24  // between the two
	actionBottom = 30  // under them
	actionHeight = 120 // how tall they are
	actionReach  = 20  // above them, a tap still decides nothing
	actionRadius = 28  // rounded enough to read as a button at this size
)

// actionBand is the top and bottom of those answers. Anchored to the foot of the screen rather than
// measured from the top, so a taller panel sets them under the words instead of stretching them
// down the page.
func (r *renderer) actionBand() (y0, y1 int) {
	y1 = r.h - r.s(actionBottom)
	return y1 - r.s(actionHeight), y1
}

// actionHalves splits the band into the two answers, left and right.
func (r *renderer) actionHalves() (left, right image.Rectangle) {
	y0, y1 := r.actionBand()
	half := r.s(actionGap) / 2
	return image.Rect(r.margin, y0, r.w/2-half, y1), image.Rect(r.w/2+half, y0, r.w-r.margin, y1)
}

// actionDecided is whether a tap this far down the screen is an answer at all. A tap on the words
// above decides nothing, so reading a page cannot answer it.
func (r *renderer) actionDecided(y int) bool {
	y0, _ := r.actionBand()
	return y >= y0-r.s(actionReach)
}

// drawnFor is the panel width every fixed size in this package is written in: the Echo Show 5's, in
// landscape. A wider panel scales them up rather than leaving the layout in one corner of it.
const drawnFor = 960

func newRenderer(dst *image.RGBA) *renderer {
	// Built in place: paint carries a mutex, so it must never be assembled elsewhere and copied in.
	r := &renderer{paint: paint{dst: dst, w: dst.Rect.Dx(), h: dst.Rect.Dy(), sNum: dst.Rect.Dx(), sDen: drawnFor}}
	r.margin = r.s(40)
	k, _ := r.fontChanged()
	r.makeFaces(k)
	return r
}

// headlineMost is the text size the large faces stop growing at, in percent (makeFaces).
const headlineMost = 125

// makeFaces makes the renderer's faces in the font named (font.go). Sizes are points at 72 DPI, which
// makes them pixels, so they scale with everything else.
func (r *renderer) makeFaces(k fontKey) {
	face := func(bold bool, size int) font.Face { return k.face(bold, float64(r.s(size))) }
	r.font, r.fontGen, r.textSize, r.styleFaces = k.name, k.gen, k.size, nil
	// The large faces (the clock, a reading, a page's title) stop growing at 125%: past it they are
	// already read across a room, and a title as large as 150% makes it was cut to its first letters
	// beside its page's buttons. The words under them keep growing.
	headline := k
	if headline.size > headlineMost {
		headline.size = headlineMost
	}
	head := func(bold bool, size int) font.Face { return headline.face(bold, float64(r.s(size))) }
	r.clock = head(true, 230)
	r.big = head(true, 100)
	r.ampm = head(true, 56)
	at100 := fontKey{k.name, k.gen, 0}
	r.ringClock, r.ringAmpm = at100.face(true, float64(r.s(230))), at100.face(true, float64(r.s(56)))
	r.cornerTime, r.cornerWords = head(true, 140), face(false, 44)
	r.title = head(true, 48)
	r.body = face(false, 42)
	r.small = face(false, 34)
	r.tiny = face(false, 26)
	r.micro = face(false, 18)
	r.nightAlarmFace = face(true, 51)
	if r.scaled() {
		fc := sheetFacesAt(k, r.s)
		r.fc = &fc
	}
}

// useFont makes the faces again when the screen font, the owner's own fonts or the text size have
// changed since they were made, so a new choice is drawn from the next frame on.
func (r *renderer) useFont() {
	if k, changed := r.fontChanged(); changed {
		r.makeFaces(k)
	}
}

// draw composes a whole frame. Everything is repainted: the canvas is small and a full paint is
// simpler than tracking what changed.
//
// On a TECHO5 Panel stood on end, the streamed dashboard and the Tessera page are drawn on the whole
// tall canvas, and only with what tallClear (portrait_panel.go) lists over them: a page or an overlay
// added here that can be up with the dashboard is added there too, or the frame falls to the band.
func (r *renderer) draw(s scene) {
	if !s.showDrawer {
		// What the drawer keeps (under_drawer.go, its copy of the frame) is let go with it, whichever
		// page comes up after.
		r.under, r.drawerUnder, r.drawerHead = underKept{}, nil, drawerHeadKept{}
	}
	// Published at the very end, after every overlay: cleared here, it left the list without its
	// fingers for as long as each frame took to draw. A finger coming down asks for a frame (the press,
	// press.go), and a tap lifts before a slow page (the Dashboard style on a Fire tablet) is done, so
	// every tap found it false, put the list away and went to the clock under it, which opened it again.
	r.appsNext = false
	r.reviewPagesNext, r.reviewAtNext = 0, 0
	defer func() {
		r.reviewAt.Store(int32(r.reviewAtNext))
		r.reviewPages.Store(int32(r.reviewPagesNext))
	}()
	defer func() { r.appsDrawn.Store(r.appsNext) }()
	r.useFont()
	r.marked, r.footAt, r.lcarsDrawn = false, 0, false
	r.press = s.press
	// The button offered by the frame before is not this frame's, whatever this one does: every return
	// below, the early ones of a video and of Rainbow's kept page alike, publishes the frame as it was
	// drawn (publishSkip, registered before the overlays' own defers so it runs after them).
	r.skipDrawn, r.skipDrawnOffer = image.Rectangle{}, skipOffer{}
	defer r.publishSkip(s)
	// The bar to seek on the same way: only one this frame draws, and from when it is done.
	r.seekBars.begin()
	defer r.seekBars.publish()
	// The call over the page the same way: a frame that does not draw it leaves nothing of it to tap.
	// What a frame draws is published only once it is done, so a tap while the next frame is drawn
	// still finds the bar the screen shows, never the call page's hang-up below it.
	r.callBarNext, r.hangNext = image.Rectangle{}, image.Rectangle{}
	defer r.publishCallBar()
	r.customKept = r.keptCustom(s)
	r.wordsFade.begin()
	r.picSky.begin(s.picFx, s.now)
	defer r.picturesEnd()
	defer r.streamingDot(s)  // over everything, the update overlay included: deferred first, drawn last
	defer r.updateOverlay(s) // Draw update overlay at the end of frame using defer
	r.skyLast, r.skyKept, r.plainDrawn = false, false, false
	defer r.skyOver(s) // the weather art's rain or snow, over the page but under those two

	// Where an add-on's page or card was is nothing to tap once something else is drawn there.
	r.addonClear(s)
	if !s.showDeck {
		// Where the deck's buttons were is nothing to tap once something else is drawn there.
		r.zmu.Lock()
		r.deckZones = nil
		r.deckClose = image.Rectangle{}
		r.zmu.Unlock()
	}
	if !s.showRadar {
		r.shapes = alertOverlay{} // the alert shapes' picture is the page's size: kept only while the rain map is up
	}
	if !s.showWeather {
		r.dropWeather()
	}
	r.videoOver = image.Rectangle{}
	r.setCaptionsAt(image.Rectangle{}) // until a frame draws them (render_cue.go)
	defer r.longerSign(s)              // over everything, whatever the frame turns out to be
	// A video is over everything it is not covered by (video.go decides which), the night clock
	// included, and has no header: the picture is the screen.
	if s.showVideo {
		r.addonForgetFace(&r.addon, true)
		r.videoOver = r.videoPage(s)
		return
	}
	r.zmu.Lock()
	r.videoZones = nil
	r.zmu.Unlock()
	// A cue turn goes over the page it was on, the night clock included, when that page is one to be
	// looked at rather than answered (render_cue.go). Rainbow's begins before the page.
	if rainbowHere(s) {
		r.rainbowBegin(s)
		if r.rainbowKept(s) {
			// The page as it was, its taps as they were: only Rainbow is drawn again.
			r.keepCallBar()
			r.seekBars.keep() // the bar it drew too, so it is not drawn as one to seek on that takes no finger
			r.appsNext = r.appsDrawn.Load()
			r.turnCue(s)
			return
		}
	}
	defer r.turnCue(s)
	// Clear faceAt whenever this frame does not actually draw the home face (e.g. an early return,
	// Now Playing, or a big timer), while preserving it across rainbowKept above.
	faceDrawn := false
	defer func() {
		if !faceDrawn {
			r.addonForgetFace(&r.addon, true)
		}
	}()
	r.artDrawn, r.c64Drawn = false, false
	r.marq.begin()
	r.weatherRight, r.weatherDrawn = false, false
	r.setWeatherAt(image.Rectangle{})
	r.setTempAt(image.Rectangle{})
	r.setDateAt(image.Rectangle{})
	r.setTimersAt(image.Rectangle{})
	r.setNextAt(image.Rectangle{})
	r.setNextCard(image.Rectangle{}, time.Time{})
	// The camera page's controls are tappable only in a frame that draws them, from when it is done.
	r.drawnSound, r.drawnTalk, r.drawnButtons = image.Rectangle{}, image.Rectangle{}, nil
	defer r.publishCameraTaps()
	r.setPopupAt(image.Rectangle{})
	r.clearAlertTaps()
	r.setPortalPill(image.Rectangle{})
	r.clearSecrets()
	// The red night clock is the whole screen: nothing else, not even the header, is drawn over it.
	// An alarm or a timer ringing puts the ringing page in its place, in the night's red, with its
	// Stop and Snooze buttons (nightRingingPage). A call has lifted
	// the night light and takes the screen; a turn, a camera, an announcement or a reminder is shown in
	// its place at the night light's level.
	if s.redClockFace() && s.camtest == nil && s.qrscan == nil {
		r.redClockPage(s)
		return
	}
	if !r.customKept {
		fillCanvas(r.dst, walnut)
	}

	// Registered first so it runs last: the header goes over every page, including the ones below
	// that return early. The call over the page before it, so it is drawn after it.
	defer r.callBarDraw(s)
	defer r.header(s)

	if s.callPageUp() {
		r.callPage(s)
		return
	}
	if s.ring.any() {
		r.ringingPage(s)
		return
	}
	if s.pin.open {
		r.pinPage(s.pin)
		return
	}
	// A browser waiting to be let in: the answer is a tap here, since this device has no button for
	// it. Under a call and under a ringing alarm, both of which are somebody already being answered.
	if s.setupAsking {
		switch {
		case s.takes.Up():
			r.takesPage(s)
		case s.join.Up():
			r.joinPage(s)
		default:
			r.setupAskPage(s)
		}
		return
	}
	// A DLNA video asking to be shown, the same way: an answer from somebody at the device.
	if s.showVideoAsk {
		r.videoAskPage(s)
		return
	}
	// The sign-in page of a hotel's or guest network: its notice, and the hotspot a phone signs in
	// through. Over the Wi-Fi page and the settings, where it is opened from as often as from the clock.
	if s.portal != nil {
		r.portalPage(s)
		return
	}
	if s.bt.Pairing {
		r.pairingPage(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.qrscan != nil {
		r.qrScanPage(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.showWifi {
		r.wifiPage(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	// The two strips sit over whatever is on the screen rather than taking it: the clock, the music
	// and the photos all carry on behind them. A call and a ringing alarm are above them, since both
	// are waiting on somebody.
	defer func() {
		switch {
		case s.announceRecording:
			r.recordingStrip(s)
		case s.showAnnouncement:
			r.announcementStrip(s)
		}
		// The card is in the middle and the strips along the bottom, so a reminder and an
		// announcement can both be up at once. One card at a time: a reminder over a notification
		// over an event's pop-up, but a critical notification over all of them, since it rings until
		// it is answered and its buttons are how. The one drawn says how many wait under it.
		r.cardsUnder = cardsUnder(s)
		if s.showReminder && !criticalOnTop(s.showNotification, s.notification) {
			r.reminderCard(s)
		} else if s.showNotification {
			r.notifyCard(s)
		} else if s.popup != nil {
			r.popupCard(s, *s.popup)
		}
	}()

	if s.camtest != nil {
		r.cameraTestPage(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.showSheet {
		r.settingsScreen(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.showCamera {
		r.cameraView(s, s.camera)
		if s.showVolume {
			// The bar covers the page's controls: what cannot be seen cannot be tapped.
			r.drawnTalk, r.drawnSound, r.drawnButtons = image.Rectangle{}, image.Rectangle{}, nil
			r.volumeBar(s)
		}
		return
	}
	if s.showAlert {
		r.alertPage(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.showCalendar {
		r.calendarPage(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.addonPage != nil {
		r.addonPage(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.custom.name != "" {
		r.customPage(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.showCast {
		r.castPage(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.showDeck {
		r.deckPage(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.showRadar {
		r.radarPage(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.showWeather {
		r.weatherPageKept(s)
		// The bolt strikes in the gap between today's reading and the five days.
		r.sky(s.sky, s.now, r.dst.Rect, image.Rect(r.w/2-r.s(80), r.s(70), r.w/2-r.s(10), r.s(400)))
		r.footer(s)
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}
	if s.showDash {
		if s.showDrawer {
			// Off before the page, as over the clock: a tile pressed under the drawer would be drawn
			// pressed, and kept so for as long as the page is (under_drawer.go).
			r.press.on = false
		}
		r.underDrawer(s, func() { r.dashboardPage(s) })
		if s.showDrawer {
			// Over the dashboard as over the clock: the page stays behind it.
			r.press.on = false
			r.drawer(s)
		}
		if s.appsPop {
			r.appsPopup(s)
		}
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}

	if s.eq != nil {
		switch {
		case s.eq.wave:
			r.wave(s)
		case s.eq.style == "vu" || s.eq.style == "orb" || s.eq.style == "hal":
			r.turnVisual(s)
		case s.eq.style == "face":
			r.faceTurn(s)
		case addonTurnReady(s.eq.style):
			r.packTurn(s)
		default:
			r.equalizer(s)
		}
		if s.showVolume {
			r.volumeBar(s)
		}
		return
	}

	if s.showDrawer {
		// The drawer is over the page from here down: a finger on it is not on the strip or the button
		// it covers (drawer takes the press back).
		r.press.on = false
	}
	r.underDrawer(s, func() {
		var behind *image.RGBA // the photo behind the idle page, when it has one
		clock := false         // the clock's own page, whose places to tap show a press (pressClock)
		switch s.phase {
		case "listening":
			r.status(s, tr("ui_listening_turn"), true)
		case "thinking":
			r.status(s, tr("ui_thinking_turn"), true)
			r.words(s.heard, "", 0, r.s(200))
		case "replying", "lingering":
			r.cornerClock(s)
			if line := failedLine(s.failed); line != "" {
				r.wordsIn(s.heard, line, 1, r.s(70), amber)
			} else if s.phase == "lingering" {
				r.reviewAtNext, r.reviewPagesNext = r.wordsInPage(s.heard, s.reply, s.said, r.s(70), cream, s.reviewPage)
			} else {
				r.words(s.heard, s.reply, s.said, r.s(70))
			}
		default:
			if s.sunrise > 0 {
				// The light before an alarm takes the whole screen: the panel is the lamp in the room, and
				// a screen filled with warm color is worth more than the backlight on its own.
				r.sunrisePage(s, s.sunrise, s.sunriseFace)
			} else if s.slideshowScreensaver != nil {
				// Over a photo, captions and all, a light theme draws as a dark one would (onPhoto).
				onPhoto(func() { r.slideshowScreensaverPage(s) })
			} else if s.nowPlaying {
				r.nowPlaying(s)
				if s.showDrawer || s.appsPop {
					// What slides in over the page takes the fingers there: its bar is not one to seek on.
					r.seekBars.begin()
				}
			} else if s.addonFace != nil && (addonFaceOwnTimers(s.addonFace.id) || !(timerStyle() == timerBig && len(runningTimers(s)) > 0)) {
				r.addonFace(s)
				faceDrawn = true
				r.addonCard(s)
				r.alertBadge(s)
				own := addonFaceOwnTimers(s.addonFace.id)
				r.timerCorner(s, !own && timerStyle() == timerCorner)
				if !own && timersAtFoot(s) {
					bottom := r.h - r.s(50)
					if s.strip {
						bottom = r.stripRect().Min.Y - r.s(14)
					}
					if top := r.addonCardTop(s); top > 0 {
						bottom = min(bottom, top-r.s(14))
					}
					r.timersFoot(s, bottom-r.s(16))
				}
			} else {
				// walnut is read inside, so the patches are made of the palette onPhoto puts in force.
				page := func() { r.readableOver(behind, walnut, slideshowWash, func() { r.bigClock(s) }) }
				if s.slideshow != nil {
					behind = s.slideshow
					onPhoto(func() {
						r.fadeWords(s.photoWordsShort, s.slideshow, s.now.Unix(), func(words bool) {
							r.slideshowBackground(s.slideshow)
							if words {
								r.collageTitleStrip(s)
							}
						})
						// Rain or snow goes over the page, as it is done (skyOver); the rest of the art's
						// weather under it, as it always was; a calm sky or a photo has nothing moving,
						// and nothing to keep the frame for.
						r.skyLast = skyFront(s)
						if skyBehind(s) {
							r.artWeather(s)
						}
						page()
					})
				} else {
					page()
				}
				if s.callButton {
					r.callButtonDraw()
				}
				clock = true
				r.plainDrawn = true
			}
		}
		// The footer's words sit on the photo too, when there is one. An add-on home face owns the
		// whole screen, so only the missed-call/missed-alarm line is drawn over it.
		if !faceDrawn {
			if behind != nil {
				onPhoto(func() { r.readableOver(behind, walnut, slideshowWash, func() { r.footer(s) }) })
			} else {
				r.footer(s)
			}
		} else if s.missed != "" {
			r.text(r.tiny, s.missed, r.margin, r.h-r.s(24), amber)
		}
		if clock {
			r.pressClock(s)
			r.addonCard(s)
		}
		if s.strip && s.phase == "idle" && s.sunrise == 0 {
			r.musicStrip(s)
		}
	})
	if s.showDrawer {
		r.drawer(s)
	}
	if s.appsPop {
		r.appsPopup(s)
	}
	if s.volSlider.open {
		r.volumeSlider(s)
	}
	if s.photoHide != nil {
		r.plainDrawn = false
		r.photoHideSheet(s.photoHide)
	}
	if s.showVolume {
		r.volumeBar(s)
	}
}

// volumeBar is the level, laid over the bottom of whatever is showing while it moves.
func (r *renderer) volumeBar(s scene) {
	top := r.h - r.s(volumeBarH)
	draw.Draw(r.dst, image.Rect(0, top, r.w, r.h), image.NewUniform(walnut), image.Point{}, draw.Src)
	label := tr("volume")
	r.text(r.small, label, r.margin, top+r.s(38), dim)
	full := r.w - 2*r.margin
	y0, thick := top+r.s(56), r.s(14)
	draw.Draw(r.dst, image.Rect(r.margin, y0, r.margin+full, y0+thick), image.NewUniform(ember), image.Point{}, draw.Src)
	of := s.volumeOf
	if of <= 0 {
		of = media.VolumeSteps
	}
	fill := full * min(max(s.volume, 0), of) / of
	draw.Draw(r.dst, image.Rect(r.margin, y0, r.margin+fill, y0+thick), image.NewUniform(amber), image.Point{}, draw.Src)
	pct := fmt.Sprintf("%d%%", s.volume*100/of)
	r.text(r.small, pct, r.w-r.margin-r.width(r.small, pct), top+r.s(38), cream)
}

// volumeBarH is how tall the volume bar along the foot is, in the Show 5's pixels.
const volumeBarH = 110

// show8Clock is whether this is a Show 8, whose clock in a bottom corner takes larger faces (#873).
// Other screens of its shape (a Panel's tablet, the Skylight) keep the sizes they had. A variable, so
// the previews and goldens can draw a Show 8 by its size.
var show8Clock = layout.Show8

// timeAndDate draws the hour, AM/PM and date centered, with the hour's baseline at base and an
// optional suffix appended to the date line (an alarm note, on the ordinary idle page). Shared by
// bigClock and the screensaver's normal-size overlay, which wants the clock alone.
func (r *renderer) timeAndDate(now time.Time, base int, dateSuffix string) image.Rectangle {
	return r.timeAndDateAt(now, base, dateSuffix, 0, 0, false, 0)
}

// cornerLift is, for the compact clock in a Show 8's corner (show8Corner), the gap from its time's
// baseline to its date's, and how much higher its time stands than the Show 5's at the same base. The
// gap follows the text size as the faces do (up to 125%, as the time does), so the date stays close
// under the time at 70% too. The date's line is lower and taller: the time goes up by as much, so the
// date's foot keeps the margin it had.
func (r *renderer) cornerLift() (gap, lift int) {
	pct := r.textSize
	if pct <= 0 {
		pct = 100
	}
	gap = r.s(64) * min(pct, headlineMost) / 100
	return gap, gap - r.s(48) + r.s(10)
}

// timeAndDateAt is timeAndDate lined up across as align says: -1 against left (a left edge), 0
// centered, 1 against the right margin. Off center it is the compact clock, for a corner: the time at
// the size of the weather's reading, the date close under it. Centered, it is the digits that are in
// the middle, over the middle of the date, and the AM/PM hangs off their right (clockLeft). roof, when
// not 0, is as high as the digits may stand: the foot of what is over them (clockFaces).
func (r *renderer) timeAndDateAt(now time.Time, base int, dateSuffix string, align, left int, compact bool, roof int) image.Rectangle {
	clock, ampmFace, dateGap := r.clock, r.ampm, r.s(70)
	dateFace, dateRoom := r.small, r.w*cornerPct/100
	if compact {
		clock, ampmFace, dateGap = r.big, r.small, r.s(48)
		if r.show8Corner {
			gap, lift := r.cornerLift()
			clock, ampmFace, dateFace, dateGap, dateRoom = r.cornerTime, r.cornerWords, r.cornerWords, gap, r.w*64/100
			base -= lift
		}
	}
	hour := clockHM(now)
	ampm := clockSuffix(now)
	drift := r.clockDrift(now) // a few pixels, against the panel keeping a shadow of the digits (clock_drift.go)
	if !compact {
		room := base // no roof: as high as the panel
		if roof > 0 {
			room = base - roof
		}
		clock, ampmFace = r.clockFaces(room, hour, ampm)
	}
	hw := r.width(clock, hour)
	aw := r.width(ampmFace, ampm)
	gap := r.s(18)
	if compact {
		gap = r.s(10)
	}
	if ampm == "" {
		gap = 0
	}
	across := func(w int) int {
		switch {
		case align < 0:
			return left
		case align > 0:
			return r.w - r.margin - w
		}
		return (r.w - w) / 2
	}
	x := across(hw + gap + aw)
	if align == 0 {
		x = r.clockLeft(hw, gap, aw)
	}
	x, base = x+drift.X, base+drift.Y
	r.text(clock, hour, x, base, cream)
	r.text(ampmFace, ampm, x+hw+gap, base, r.ampmInk())

	date := locale.LongDate(now, screenLang()) + dateSuffix
	if room := dateRoom; compact && r.width(dateFace, date) > room {
		// At the foot, as wide as the other styles' corner box at most (styleDateIn): the day and month
		// short first, so the alarm still fits, and cut only if that is not enough.
		date = r.clipTo(dateFace, locale.ShortDate(now, screenLang())+dateSuffix, room)
	}
	x = across(r.width(dateFace, date)) + drift.X
	r.text(dateFace, date, x, base+dateGap, dateColor(dim))
	return image.Rect(x, base+dateGap-r.s(30), x+r.width(dateFace, date), base+dateGap+r.s(10))
}

// clockFaces are the classic clock's digits and AM/PM for hour and ampm, as large as the text size
// makes them where their figures have room (that tall at most, and the panel's width inside its
// margins); else the size the ringing page keeps (100%); else smaller still, to fit. At 150% the
// digits stood up into the weather's line, and ran past the panel's sides.
func (r *renderer) clockFaces(room int, hour, ampm string) (clock, ampmFace font.Face) {
	fits := func(c, a font.Face) bool {
		w := r.width(c, hour)
		if ampm != "" {
			w += r.s(18) + r.width(a, ampm)
		}
		return capHeight(c) <= room && w <= r.w-2*r.margin
	}
	if fits(r.clock, r.ampm) {
		return r.clock, r.ampm
	}
	if fits(r.ringClock, r.ringAmpm) {
		return r.ringClock, r.ringAmpm
	}
	k := float64(max(room, 1)) / float64(capHeight(r.ringClock))
	return r.pxFace(true, int(float64(r.s(230))*k)), r.pxFace(true, int(float64(r.s(56))*k))
}

// clockRoof is as high as the classic clock's digits may stand: under the weather's line at the top
// with a little room, or under the top margin where there is none.
func (r *renderer) clockRoof(s scene) int {
	if s.weather.Temp == "" && s.weather.Condition == "" {
		return r.margin
	}
	mid := r.weatherMid()
	return max(mid+r.s(weatherMark)/2, mid+r.s(11)+r.small.Metrics().Descent.Ceil()) + r.s(4)
}

// clockLeft is where a centered clock's digits start, hw wide with an AM/PM aw wide a gap after them.
// The digits are centered on the screen and the AM/PM hangs to their right, so the time stands on the
// same axis as the date centered under it: with the two centered as one group the digits sat some
// fifty pixels left of it on a Show 5. Where the AM/PM would then pass the margin (a wide time at a
// large text size), the group is centered as before.
func (r *renderer) clockLeft(hw, gap, aw int) int {
	if x := (r.w - hw) / 2; x >= gap+aw+r.margin {
		return x
	}
	return (r.w - hw - gap - aw) / 2
}

// bigClock is the idle screen: the time across the middle, the date beneath, and under that the running
// timers. With timers the clock moves up to make room. The next alarm, when it is within a day, follows
// the date.
func (r *renderer) bigClock(s scene) {
	r.footTop = 0
	defer r.styleNameTag(s)
	defer r.lcarsFrame()
	bigTimer := timerStyle() == timerBig && len(runningTimers(s)) > 0
	if c64Skin() {
		r.c64Home(s) // the computer's screen, timers and all, whatever the clock style
		return
	}
	if bigTimer || s.style.style() != styleGlow {
		r.skinBackdrop(s) // Glow's colors cover the screen: its backdrop goes over them (styledClock)
	}
	if bigTimer {
		r.bigTimer(s)
		r.weatherCorner(s)
		r.alertBadge(s)
		return
	}
	defer r.timerCorner(s, timerStyle() == timerCorner)
	// The Sun without sunrise and sunset yet is the classic face, drawn as the classic face is. An
	// add-on face whose add-on is not running or has no scene yet falls back to the classic face too.
	if style := s.style.style(); style != styleClassic && !isAddonFace(style) && !(style == styleSun && !s.style.sunOK) {
		r.styledClock(s, style)
		return
	}
	align, foot := clockAlign()
	base, timersAt := r.h/2+r.s(60), r.s(128)
	if foot {
		// The compact clock at the foot, in a corner or between them, the date clear of the footer's line.
		base, timersAt = r.h-r.s(106), r.s(96)
	}
	timers := timersAtFoot(s)
	if timers {
		base -= r.s(36)
		if foot {
			base -= r.s(20) // the timers' line goes under the date, and has to stay on the screen
		}
	}
	if s.strip {
		// The music strip takes the foot of the panel; the clock and date move up out of its way.
		base -= r.s(30)
		if foot {
			base -= r.s(34) // the compact clock's date sits right where the strip's top is
		}
	}
	// The glance strip takes the foot too, when there is news and nothing else is using it: a running
	// timer is news enough on its own, and the music strip is where the hand already is, unless Chips
	// while music plays puts the chips over it.
	glance := glanceShows(s, timers)
	// The next-up card takes the strip's place when an event is coming up, the clock centered: the clock
	// and the date move up clear of it.
	card := s.nextUp != nil && len(s.glance) == 0 && !timers && !s.strip && !foot
	if card {
		glance = false
		box, _ := r.nextUpRect(s)
		base = min(base, box.Min.Y-r.s(102))
	}
	// An add-on's card takes the foot as the next-up card does: the clock, the date and the timers'
	// line under it move up clear of it, the clock smaller where it must be (clockFaces).
	if top := r.addonCardTop(s); top > 0 {
		under := r.s(102)
		if foot {
			under = r.s(74)
		}
		if timers {
			under = timersAt + r.s(18)
		}
		base = min(base, top-under)
	}
	switch {
	case glance && s.strip:
		// The chips' row over the music strip is small: the clock and date move up only a little more.
		base -= r.s(20)
		if foot {
			base -= r.s(20)
		}
	case glance:
		base -= r.s(30)
		if foot {
			base -= r.s(26) // at the foot the date sits where the strip goes: it moves up clear of it
		}
	}

	suffix := ""
	if next := s.alarms.Next; next != nil && next.At.Sub(s.now) < 24*time.Hour {
		suffix = "  ·  " + locale.Alarm(screenLang(), next.Snoozed) + " " + clockText(next.At)
	}
	// A tap on the date opens the calendar, with a finger's room around it.
	// Bottom left keeps clear of the Call button, when it is on the clock.
	left := r.margin
	if s.callButton && foot && align < 0 {
		left = r.callButtonRect().Max.X + r.s(24)
	}
	r.show8Corner = foot && align != 0 && show8Clock()
	if foot {
		// The compact clock's top, for a line card above it: on a Show 8's corner its larger time, which
		// stands higher (cornerLift).
		face, top := r.big, base
		if r.show8Corner {
			_, lift := r.cornerLift()
			face, top = r.cornerTime, base-lift
		}
		r.footTop = top - capHeight(face)
	}
	r.setDateAt(r.timeAndDateAt(s.now, base, suffix, align, left, foot, r.clockRoof(s)).Inset(-r.s(16)))
	r.show8Corner = false
	if timers {
		r.timersFoot(s, base+timersAt)
	}
	if glance {
		r.glanceStrip(s.glance, s.callButton, s.strip)
	}
	if card {
		r.drawNextUp(s)
	}

	r.weatherCorner(s)
	r.alertBadge(s)
}

// weatherCorner is the weather at the top of the home screen, in the corner Weather position says:
// the top left, where it has always been, or the top right.
func (r *renderer) weatherCorner(s scene) {
	r.weatherCornerAt(s, weatherOnRight())
}

// weatherMid is the middle of the corner weather's line: its icon is centered on it and its words
// hang from it, so the Corner timer can put its middle there too.
func (r *renderer) weatherMid() int { return r.margin + r.s(15) }

// weatherCornerAt is the weather in a top corner, with the drawing of it that the forecast page has
// had all along. The icon is read before the words are: a glance at the corner of a clock is not
// reading, and the screen already knew how to draw it. On the right the icon takes the outer edge,
// as it does on the left, and the HAL 9000 skin's eye keeps its corner, the weather just inside it.
func (r *renderer) weatherCornerAt(s scene, right bool) {
	w := s.weather
	if w.Temp == "" && conditionWords(w.Condition) == "" {
		return
	}
	// At the top right with an alert, the temperature alone, so the alert's badge fits beside it: the
	// icon still says what the sky is doing.
	short := right && len(s.alerts.Here) > 0 && w.Temp != ""
	drift := r.clockDrift(s.now) // a few pixels, as the clock does, against image retention (clock_drift.go, #892)
	mark, mid := r.s(weatherMark), r.weatherMid()
	if right {
		// On the badges' row, so the Corner timer's row under it stays clear of the icon.
		mid = min(mid, r.badgeTop()+r.s(20))
	}
	mid += drift.Y
	icon := w.Condition != "" && conditionWords(w.Condition) != ""
	var line string
	var lw, width, left int
	for {
		line = locale.WeatherTemperature(w.Temp, screenLang())
		if c := conditionWords(w.Condition); c != "" && !short {
			if line != "" {
				line += "  ·  "
			}
			line += c
		}
		lw = r.width(r.small, line)
		width = lw
		if icon {
			width += mark + r.s(14)
		}
		left = r.margin
		if right {
			edge := r.w - r.margin
			if eye := r.halEyeAt(s); !eye.Empty() {
				edge = eye.Min.X - r.s(16)
			}
			left = edge - width
		}
		// Muted or listening, the header's pill is on this row too: the temperature alone when the
		// whole line would run under it at any drift offset, so the condition words neither overlap
		// the pill nor come and go as the drift passes.
		if right && s.headerShown() && !short && w.Temp != "" && left-r.s(driftAcross) < r.micPillRight(s)+r.s(12) {
			short = true
			continue
		}
		break
	}
	baseLeft := left
	left += drift.X
	x, ix := left, left // where the words start, and the icon
	if icon {
		if right {
			ix = left + lw + r.s(14)
		} else {
			x += mark + r.s(14)
		}
		r.weatherIcon(w.Condition, ix+mark/2, mid, mark)
		r.over.note(image.Rect(ix, mid-mark/2, ix+mark, mid+mark/2))
	}
	r.text(r.small, line, x, mid+r.s(11), dim)
	// A tap on it opens the forecast: the icon and the words, with a finger's room around them.
	r.setWeatherAt(image.Rect(left, mid-mark/2, left+width, mid+mark/2).Inset(-r.s(14)))
	r.weatherRight = right
	r.weatherDrawn = true
	r.weatherLeft, r.weatherBaseLeft, r.weatherFoot = left, baseLeft, mid+mark/2+r.s(10)
}

func (r *renderer) setDateAt(b image.Rectangle) {
	r.weatherMu.Lock()
	r.dateAt = b
	r.weatherMu.Unlock()
}

// dateTapped is whether a tap at p landed on the date under the home screen's clock, as last drawn.
func (r *renderer) dateTapped(p image.Point) bool {
	r.weatherMu.Lock()
	defer r.weatherMu.Unlock()
	return !r.dateAt.Empty() && p.In(r.dateAt)
}

// setTimersAt is where the running timers were drawn on the clock, whatever the timer style. A tap there
// opens the Alarms & Timers card, which lists every one of them: the clock shows at most three and "+n"
// for the rest, and a tap on them used to open nothing (D#850).
func (r *renderer) setTimersAt(b image.Rectangle) {
	r.weatherMu.Lock()
	r.timersAt = b
	r.weatherMu.Unlock()
}

// timersTapped is whether a tap at p landed on the clock's running timers, as last drawn.
func (r *renderer) timersTapped(p image.Point) bool {
	r.weatherMu.Lock()
	defer r.weatherMu.Unlock()
	return !r.timersAt.Empty() && p.In(r.timersAt)
}

func (r *renderer) setNextAt(b image.Rectangle) {
	r.weatherMu.Lock()
	r.nextAt = b
	r.weatherMu.Unlock()
}

// nextTapped is whether a tap at p landed on the Dashboard's next events, as last drawn.
func (r *renderer) nextTapped(p image.Point) bool {
	r.weatherMu.Lock()
	defer r.weatherMu.Unlock()
	return !r.nextAt.Empty() && p.In(r.nextAt)
}

func (r *renderer) setWeatherAt(b image.Rectangle) {
	r.weatherMu.Lock()
	r.weatherAt = b
	r.weatherMu.Unlock()
}

func (r *renderer) setTempAt(b image.Rectangle) {
	r.weatherMu.Lock()
	r.tempAt = b
	r.weatherMu.Unlock()
}

// weatherTapped is whether a tap at p landed on the home screen's weather, as last drawn.
func (r *renderer) weatherTapped(p image.Point) bool {
	r.weatherMu.Lock()
	defer r.weatherMu.Unlock()
	return !r.weatherAt.Empty() && p.In(r.weatherAt) || !r.tempAt.Empty() && p.In(r.tempAt)
}

func (r *renderer) setCameraSoundAt(b image.Rectangle) { r.drawnSound = b }
func (r *renderer) setCameraTalkAt(b image.Rectangle)  { r.drawnTalk = b }

// publishCameraTaps makes the finished frame's camera controls the ones a tap is matched against.
func (r *renderer) publishCameraTaps() {
	r.weatherMu.Lock()
	r.cameraSoundAt, r.cameraTalkAt, r.cameraButtonsAt = r.drawnSound, r.drawnTalk, r.drawnButtons
	r.weatherMu.Unlock()
}

// cameraButtonTapped is which of the camera page's action buttons, as last drawn, a tap at p landed on,
// or -1 for none. A button takes a finger a little outside it, less than half the gap to the next.
func (r *renderer) cameraButtonTapped(p image.Point) int {
	r.weatherMu.Lock()
	defer r.weatherMu.Unlock()
	for i, b := range r.cameraButtonsAt {
		if !b.Empty() && p.In(b.Inset(-r.s(4))) {
			return i
		}
	}
	return -1
}

// cameraTalkTapped is whether a tap at p landed on the camera page's Talk control, as last drawn.
func (r *renderer) cameraTalkTapped(p image.Point) bool {
	r.weatherMu.Lock()
	defer r.weatherMu.Unlock()
	return !r.cameraTalkAt.Empty() && p.In(r.fingerRoom(r.cameraTalkAt))
}

// fingerRoom is a camera control grown to what a finger on it hits: down to the screen's edge, which
// the bar sits just above, a little up, and a little to each side, less than half the gap between the
// two controls so that neither reaches the other.
func (r *renderer) fingerRoom(b image.Rectangle) image.Rectangle {
	side := r.s(4)
	return image.Rect(b.Min.X-side, b.Min.Y-r.s(12), b.Max.X+side, r.h)
}

// cameraSoundTapped is whether a tap at p landed on the camera page's sound control, as last drawn.
func (r *renderer) cameraSoundTapped(p image.Point) bool {
	r.weatherMu.Lock()
	defer r.weatherMu.Unlock()
	return !r.cameraSoundAt.Empty() && p.In(r.fingerRoom(r.cameraSoundAt))
}

// weatherMark is how big the corner's icon is: the height of the line it sits beside, so it reads as
// part of it rather than as a picture somebody put there. In Show 5 pixels, so it is drawn at
// r.s(weatherMark).
const weatherMark = 46

// conditionWords is the weather condition in words, in the screen's language (lib/locale).
func conditionWords(c string) string { return locale.Sky(c, screenLang()) }

// cornerClock keeps the time in view while words have the screen.
func (r *renderer) cornerClock(s scene) {
	r.cornerClockAt(s, r.margin+r.s(26))
}

// cornerClockAt is the corner clock with the time's baseline at y.
func (r *renderer) cornerClockAt(s scene, y int) {
	t := clockText(s.now)
	r.text(r.small, t, r.w-r.margin-r.width(r.small, t), y, dim)
}

// cornerClockDated is the corner clock with the day under it, for a screen somebody looks at for
// minutes rather than glances at: while music plays the big clock is gone, and the date went with it.
func (r *renderer) cornerClockDated(s scene) {
	r.cornerClock(s)
	d := locale.ShortDate(s.now, screenLang())
	// A line of the date's words under the clock's, so larger words keep the two apart.
	r.text(r.tiny, d, r.w-r.margin-r.width(r.tiny, d), r.margin+r.s(26)+r.grownForText(r.s(28)), dim)
}

// status is a phase title with an indicator that breathes while the device waits.
func (r *renderer) status(s scene, title string, breathe bool) {
	r.cornerClock(s)
	r.text(r.title, title, r.margin, r.s(120), amber)
	if breathe {
		// A bar under the title, its length rising and falling with a period of 1.6 s.
		t := float64(s.now.Sub(s.since).Milliseconds()) / 1600
		f := 0.55 + 0.45*math.Sin(2*math.Pi*t)
		full := r.w - 2*r.margin
		draw.Draw(r.dst, image.Rect(r.margin, r.s(140), r.margin+full, r.s(146)), image.NewUniform(ember), image.Point{}, draw.Src)
		draw.Draw(r.dst, image.Rect(r.margin, r.s(140), r.margin+int(float64(full)*f), r.s(146)), image.NewUniform(amber), image.Point{}, draw.Src)
	}
}

// words lays out what was heard, dimmed, and the reply beneath it, starting at top (in this panel's
// pixels) and stopping at the footer. A long reply is shrunk one step, and one still too long is shown a
// page at a time as the voice gets to it, said being how much of it has been said (replyPage).
func (r *renderer) words(heard, reply string, said float64, top int) {
	r.wordsIn(heard, reply, said, top, cream)
}

// wordsIn is words with the reply in ink: the accent for the line a failed request leaves in its place.
func (r *renderer) wordsIn(heard, reply string, said float64, top int, ink color.RGBA) {
	r.wordsInPage(heard, reply, said, top, ink, -1)
}

// wordsInPage is wordsIn for an answer that can be paged through: page is the one to show, from 1, or 0
// for the one the voice is on, and more than one get a counter at the foot. -1 is the voice's with no
// counter. It says which page it showed, from 1, and of how many; 0 and 0 with no reply on the screen.
func (r *renderer) wordsInPage(heard, reply string, said float64, top int, ink color.RGBA, page int) (at, pages int) {
	y := top
	maxW := r.w - 2*r.margin
	bottom := r.h - r.s(70)
	if heard != "" {
		heardRTL := isRTLText(heard)
		for _, line := range r.wrap(r.small, "“"+heard+"”", maxW) {
			if y+r.s(40) > bottom {
				break
			}
			r.text(r.small, line, r.lineStartXDir(r.small, line, heardRTL), y+r.s(30), dim)
			y += r.s(42)
		}
		y += r.s(18)
	}
	if reply == "" {
		return 0, 0
	}
	replyRTL := isRTLText(reply)
	face, lineH := r.body, r.s(52)
	lines := r.wrap(face, reply, maxW)
	if len(lines)*lineH > bottom-y {
		face, lineH = r.small, r.s(42)
		lines = r.wrap(face, reply, maxW)
	}
	fit := (bottom - y) / lineH
	if len(lines) > fit {
		// Paged: room at the end of each line for the "…" a page with more after it ends in.
		lines = r.wrap(face, reply, maxW-r.width(face, " …"))
	}
	if fit <= 0 || len(lines) == 0 {
		return 0, 0
	}
	pages = (len(lines) + fit - 1) / fit
	if at = min(page, pages); at < 1 {
		at = replyPageOn(lines, fit, said) + 1
	}
	if page >= 0 && pages > 1 {
		label := fmt.Sprintf("‹  %d / %d  ›", at, pages)
		r.text(r.tiny, label, (r.w-r.width(r.tiny, label))/2, r.h-r.s(32), dim)
	}
	for _, line := range replyPageAt(lines, fit, at-1) {
		r.text(face, line, r.lineStartXDir(face, line, replyRTL), y+lineH-r.s(12), ink)
		y += lineH
	}
	return at, pages
}

// headerH is the strip at the very top of the panel that the header keeps itself inside.
//
// Most pages begin their own content at the margin — the weather corner, the corner clock, the
// ringing page's title all start there — so the header sits above them and no page has to make room
// for it. Two pages do draw this high: the weather page's art and the settings sheet's card. The
// weather page is drawn over, which is what the pill is for; the sheet is left alone entirely.
const headerH = 36

// header is the top edge: what is true of the device whatever page is showing.
//
// It is drawn last and over everything, including a call and a ringing alarm. Those are not
// exceptions to tell somebody about a cut microphone — they are the moments it matters most, since a
// ringing alarm that cannot hear "stop" looks exactly like one that can.
//
// The strip is filled before the words are drawn, so the line stays readable over a photo, a camera
// view or a sunrise. On an ordinary page that fill is the background and nothing shows but the words.
func (r *renderer) header(s scene) { r.headerAt(s, r.s(4)) }

// headerPillAt returns where header(s) draws the centered status pill when no add-on page is up
// (such as on the clock or an add-on home face), or empty when there is no pill.
func (r *renderer) headerPillAt(s scene) image.Rectangle {
	if s.showSheet {
		return image.Rectangle{}
	}
	pw := r.headerPillWidth(s)
	if pw == 0 {
		return image.Rectangle{}
	}
	y := r.s(4)
	return image.Rect((r.w-pw)/2, y, (r.w+pw)/2, y+r.s(28))
}

// headerAt is the header's pill with its top at y.
func (r *renderer) headerAt(s scene, y int) {
	// The settings sheet is the one page that says this better itself: it has a Microphone row,
	// reading "Muted" or "Listening", with the switch that changes it. A strip over the top of the
	// sheet would say the same thing worse and cut the top off its card.
	if s.showSheet {
		if !s.addonMicShown() {
			return
		}
		// Keep the compact listening mark visible over the settings sheet while room audio flows
		// to an add-on, without drawing the mute/link text strip that the sheet already shows.
		pw := r.s(36)
		pill := image.Rect((r.w-pw)/2, y, (r.w+pw)/2, y+r.s(28))
		r.roundButton(pill, float64(r.s(14)), walnut)
		r.drawAddonListeningMark(pill.Min.X+pill.Dx()/2, pill.Min.Y+pill.Dy()/2, r.s(16), colAddonListening)
		r.marked = true
		return
	}

	// The microphone off, what the device has lost (link_status.go), and an add-on listening to the
	// room (mic1): one pill for all of them, so they never overprint each other.
	pw := r.headerPillWidth(s)
	if pw == 0 {
		return
	}
	line := headerLine(s)

	// A pill behind the words (or listening mark) rather than a band across the panel. The weather
	// page and the sunrise draw art that reaches the top edge, and a full-width fill cuts a slot
	// through it; a pill only takes the space it needs, and on a plain page it is the background and
	// does not show.
	pad := r.s(14)
	pill := image.Rect((r.w-pw)/2, y, (r.w+pw)/2, y+r.s(28))
	if at := r.addonPillAt(s); !at.Empty() {
		// Over an add-on's page, in its name bar beside the way out, clear of the add-on's name.
		pill = at
	}
	fill, ink := walnut, amber
	if s.micOffSaid() {
		// The microphone off is red with black words, the way a mute light is red: 5.7 to 1, readable
		// at the pill's size over any page. The night clock has no header (redClockPage returns before
		// it), so this never lights a dark bedroom.
		fill, ink = muteRed, color.RGBA{0, 0, 0, 0xff}
	}
	r.roundButton(pill, float64(r.s(14)), fill)
	switch {
	case s.addonMicShown() && line == "":
		r.drawAddonListeningMark(pill.Min.X+pill.Dx()/2, pill.Min.Y+pill.Dy()/2, r.s(16), colAddonListening)
	case s.addonMicShown():
		markW, gap := r.s(14), r.s(8)
		r.drawAddonListeningMark(pill.Min.X+pad+markW/2, pill.Min.Y+pill.Dy()/2, r.s(16), colAddonListening)
		r.text(r.tiny, line, pill.Min.X+pad+markW+gap, pill.Min.Y+r.s(21), ink)
	default:
		r.text(r.tiny, line, pill.Min.X+pad, pill.Min.Y+r.s(21), ink)
	}
	if s.linkDown == linkPortal {
		r.setPortalPill(pill)
	}
	r.marked = true
}

// muteRed is the header pill's fill while the microphone is off.
var muteRed = color.RGBA{0xf4, 0x43, 0x36, 0xff}

// playingWord is what the footer says about the music: empty when nothing is playing.
func playingWord(s scene) string {
	switch {
	case s.strip:
		return "" // the strip says it, and the footer is under it
	case s.playing:
		return tr("music_playing")
	case s.paused:
		return tr("music_paused")
	}
	return ""
}

// callButtonRect is the clock's Call button: a round one in the bottom-left corner, in the gap between
// the date and the footer's line. At 76 it reached up into the date on a Show 5, where a long date
// line starts near the left edge and a tap on its first letters opened a call; 56 fits under it, and
// the tap target is still wider than the button (display.go takes touches 12 around it).
func (r *renderer) callButtonRect() image.Rectangle {
	side := r.s(56)
	return image.Rect(r.margin, r.h-r.s(44)-side, r.margin+side, r.h-r.s(44))
}

// callButtonDraw draws it: the call green, with a handset, raised off whatever is behind it.
func (r *renderer) callButtonDraw() {
	b := r.callButtonRect()
	rad := float64(b.Dx()) / 2
	r.roundShadow(b, rad, r.sf(10), r.s(3), shadowAlpha())
	// Pressed as far round it as a tap on it reaches (Display.gesture).
	on := r.press.on && r.press.at.In(b.Inset(-r.s(12)))
	r.roundFill(b, rad, r.pressTinted(on, shift(answerGreen, 16), cream), r.pressTinted(on, shift(answerGreen, -12), cream))
	r.roundHighlight(b, rad)
	icon := r.s(32)
	r.mdiIcon("phone", b.Min.X+(b.Dx()-icon)/2, b.Min.Y+(b.Dy()-icon)/2, 32, cream)
}

// playingButton is where the footer's word for the music sits: the right end of the bottom edge. The
// whole of it is the target, because the word moves when a connected device is named beside it.
func (r *renderer) playingButton() image.Rectangle {
	return image.Rect(r.w-r.s(280), r.h-r.s(42), r.w, r.h-r.s(4))
}

// footer is the bottom edge: what is playing, and what the page underneath is having trouble with.
//
// The microphone used to be here. It moved to the header, because the footer is drawn by two of the
// pages and the microphone is true on all of them.
func (r *renderer) footer(s scene) {
	y := r.h - r.s(24)
	switch {
	case s.setupAsking && s.takes.Up() && s.takes.Run:
		r.text(r.tiny, tr("record_wake_word"), r.margin, y, amber)
	case s.setupAsking && s.takes.Up():
		r.text(r.tiny, tr("record_takes_of_a_word"), r.margin, y, amber)
	case s.setupAsking && s.join.Up():
		r.text(r.tiny, tr("ui_house_word_offered"), r.margin, y, amber)
	case s.setupAsking:
		r.text(r.tiny, tr("ui_setup_footer_asking"), r.margin, y, amber)
	case s.missed != "":
		r.text(r.tiny, s.missed, r.margin, y, amber)
	case s.slideshowTrouble != "":
		r.text(r.tiny, s.slideshowTrouble, r.margin, y, dim)
	}
	right := playingWord(s)
	if s.nowPlaying && (s.libraryWord != "" && !s.modernMusic || s.spoken) {
		// The Library button has this corner, or the speed button; the page says itself what is playing.
		// (The modern page has the Library button beside the star instead.)
		return
	}
	if s.bt.Connected != "" {
		if right != "" {
			right += "  ·  "
		}
		right += "BT " + s.bt.Connected
	}
	if right != "" {
		r.text(r.tiny, right, r.w-r.margin-r.width(r.tiny, right), y, dim)
	}
}
