//go:build spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/remind"
	"github.com/HuskerMinion/techo5/echod/internal/feature/takes"
	"github.com/HuskerMinion/techo5/echod/internal/feature/talkback"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// The round panel: everything is laid out from its center, and nothing may sit where the circle
// cuts it off.
const (
	side   = 480
	center = side / 2
	rimOut = 236 // outer edge of the status ring
	rimIn  = 222 // inner edge
)

var (
	colBackground = color.RGBA{10, 13, 18, 255}
	colText       = color.RGBA{236, 240, 244, 255}
	colDim        = color.RGBA{128, 138, 150, 255}
	colTrack      = color.RGBA{34, 40, 48, 255}
	colListening  = color.RGBA{58, 160, 255, 255}
	colThinking   = color.RGBA{64, 214, 230, 255}
	colReplying   = color.RGBA{60, 203, 127, 255}
	colMuted      = color.RGBA{229, 72, 77, 255}
	colMutedSoft  = color.RGBA{120, 34, 38, 255} // the subtle muted ring: still red, a fraction of the light
	colTimer      = color.RGBA{255, 176, 32, 255}

	// colAccent is the Show's Ember accent, for the AM/PM beside the time as the Show sets it.
	colAccent = color.RGBA{0xf0, 0x5a, 0x3c, 255}
)

// ampmGap is the space between the time and its AM/PM.
const ampmGap = 10

// timeLine draws the time centered on the face at baseline, with its AM/PM beside it in the time's
// own color (the Spot's colors cannot be chosen, and a red AM/PM by a white time read as a mistake); on a 24-hour clock the time stands alone. At a large text size the two
// move left together as far as it takes to keep the AM/PM on the face.
func (r *roundRenderer) timeLine(now time.Time, baseline int) {
	hm, s := clockHM(now), clockSuffix(now)
	hw := r.width(r.clock, hm)
	x := center - hw/2
	if s != "" {
		x -= max(0, x+hw+ampmGap+r.width(r.title, s)-(2*center-ampmEdge))
		r.text(r.title, s, x+hw+ampmGap, baseline, colText)
	}
	r.text(r.clock, hm, x, baseline, colText)
}

// ampmEdge is how far in from the face's edge an AM/PM ends at the most: inside the ring around it.
const ampmEdge = 48

type roundScene struct {
	// addonPage is an add-on's page, when one is up and nothing more pressing is; addonFace is an
	// add-on's page drawn in the clock's place as the home screen (face1); addonCard the newest
	// add-on's card over the clock face or the night clock (addon_screen_spot.go).
	addonPage *addonPageView
	addonFace *addonFaceView
	addonCard *addonCardView

	// notifyPulse is how strongly a ringing critical notification pulses red (notifyPulse), 0 for none.
	notifyPulse float64
	// firstRunUp is first run still to do (firstrun_spot.go), and firstRun the step it shows.
	firstRunUp bool
	firstRun   firstRunView

	pin pinView // the settings lock's PIN pad (pin.go), over everything but a call or a ring
	// The dashboard face: whether it is up, how it is shown, and what it shows.
	showDash   bool
	dashMode   config.DashboardMode
	dash       dashboard.View
	drawn      dashboard.Drawn
	picFx      skyFx // the weather over its pictures that ask for it (picture_weather.go)
	dashScroll int
	dashAdjust dashAdjusting
	rooms      roomsView

	now            time.Time
	phase          string // idle, listening, thinking, replying, lingering
	heard, reply   string
	failed         string     // why the request failed, while its line lingers in the answer's place (turn_failed.go)
	said           float64    // how much of the reply the voice has said, 0 to 1 (voice.Spoken)
	eq             *eqView    // a turn's picture, when turns are drawn as the wave or the bars
	longer         longerView // longer listening under way, its sign (turn_longer.go)
	cue            string     // a turn's phase, when turns are a cue over the face and phase is idle (turn_cue.go)
	turnOver       bool       // a page-replacing turn screen drawn over an add-on's page opened during this turn (turn_cue.go)
	muted          bool
	mutedSubtle    bool   // the muted ring drawn thin and dim (mutering_spot.go)
	linkDown       string // what the device has lost, its Wi-Fi or Home Assistant, for the clock faces to say (link_status.go)
	noIdleRing     bool   // no gray track while nothing else is on the rim (rimdot_spot.go)
	listening      bool   // the room is being listened to in a browser (feature/babymon)
	addonListening bool   // an add-on is receiving room audio right now (mic1, addon_mic.go)
	playing        bool
	paused         bool
	volume         int
	maxVolume      int
	showVolume     bool
	timers         []timer.Countdown
	menuOpen       bool
	menuMode       menuMode
	menuSel        int     // the chosen item, at or turning to the top
	menuRot        float64 // the dial's rotation, radians clockwise

	timerRinging bool

	weather  home.Weather
	forecast forecastDays

	// calToday and calNext are the calendar face's events (calendar_spot.go), calOrder the calendars
	// shown, which gives each its color.
	calToday, calNext []hass.Event
	calOrder          []string

	// nowPlaying is the idle face given to music; radio what it and the station list show;
	// radioSel the list's row in the middle; radar the rain map, radarOn the weather face turned to it.
	nowPlaying bool
	radio      home.Radio
	radioSel   int
	radar      home.RadarView
	radarOn    bool
	// faved is whether the music face's star is filled (display_spot_strip.go).
	faved bool
	// noStar leaves the star off Now Playing (starless).
	noStar bool

	camera     home.CameraView
	showCamera bool
	cameraLive bool // the camera dot: the sensor is running, or with Only when watched, a picture is going out

	// cameraSound is whether that view has a sound of its own at all, which is when its control is drawn;
	// cameraSoundLive is whether that sound is playing or on its way, which is what the control says: Mute
	// while it is, and Unmute when it is not. Drawn for both, because a sound that is not playing has to
	// be askable-for from the screen — muting it must not be a door that only closes.
	cameraSound     bool
	cameraSoundLive bool

	// talkOffered is whether that view has Talk (feature/talkback), and talk is where a talk is.
	talkOffered bool
	talk        talkback.State

	// camButtons are that view's action buttons as this frame draws them (camera_buttons.go).
	camButtons []camButtonFace

	btPairing bool

	// call is the phone: while one rings, is placed or is up, its face is over everything. atDoor is
	// the doorbell pressed during it, which the call's face says rather than ringing (feature/doorbell).
	call   phone.State
	atDoor bool

	// ringing is a timer or an alarm sounding: its face is over everything but a call.
	ringing ringing

	// cameras is the camera list and cameraSel its row in the middle, while the list is open.
	cameras   []config.Camera
	cameraSel int

	// phoneReady is whether the phone is signed in, houseReady whether this device has a house word;
	// callButton is the face's Call button switched on; contacts are who Call lists (while it is open),
	// contactCount how many there are.
	phoneReady      bool
	contacts        []phone.Callee
	sky             skyFx // the weather face's sky moving (weatherfx.go)
	sunRise, sunSet time.Time
	sunOK           bool
	sunPlaced       bool
	houseReady      bool
	callButton      bool
	contactCount    int
	contactTop      int // the first contact shown

	// slideshow is Background mode's current photo, drawn under the clock face in place of the flat
	// background. slideshowScreensaver is Screensaver mode's, taking the whole face; slideshowOverlay
	// is its clock size.
	slideshow            *image.RGBA
	slideshowScreensaver *image.RGBA
	slideshowOverlay     string
	// slideshowClockAt is where the clock sits (config.Slideshow.OverlayAt); the photo's date and place go to
	// the other side (#573).
	slideshowClockAt string
	// slideshowCaptions are when and where the screensaver's photo was taken, to write over it.
	slideshowCaptions []home.PhotoCaption
	// slideshowCollageTitle is the "On this day · 2018 · 2015" line for a memories collage.
	slideshowCollageTitle string
	// photoWordsShort is how far short of there slideshowCaptions and slideshowCollageTitle are, in 256ths,
	// while they fade in (words_fade.go); 0 when they are there.
	photoWordsShort int
	// photoHide is the long-press hide sheet over a slideshow photo (photo_hide_spot.go).
	photoHide *photoHideView
	// saverWeather puts the weather with the screensaver's clock (#502).
	saverWeather bool
	// saverCountdown draws how much of the photo's time has gone, saverDone of it (#656).
	saverCountdown bool
	saverDone      float64
	// saverStep is how often the countdown has moved far enough to be drawn again (countdownStep).
	saverStep time.Duration

	// slideshowTrouble is why the slideshow has no photo, once it has given up looking.
	slideshowTrouble string

	// missed is a ring that fell due while the device could not sound it, said under the clock.
	missed string

	// announceReady is whether this house has a word set, announceRecording whether this device is
	// taking an announcement now, announcePeers how many others are listening, and announcement one
	// that arrived and is still showing.
	announceReady     bool
	announceRecording bool
	announcePeers     int
	announcement      announce.Message
	showAnnouncement  bool

	// reminder is one going off, with showReminder saying so; reminderFrom is the device it was set
	// on when that was another one, and reminderScroll how far its words are dragged up.
	reminder       remind.Reminder
	showReminder   bool
	reminderFrom   string
	reminderScroll int

	// notification is a notification of words from Home Assistant (feature/notify), with
	// showNotification saying one is up; a picture notification is the camera face instead.
	notification     notify.Notification
	showNotification bool

	// alerts are the weather alerts at home and nearby (the clock's pill, the rain map's pill and
	// shapes); showAlert is the alert face, on alertIdx of them, scrolled alertScroll lines.
	alerts      home.AlertView
	showAlert   bool
	alertIdx    int
	alertScroll int

	// setupAsking is the setup page asking something of whoever is at the device: a browser waiting to
	// be let in, or takes of a word to start or a recording of them running (takes, when nobody is
	// waiting to be let in). Said on the face so that a request for a press is never something only the
	// browser knows about. join is an offer of the house word waiting for an answer here
	// (feature/houseword), when no browser is waiting to be let in.
	setupAsking bool
	takes       takes.Card
	join        houseword.Ask

	// portal is the sign-in page of a hotel's or guest network while it is up (portal_spot.go), under
	// a browser's question and over everything after it.
	portal *portalView

	// sunrise is how far the light before an alarm has come, 0 to 1, and sunriseFace whether the sun
	// is drawn with a face on it.
	sunrise     float64
	sunriseFace bool

	// redClock is the night as the red clock alone, in redStyle at redBrightness (render_night_spot.go),
	// where nothing else has to be shown.
	redClock      bool
	redStyle      string
	redBrightness int
	// nightInfo has a notification shown on the night clock, in the night's tone (render_night_spot.go).
	nightInfo bool
	// nextAlarm is the alarm the clock says, by day and by night (night_alarm_spot.go); nil for none.
	nextAlarm *alarm.Upcoming

	// style is what the clock style in force shows beyond the time (clock_style.go).
	style styleFacts

	// artFx is the weather moving over the weather art, when the slideshow shows it (weather_art.go).
	artFx skyFx

	// sheetOpen is the settings screen up, sheetGrid its six categories rather than one; sheet what
	// it shows.
	sheetOpen, sheetGrid bool
	sheet                sheetView

	// The video face (video_spot.go): as the Show's scene has it.
	video         video.State
	showVideo     bool
	videoLive     bool
	videoHeld     bool // as the Show's scene has it
	videoKeep     bool // as the Show's scene has it
	videoWaiting  bool // as the Show's scene has it
	videoControls bool
	videoSeek     seekView
	videoFit      bool
	showVideoAsk  bool
	videoAsk      videoAsk

	// press is a finger on the face, shown on what it is on (press.go).
	press pressView

	// volTarget is what Now Playing's volume ring sets (modeMusicVolume, volume_spot.go).
	volTarget volumeTarget
}

type roundRenderer struct {
	nightBuf                         *image.RGBA // the night layer kept between frames (nightLayerFor)
	paint                                        // the canvas, and the settings screen's tap zones
	addon                            addonDrawn  // the add-on page's and card's layouts, and where they were drawn
	squeeze                          *image.RGBA // a face drawn whole before it is drawn smaller over an add-on's card
	callDrawn                        bool        // the frame last drawn has the Call button on it; for taps
	clock, title, body, small, label font.Face
	tiny                             font.Face
	mid                              font.Face // the screensaver's Medium clock, between small and clock

	// secrets is where the frame last drawn showed the hotspot's password and its code, covered in
	// screenshots (portal_spot.go); under zmu.
	secrets []image.Rectangle
	// reminderMax is how far a reminder's words could scroll in the frame last drawn; under zmu.
	reminderMax int
	// alertPillAt is where an alert pill was drawn in the frame last drawn, for a tap, and alertMax how
	// far the alert face could scroll; under zmu. shapes are the alert shapes over the rain map.
	alertPillAt image.Rectangle
	alertMax    int
	shapes      alertOverlay

	wb *waveBuf // the wave turn screen's working memory, kept between frames

	// cameraSoundAt is where the camera page's sound control was drawn in the frame last drawn, for a
	// tap, under zmu; empty when there was no control to draw.
	cameraSoundAt image.Rectangle

	// cameraTalkAt is the same for the Talk control.
	cameraTalkAt image.Rectangle

	// cameraButtonsAt is the same for the action buttons, in their order.
	cameraButtonsAt []image.Rectangle

	// drawnSound, drawnTalk and drawnButtons are those in the frame being drawn, published when it is
	// done, so that a tap while a frame draws never finds them missing (see the Show's renderer).
	drawnSound, drawnTalk image.Rectangle
	drawnButtons          []image.Rectangle

	// styleFaces are the clock styles' faces, made as they are first needed (render_styles_spot.go).
	styleFaces map[spotFaceKey]font.Face

	// washed is the weather art with its wash on, kept for the frames drawn in the same second;
	// artDrawn is weather moving over the art in the frame last drawn, which wants the next one soon.
	washed   washedArt
	artDrawn bool

	// glow is the Glow style's images, kept between frames (glow.go).
	glow glowBuffers
	// nixie is the Nixie style's tubes, kept between frames (nixie.go).
	nixie nixieTubes
	// figures is the Stack and Overlap styles' figures, likewise (figures.go).
	figures figureShapes
	// driftCanvas is the spare canvas a clock face is drawn on to move it a few pixels
	// (clock_drift_spot.go), kept between frames.
	driftCanvas *image.RGBA
	// videoZones are the video face's controls as last drawn, under zmu, and videoOver what of the
	// canvas goes over the picture (render_video_spot.go).
	videoZones []videoZone
	videoOver  image.Rectangle
	// covers is the lines and rings drawn each frame, as pixels and coverage (cover_spot.go).
	covers coverCache
	// seekBars is the video's bar to seek on, as the Show's renderer has it (seekbar.go).
	seekBars seekBars
}

func newRoundRenderer(dst *image.RGBA) *roundRenderer {
	r := &roundRenderer{paint: paint{dst: dst, w: side, h: side, round: true,
		rowCard: image.Rect(spotCardLeft, 0, spotCardRight, side)}}
	k, _ := r.fontChanged()
	r.makeFaces(k)
	return r
}

// makeFaces makes the renderer's faces in the font named (font.go).
func (r *roundRenderer) makeFaces(k fontKey) {
	face := func(bold bool, size float64) font.Face {
		fc := k.face(bold, size)
		if fc == nil {
			panic("no font face at all, not even Go's")
		}
		return fc
	}
	r.font, r.fontGen, r.textSize, r.fc, r.styleFaces = k.name, k.gen, k.size, spotFaces(k), nil
	r.clock = face(true, 104)
	r.mid = face(true, 64)
	r.title = face(true, 34)
	r.body = face(false, 26)
	r.small = face(false, 24)
	r.label = face(true, 20)
	r.tiny = face(false, 16)
}

// useFont makes the faces again when the screen font, the owner's own fonts or the text size have
// changed since they were made, so a new choice is drawn from the next frame on.
func (r *roundRenderer) useFont() {
	if k, changed := r.fontChanged(); changed {
		r.makeFaces(k)
	}
}

func (r *roundRenderer) draw(s roundScene) {
	r.useFont()
	r.press = s.press
	// The video's bar to seek on is only one this frame draws, from when it is done (seekbar.go).
	r.seekBars.begin()
	defer r.seekBars.publish()
	defer r.listeningDot(s) // over everything, however the frame ends
	if !(s.menuOpen && s.menuMode == modeWeather && s.radarOn) {
		r.shapes = alertOverlay{} // kept only while the rain map is up
	}
	r.videoOver = image.Rectangle{}
	r.setCaptionsAt(image.Rectangle{}) // until a frame draws them (render_cue_spot.go)
	r.wordsFade.begin()
	r.picSky.begin(s.picFx, s.now)
	defer r.picturesEnd()
	// Where an add-on's page, face or card was is nothing to tap once something else is drawn there.
	defer r.longerSign(s) // over everything, whatever the frame turns out to be
	r.addonForget(&r.addon, s.addonPage == nil, s.addonCard == nil)
	faceDrawn := false
	defer func() {
		if !faceDrawn {
			r.addonForgetFace(&r.addon, true)
		}
	}()
	r.zmu.Lock()
	r.secrets = r.secrets[:0]
	r.zmu.Unlock()
	// A video is over everything it is not covered by (video_spot.go decides which): the picture is
	// the face, with no rim.
	if s.showVideo {
		r.clearCameraSoundTap()
		r.publishCameraTaps()
		r.videoOver = r.videoFace(s)
		return
	}
	r.zmu.Lock()
	r.videoZones = nil
	r.zmu.Unlock()
	fillCanvas(r.dst, colBackground)
	r.callDrawn, r.artDrawn = false, false
	r.clearAlertTaps()
	r.clearCameraSoundTap()
	defer r.publishCameraTaps()

	// A cue turn's rim and captions go over the face it was on, when that face is one to be looked at
	// rather than answered, the night clock included (render_cue_spot.go).
	defer r.turnCue(s)

	// The red night clock is the whole face: nothing else, not even the rim, is drawn over it.
	if s.nightClockFace() {
		r.nightFace(s)
		r.addonCardSpot(s)
		return
	}

	// Muted is drawn last, over whatever the face turns out to be: see mutedRim.
	defer func() {
		if s.muted {
			r.mutedRim(s.mutedSubtle)
		} else if s.addonListening {
			r.addonListeningPill()
		}
	}()

	if s.call.Phase != phone.Idle {
		r.callFace(s)
		return
	}
	if s.ringing.any() {
		r.ringFace(s)
		return
	}
	// A browser waiting to be let in: the answer is a tap here, since this device has no button for
	// it. Under a call and under a ringing alarm, both of which are somebody already being answered.
	if s.pin.open {
		r.pinFace(s.pin)
		return
	}
	if s.setupAsking {
		switch {
		case s.takes.Up():
			r.takesFace(s)
		case s.join.Up():
			r.joinFace(s)
		default:
			r.setupAskFace(s)
		}
		return
	}
	if s.portal != nil {
		r.portalFaceSpot(s)
		return
	}
	if s.showVideoAsk {
		r.videoAskFace(s)
		return
	}
	if s.firstRunUp {
		r.firstRunFaceSpot(s.firstRun, s.now)
		return
	}
	// This device taking an announcement, then one that arrived: both take the face, since a circle
	// has no corner to put them in. Under a call and under a ringing alarm, which wait on somebody.
	if s.announceRecording {
		r.recordingFace(s)
		return
	}
	// A critical notification over a reminder and an announcement: it rings until it is answered, and
	// its face is how. A camera view is still over it, as over any notification.
	if s.showNotification && s.notification.Critical && !s.showCamera {
		r.notifyFace(s)
		return
	}
	// A reminder over an announcement: it was set for now, for somebody here, and it stays until it
	// is dealt with, where an announcement goes by itself.
	if s.showReminder {
		r.reminderFace(s)
		return
	}
	if s.showAnnouncement {
		r.announceFace(s)
		return
	}
	// A notification takes the face as an announcement does, under it and under a reminder. A camera
	// view wins over a card: the card stays up underneath and shows when the view ends. (A picture
	// notification is itself a camera view, and has no card.)
	if s.showNotification && !s.showCamera {
		r.notifyFace(s)
		return
	}
	// Under a camera: one shown by Home Assistant (a doorbell) comes up over an alert already up.
	if s.showAlert && !s.showCamera {
		r.alertFace(s)
		return
	}
	if s.sheetOpen {
		r.sheetFace(s)
		return
	}
	if s.addonPage != nil {
		r.addonPageSpot(s)
		return
	}
	// Under the ring menu a finger is on the menu, not on the face it dims.
	r.press.on = s.press.on && !s.menuOpen
	r.rim(s)
	switch {
	case s.showCamera && !s.showVolume:
		r.cameraView(s)
		r.rim(s) // the view clears the panel; the rim still says muted or listening
	case s.showVolume:
		r.volume(s)
		if s.showCamera && s.talkOffered {
			// The volume over a talk is the person talking turning it: the talk goes on under it.
			talkback.Get().Seen(s.camera.Entity)
		}
	case s.eq != nil:
		r.turnFace(s)
	case s.phase == "listening" || s.phase == "thinking" || s.phase == "replying" || s.phase == "lingering":
		r.conversation(s)
	case s.showDash:
		r.dashFace(s)
		r.rim(s) // the page clears the panel; the rim still says muted or listening
	case s.nowPlaying:
		r.nowPlayingFace(s)
	case s.slideshowScreensaver != nil:
		r.slideshowScreensaverFace(s)
	default:
		if s.sunrise > 0 {
			// The light before an alarm takes the whole face: the panel is the lamp in the room.
			r.sunriseFace(s, s.sunrise, s.sunriseFace)
			break
		}
		if s.addonFace != nil {
			r.addonFaceSpot(s)
			faceDrawn = true
			r.addonCardSpot(s)
			break
		}
		if s.slideshow != nil {
			r.fadeWords(s.photoWordsShort, s.slideshow, s.now.Unix(), func(words bool) {
				r.slideshowBackground(s.slideshow)
				r.artWeather(s)
				if words {
					r.collageTitleSpot(s)
				}
			})
		}
		// The face wanders a few pixels against image retention (clock_drift_spot.go); the Call button,
		// drawn after it, stays put.
		r.drifted(spotClockDrift(s.now, s.callButton && !s.menuOpen && s.phase == "idle"), func() {
			r.readableOver(s.slideshow, colBackground, slideshowWash, func() { r.clockFace(s) })
		})
		if s.callButton && !s.menuOpen && s.phase == "idle" {
			r.callButtonFace()
			r.callDrawn = true
		}
		r.addonCardSpot(s)
	}
	if s.photoHide != nil && !s.menuOpen {
		r.photoHideFace(s.photoHide)
	}
	if s.menuOpen {
		r.press.on = s.press.on
		r.menu(s)
	}
	if s.cameraLive {
		r.cameraDot()
	}
}

// rim is the status ring: red while muted, the conversation's color while one runs, the soonest
// timer's time left, or a quiet track.
// mutedRim says the microphones are cut, over the top of anything.
//
// This device has no mute light - its button is the keypad's power key and there is no lamp behind
// it - so the rim is the only place the state can be seen at all. It used to be drawn with the rest
// of the rim, which meant it disappeared behind a call, a ringing alarm, the settings sheet and an
// announcement: every face that takes the whole circle. An announcement was the worst of them,
// because a house full of devices announcing at each other is exactly when somebody reaches for the
// mute button and wants to know whether it took. Subtle is a thin, dim ring at the outer edge, for a
// dark room where the full one lights the walls.
func (r *roundRenderer) mutedRim(subtle bool) {
	if subtle {
		r.arc(rimOut-mutedSoftWidth, rimOut, 0, 2*math.Pi, colMutedSoft)
		return
	}
	r.arc(rimIn, rimOut, 0, 2*math.Pi, colMuted)
}

// spotListeningPillRect is where the Spot's compact listening mark pill sits inside the top rim.
var spotListeningPillRect = image.Rect(center-16, 26, center+16, 50)

// addonListeningPill draws the compact listening mark pill just inside the top of the Spot's rim
// while an add-on is receiving room audio (mic1). Never drawn while muted; on the red night clock
// nightFace draws a small dimmed mark in the night clock's own red instead.
func (r *roundRenderer) addonListeningPill() {
	pill := spotListeningPillRect
	r.roundButton(pill, 12, colTrack)
	r.drawAddonListeningMark(center, 38, 14, colAddonListening)
}

func (r *roundRenderer) rim(s roundScene) {
	// A cue turn is the rim alone: the face under it is the idle one.
	phase := s.phase
	if s.cue != "" {
		phase = s.cue
	}
	switch {
	case s.muted:
		r.mutedRim(s.mutedSubtle)
	case s.failed != "":
		// A request that failed: the whole rim in the mute's red, the one color on it that says
		// something is wrong, around the line that says what (failedWords).
		r.arc(rimIn, rimOut, 0, 2*math.Pi, colMuted)
	case phase == "listening":
		pulse := 0.55 + 0.45*math.Sin(float64(s.now.UnixMilli())/180)
		r.arc(rimIn, rimOut, 0, 2*math.Pi, fade(colListening, pulse))
	case phase == "thinking":
		start := math.Mod(float64(s.now.UnixMilli())/300, 2*math.Pi)
		r.arc(rimIn, rimOut, 0, 2*math.Pi, colTrack)
		r.arc(rimIn, rimOut, start, start+math.Pi/2, colThinking)
	case phase == "replying":
		r.arc(rimIn, rimOut, 0, 2*math.Pi, colReplying)
	case s.btPairing:
		pulse := 0.45 + 0.55*math.Abs(math.Sin(float64(s.now.UnixMilli())/500))
		r.arc(rimIn, rimOut, 0, 2*math.Pi, fade(colBluetooth, pulse))
	case len(s.timers) > 0 && s.timers[0].Total > 0:
		t := s.timers[0]
		left := float64(t.Left) / float64(t.Total)
		r.arc(rimIn, rimOut, 0, 2*math.Pi, colTrack)
		r.arc(rimIn, rimOut, 0, 2*math.Pi*math.Min(math.Max(left, 0), 1), colTimer)
	case s.style.style() == styleSun && s.style.sunOK && s.phase == "idle" && !s.nowPlaying && !s.showCamera && !s.showDash:
		r.sunRim(s)
	case s.noIdleRing: // the rim stays dark
	default:
		r.arc(rimIn, rimOut, 0, 2*math.Pi, colTrack)
	}
}

func (r *roundRenderer) clockFace(s roundScene) {
	defer r.styleNameTag(s)
	style := s.style.style()
	if isAddonFace(style) {
		style = styleClassic
	}
	// An add-on's card along the foot of the face: the classic face moves its time and date up clear of
	// it (classicClockFace); every other face, laid out for the whole circle, is drawn whole and smaller
	// above the card (addonSqueezed), so nothing of it is under the card.
	if top := r.addonCardTop(s); top > 0 && (style != styleClassic || (clockAtFoot() && footStyle(style))) {
		r.addonSqueezed(top-10, func() { r.clockFaceWhole(s) })
		return
	}
	r.clockFaceWhole(s)
}

// clockFaceWhole is the clock face in the style in force, laid out for the whole circle.
func (r *roundRenderer) clockFaceWhole(s roundScene) {
	style := s.style.style()
	if isAddonFace(style) {
		style = styleClassic
	}
	if clockAtFoot() && footStyle(style) {
		r.footClockFace(s, style)
		return
	}
	if style != styleClassic {
		r.styledClockFace(s, style)
		return
	}
	r.classicClockFace(s)
}

// classicClockFace is the clock face as it has always been: the time, the date and the weather.
func (r *roundRenderer) classicClockFace(s roundScene) {
	now := s.now
	r.alertPill(s.alerts.Here, clockPillY)
	// An add-on's card along the foot of the face: the time and the date move up clear of it, and the
	// lines that go under the date (the weather, a timer, a missed call) wait under the card.
	up, under := 0, true
	if top := r.addonCardTop(s); top > 0 {
		up, under = max(0, 290+14-top), false
	}
	r.timeLine(now, 240-up)
	r.centered(r.small, locale.LongDate(now, screenLang()), 290-up, colDim)
	if !under {
		r.statusWord(s, 118)
		return
	}

	line := 332
	if weatherLine(s.weather) != "" {
		r.clockWeather(s.weather, line)
		line += 38
	}
	if len(s.timers) > 0 {
		t := s.timers[0]
		r.centered(r.body, fmt.Sprintf(tr("timer_left_s"), clockDuration(t.Left)), line, colTimer)
		line += 34
	}
	// The next alarm, unless what still comes under it would then not fit the circle.
	after := 0
	for _, more := range []string{s.missed, s.slideshowTrouble} {
		if more != "" {
			after += 34
		}
	}
	if next := nightAlarmText(s.nextAlarm, now, screenLang()); next != "" && line+after <= dayAlarmFoot {
		r.centered(r.fitted(false, dayAlarmMost, next, footRoom(line)), next, line, colDim)
		line += 34
	}
	if s.missed != "" {
		r.centered(r.small, s.missed, line, colTimer)
		line += 34
	}
	if s.slideshowTrouble != "" {
		r.centered(r.small, s.slideshowTrouble, line, colDim)
	}
	r.statusWord(s, 118)
}

func (r *roundRenderer) conversation(s roundScene) {
	title, col := "", colText
	switch s.phase {
	case "listening":
		title, col = tr("ui_listening"), colListening
	case "thinking":
		title, col = tr("ui_thinking"), colThinking
	}
	y := 150
	if title != "" {
		r.centered(r.title, title, y, col)
		y += 50
	}
	if s.heard != "" {
		y = r.paragraph(r.body, s.heard, y, colDim, 3)
		y += 12
	}
	if s.failed != "" {
		if s.heard == "" {
			y = 226 // alone on the face: in its middle
		}
		r.failedWords(s, y)
		return
	}
	if s.reply != "" && (s.phase == "replying" || s.phase == "lingering") {
		r.replyParagraph(r.body, s.reply, y, colText, 5, s.said)
	}
}

// failedWords is why a request failed, in the answer's place from baseline y down: in the timer's
// amber, as what the device has lost is said on the clock (statusWord), and two lines at the most.
// It returns the baseline after the last line.
func (r *roundRenderer) failedWords(s roundScene, y int) int {
	return r.paragraph(r.body, failedLine(s.failed), y, colTimer, 2)
}

func (r *roundRenderer) volume(s roundScene) {
	frac := 0.0
	if s.maxVolume > 0 {
		frac = float64(s.volume) / float64(s.maxVolume)
	}
	// An inner arc for the level, from the bottom-left round to the bottom-right.
	const from, span = 1.25 * math.Pi, 1.5 * math.Pi
	r.arc(170, 190, from, from+span, colTrack)
	r.arc(170, 190, from, from+span*frac, colListening)
	r.centered(r.clock, fmt.Sprintf("%d", s.volume), 270, colText)
	r.centered(r.small, tr("volume_caps"), 320, colDim)
}

// arc fills the ring between radii r0 and r1 from angle a0 to a1, clockwise from straight up, with
// a one-pixel soft edge on both circles.
func (r *roundRenderer) arc(r0, r1 float64, a0, a1 float64, c color.RGBA) {
	r.ringAt(center, center, r0, r1, a0, a1, c)
}

// ringAt is arc about any center.
func (r *roundRenderer) ringAt(cx, cy, r0, r1 float64, a0, a1 float64, c color.RGBA) {
	full := a1-a0 >= 2*math.Pi-1e-9
	if full {
		// A whole ring is the same pixels at the same coverage every frame (the rim, the track):
		// worked out once, then only blended (cover_spot.go).
		r.covers.apply(r, coverKey{kind: 'r', a: [5]float64{cx, cy, r0, r1}}, c, func(put func(x, y int, cover float64)) {
			r.ringCover(cx, cy, r0, r1, a0, a1, true, put)
		})
		return
	}
	r.ringCover(cx, cy, r0, r1, a0, a1, false, r.blend3(c))
}

// ringCover calls put with each pixel of the ring and how much of it the ring covers.
func (r *roundRenderer) ringCover(cx, cy, r0, r1 float64, a0, a1 float64, full bool, put func(x, y int, cover float64)) {
	b := r.dst.Rect
	outer, inner := r1+1, r0-1
	for y := max(int(cy-r1)-1, b.Min.Y); y <= min(int(cy+r1)+1, b.Max.Y-1); y++ {
		dy := float64(y) + 0.5 - cy
		if math.Abs(dy) > outer {
			continue
		}
		// Only this row's stretch of the ring: from its outer edge in to the hole, on each side, rather
		// than every pixel of the square round it.
		xo := math.Sqrt(outer*outer-dy*dy) + 1
		spans := [][2]int{{int(cx - xo), int(cx + xo)}}
		if inner > 1 && math.Abs(dy) < inner-1 {
			xi := math.Sqrt(inner*inner-dy*dy) - 1
			spans = [][2]int{{int(cx - xo), int(cx - xi)}, {int(cx+xi) + 1, int(cx + xo)}}
		}
		for _, sp := range spans {
			for x := max(sp[0], b.Min.X); x <= min(sp[1], b.Max.X-1); x++ {
				dx := float64(x) + 0.5 - cx
				d := math.Hypot(dx, dy)
				if d < r0-1 || d > r1+1 {
					continue
				}
				if !full {
					a := math.Atan2(dx, -dy)
					if a < 0 {
						a += 2 * math.Pi
					}
					lo := math.Mod(a0, 2*math.Pi)
					if lo < 0 {
						lo += 2 * math.Pi
					}
					rel := a - lo
					if rel < 0 {
						rel += 2 * math.Pi
					}
					if rel > a1-a0 {
						continue
					}
				}
				cover := math.Min(math.Min(d-(r0-1), (r1+1)-d), 1)
				put(x, y, cover)
			}
		}
	}
}

func (r *roundRenderer) discAt(cx, cy, rad float64, c color.RGBA) {
	for y := int(cy - rad - 1); y <= int(cy+rad+1); y++ {
		for x := int(cx - rad - 1); x <= int(cx+rad+1); x++ {
			if !(image.Point{x, y}.In(r.dst.Rect)) {
				continue
			}
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			if d > rad+1 {
				continue
			}
			r.blend(x, y, c, math.Min(rad+1-d, 1))
		}
	}
}

// line strokes a segment w wide with round ends.
func (r *roundRenderer) line(x0, y0, x1, y1, w float64, c color.RGBA) {
	// The same line is drawn every frame (a clock's ticks and hands change at most each second):
	// its pixels and coverage are worked out once, then only blended (cover_spot.go).
	r.covers.apply(r, coverKey{kind: 'l', a: [5]float64{x0, y0, x1, y1, w}}, c, func(put func(x, y int, cover float64)) {
		r.lineCover(x0, y0, x1, y1, w, put)
	})
}

// lineCover calls put with each pixel of the line and how much of it the line covers.
func (r *roundRenderer) lineCover(x0, y0, x1, y1, w float64, put func(x, y int, cover float64)) {
	hw := w / 2
	dx, dy := x1-x0, y1-y0
	l2 := dx*dx + dy*dy
	for y := int(math.Min(y0, y1) - hw - 1); y <= int(math.Max(y0, y1)+hw+1); y++ {
		for x := int(math.Min(x0, x1) - hw - 1); x <= int(math.Max(x0, x1)+hw+1); x++ {
			if !(image.Point{x, y}.In(r.dst.Rect)) {
				continue
			}
			px, py := float64(x)+0.5, float64(y)+0.5
			t := 0.0
			if l2 > 0 {
				t = math.Min(math.Max(((px-x0)*dx+(py-y0)*dy)/l2, 0), 1)
			}
			ex, ey := px-(x0+t*dx), py-(y0+t*dy)
			// Farther than the line reaches (by more than rounding could move it): covered by nothing,
			// and not worth a square root.
			if reach := hw + 0.5; ex*ex+ey*ey > reach*reach*(1+1e-9) {
				continue
			}
			d := math.Hypot(ex, ey)
			put(x, y, math.Min(hw+0.5-d, 1))
		}
	}
}

// triangle fills a triangle, with a soft edge.
func (r *roundRenderer) triangle(ax, ay, bx, by, cx, cy float64, c color.RGBA) {
	edge := func(px, py, x0, y0, x1, y1 float64) float64 {
		ex, ey := x1-x0, y1-y0
		return ((px-x0)*ey - (py-y0)*ex) / math.Hypot(ex, ey)
	}
	sign := 1.0
	if edge(cx, cy, ax, ay, bx, by) < 0 {
		sign = -1
	}
	for y := int(math.Min(ay, math.Min(by, cy))) - 1; y <= int(math.Max(ay, math.Max(by, cy)))+1; y++ {
		for x := int(math.Min(ax, math.Min(bx, cx))) - 1; x <= int(math.Max(ax, math.Max(bx, cx)))+1; x++ {
			if !(image.Point{x, y}.In(r.dst.Rect)) {
				continue
			}
			px, py := float64(x)+0.5, float64(y)+0.5
			d := math.Min(sign*edge(px, py, ax, ay, bx, by), math.Min(sign*edge(px, py, bx, by, cx, cy), sign*edge(px, py, cx, cy, ax, ay)))
			r.blend(x, y, c, math.Min(d+0.5, 1))
		}
	}
}

// clear paints the canvas the icon ground.
func (r *roundRenderer) clear() {
	fillCanvas(r.dst, colIconGround)
}

// dim darkens the whole canvas by alpha.
func (r *roundRenderer) dim(alpha uint8) {
	washOver(r.dst, r.dst.Rect, color.RGBA{0, 0, 0, alpha})
}

// blend3 is blend with c for put.
func (r *roundRenderer) blend3(c color.RGBA) func(x, y int, cover float64) {
	return func(x, y int, cover float64) { r.blend(x, y, c, cover) }
}

func (r *roundRenderer) blend(x, y int, c color.RGBA, cover float64) {
	if cover <= 0 {
		return
	}
	i := r.dst.PixOffset(x, y)
	a := cover * float64(c.A) / 255
	p := r.dst.Pix[i : i+4 : i+4]
	p[0] = uint8(float64(p[0])*(1-a) + float64(c.R)*a)
	p[1] = uint8(float64(p[1])*(1-a) + float64(c.G)*a)
	p[2] = uint8(float64(p[2])*(1-a) + float64(c.B)*a)
	p[3] = 255
}

func (r *roundRenderer) text(face font.Face, s string, x, baseline int, c color.Color) {
	r.paint.text(face, s, x, baseline, c)
}

func (r *roundRenderer) width(face font.Face, s string) int {
	return fonts.MeasureString(face, s).Round()
}

// centered2 is centered about x rather than the middle of the panel.
func (r *roundRenderer) centered2(face font.Face, s string, x, baseline int, c color.Color) {
	r.text(face, s, x-r.width(face, s)/2, baseline, c)
}

func (r *roundRenderer) centered(face font.Face, s string, baseline int, c color.Color) {
	if s == "" {
		return
	}
	r.text(face, s, center-r.width(face, s)/2, baseline, c)
}

// paragraph wraps s to the width of the circle at each line's height and draws up to maxLines,
// centered. It returns the baseline after the last line.
func (r *roundRenderer) paragraph(face font.Face, s string, baseline int, c color.Color, maxLines int) int {
	lineH := face.Metrics().Height.Round() + 4
	lines, more := r.paragraphLines(face, strings.Fields(s), baseline, maxLines)
	for n, line := range lines {
		avail := chord(baseline-10) - 56
		if n == len(lines)-1 && more {
			line += "…"
		}
		// A word too long for the line on its own, or the ellipsis pushing the last line over: cut to
		// fit, rather than drawn off the circle.
		if r.width(face, line) > avail {
			line = clipRunes(line, 1, func(l string) bool { return r.width(face, l) <= avail })
		}
		r.centered(face, line, baseline, c)
		baseline += lineH
	}
	return baseline
}

// paragraphLines is how words wrap to the circle from baseline down, up to maxLines, and whether any
// are left over.
func (r *roundRenderer) paragraphLines(face font.Face, words []string, baseline, maxLines int) (lines []string, more bool) {
	lineH := face.Metrics().Height.Round() + 4
	for n := 0; n < maxLines && len(words) > 0; n++ {
		avail := chord(baseline-10) - 56
		line := words[0]
		k := 1
		for ; k < len(words); k++ {
			try := line + " " + words[k]
			if r.width(face, try) > avail {
				break
			}
			line = try
		}
		words = words[k:]
		lines = append(lines, line)
		baseline += lineH
	}
	return lines, len(words) > 0
}

// replyParagraph is paragraph for a reply: one too long for maxLines is shown a page at a time as the
// voice gets to it, said being how much of it has been said (voice.Spoken), as on the Show (replyPage).
func (r *roundRenderer) replyParagraph(face font.Face, s string, baseline int, c color.Color, maxLines int, said float64) int {
	words := strings.Fields(s)
	at := int(said * float64(len([]rune(strings.Join(words, " ")))))
	chars := 0
	for {
		lines, more := r.paragraphLines(face, words, baseline, maxLines)
		page := len([]rune(strings.Join(lines, " "))) + 1
		if !more || chars+page > at {
			break
		}
		chars += page
		words = words[len(strings.Fields(strings.Join(lines, " "))):]
	}
	return r.paragraph(face, strings.Join(words, " "), baseline, c, maxLines)
}

// chord is the width of the circle at height y.
func chord(y int) int {
	dy := float64(y - center)
	if math.Abs(dy) >= center {
		return 0
	}
	return int(2 * math.Sqrt(float64(center*center)-dy*dy))
}

func clockDuration(d time.Duration) string {
	d = d.Round(time.Second)
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

func fade(c color.RGBA, k float64) color.RGBA {
	return color.RGBA{c.R, c.G, c.B, uint8(float64(c.A) * math.Min(math.Max(k, 0), 1))}
}
