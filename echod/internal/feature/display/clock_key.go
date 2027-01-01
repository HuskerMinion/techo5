//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"reflect"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/takes"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// clockFrameKey is what a frame of the plain clock shows, or "" when the frame is more than the clock
// page: two frames with the same key look the same, but for the weather art's rain or snow, which
// skyAgain lays over the frame kept. It is made of what the clock page draws from (clockKeyOf), by
// value: a field that points somewhere is followed to what it points at, since a pointer made again
// for each scene (the alarms' next one, an add-on's card) would change the key every second, and one
// at an address used again could keep a changed value's key the same. The time is taken to the second,
// which every clock style is safe with; to the minute only where the page is known to show nothing by
// the second (minuteClock), which is where the frames a second apart stop being drawn again.
//
// Anything the key misses is caught by the frame loop drawing everything at least every artStep.
func clockFrameKey(s scene) string {
	if s.phase != "idle" || skyCovered(s) || skyBehind(s) || s.streaming || s.listening || s.notifyPulse > 0 ||
		s.photoWordsShort > 0 || // the words over a photo are fading in (words_fade.go)
		s.eq != nil || s.sunrise > 0 || s.redClock || s.nowPlaying || s.showVideo || s.showDeck || s.showVideoAsk ||
		s.portal != nil || s.qrscan != nil || s.camtest != nil ||
		// Pages of their own; frame() already asks only on the clock (clockUp), this keeps it so here too.
		s.showDash || s.showCast || s.showCamera || s.showWeather || s.showRadar || s.showAlert || s.showCalendar ||
		s.addonPage != nil || s.addonFace != nil || s.custom.name != "" {
		return ""
	}
	at := s.now.Truncate(time.Second)
	if minuteClock(s) {
		at = s.now.Truncate(time.Minute)
	}
	art, _ := artVersion(s.slideshow)
	return fmt.Sprintf("%+v|%d|%v|%s|%d|%d", clockKeyOf(s, at), art, [5]color.RGBA{walnut, amber, cream, dim, ember},
		drawnFont(), fonts.Generation(), textSize())
}

// clockKey is what the clock page draws from, as values: the scene's fields that the page, its header
// and footer, and what is laid over it (the strip, the Call button, an add-on's card, the slider) read,
// found by following what they call. No maps, and no pointers but to what does not change (a time's
// zone): the key is printed, and a pointer prints as where it is, not what it holds
// (TestClockKeyHoldsValues). The pages drawn instead of the clock have no key, so what only they read
// is not here.
type clockKey struct {
	at                                   time.Time
	phase, cue, heard, reply, failed     string
	since                                time.Time
	playing, paused, muted, unlitMute    bool
	linkDown                             string
	addonListening                       bool
	glance                               []home.Chip
	showVolume                           bool
	volSlider                            volumeSliderView
	updateOn                             bool
	updateProgress                       float32
	update                               [3]string // its phase, target and message
	call                                 phone.State
	atDoor                               bool
	callBar                              callBarStyle
	ring                                 ringKey
	alarms                               alarmsKey
	timers                               []timer.Countdown
	radio                                home.Radio // its pictures by identity, below
	radioArt, radioThumb                 uintptr
	weather                              home.Weather
	modernMusic                          bool
	nextUp                               nextUpKey
	nightDim                             bool
	addonCard                            addonCardKey
	alerts                               home.AlertView
	callButton                           bool
	slideshow                            uintptr // the picture behind, by identity: the art's version is beside it
	slideshowTrouble, missed             string
	slideshowCollageTitle                string
	strip, musicAway, spoken             bool
	libraryWord                          string
	pin                                  pinView
	setupAsking                          bool
	takes                                takes.Card
	join                                 houseword.Ask
	style                                styleFacts
	artFx                                skyFx
	press                                pressView
	bt                                   btaudio.State
	showDash, showCast, dashAsked        bool
	showCamera, showWifi, showSheet      bool
	showWeather, showRadar, showAlert    bool
	showCalendar, showDrawer, appsPop    bool
	showNotify, showRemind, showAnnounce bool
	announceRecording                    bool
	tessPage                             int
	addonPage                            bool
}

// ringKey is ringState with the alarm ringing followed.
type ringKey struct {
	timer                        string
	alarm                        alarm.Ring
	alarmOn                      bool
	preview, snoozable, silenced bool
}

// alarmsKey is alarm.View with what it points at followed.
type alarmsKey struct {
	ringing                 alarm.Ring
	next, nextAlarm         alarm.Upcoming
	isRinging, isNext, isNA bool
	snoozed                 []alarm.Upcoming
	local                   []config.Alarm
	skipped                 []config.Skip
	followed                []alarm.Followed
}

// nextUpKey is the Next up card with the events it points at followed.
type nextUpKey struct {
	on              bool
	ev, then, big   hass.Event
	isThen, isBig   bool
	days            int
	color, bigColor color.RGBA
}

// addonCardKey is an add-on's card by what says it changed: its scene's revisions, which go up with each
// change of the scene or its images, and the local changes made on the device.
type addonCardKey struct {
	on                  bool
	id, name, icon      string
	rev, set, imgs, loc uint64
	at                  time.Time
}

// clockKeyOf is s's clockKey with the time at.
func clockKeyOf(s scene, at time.Time) clockKey {
	k := clockKey{
		at: at, phase: s.phase, cue: s.cue, heard: s.heard, reply: s.reply, failed: s.failed,
		since: s.since, playing: s.playing, paused: s.paused, muted: s.muted, unlitMute: s.unlitMute,
		linkDown: s.linkDown, addonListening: s.addonListening, glance: s.glance, showVolume: s.showVolume, volSlider: s.volSlider,
		update: [3]string{s.updatePhase, s.updateTarget, s.updateMessage}, updateOn: s.updateActive,
		updateProgress: s.updateProgress, call: s.call, atDoor: s.atDoor, callBar: s.callBar,
		timers: s.timers, radio: s.radio, weather: s.weather, modernMusic: s.modernMusic, nightDim: s.nightDim,
		alerts: s.alerts, callButton: s.callButton, slideshowTrouble: s.slideshowTrouble, missed: s.missed,
		slideshowCollageTitle: s.slideshowCollageTitle,
		strip:                 s.strip, musicAway: s.musicAway, spoken: s.spoken, libraryWord: s.libraryWord, pin: s.pin,
		setupAsking: s.setupAsking, takes: s.takes, join: s.join, style: s.style, artFx: s.artFx, press: s.press,
		bt: s.bt, showDash: s.showDash, showCast: s.showCast, dashAsked: s.dashAsked, showCamera: s.showCamera,
		showWifi: s.showWifi, showSheet: s.showSheet, showWeather: s.showWeather, showRadar: s.showRadar,
		showAlert: s.showAlert, showCalendar: s.showCalendar, showDrawer: s.showDrawer, appsPop: s.appsPop,
		showNotify: s.showNotification, showRemind: s.showReminder, showAnnounce: s.showAnnouncement,
		announceRecording: s.announceRecording, tessPage: s.tessPage, addonPage: s.addonPage != nil,
	}
	k.slideshow = where(s.slideshow)
	// The station's pictures by identity too: the strip draws one, and a new song brings new ones. Radio
	// carries no version of its pictures; what they are of (Now, Title, Artist, Album, Logo, Music) is in
	// radio beside them.
	k.radioArt, k.radioThumb = where(s.radio.Art), where(s.radio.Thumb)
	k.radio.Art, k.radio.Thumb = nil, nil
	k.ring = ringKey{timer: s.ring.timer, preview: s.ring.preview, snoozable: s.ring.snoozable, silenced: s.ring.silenced}
	k.ring.alarm, k.ring.alarmOn = deref(s.ring.alarm)
	a := s.alarms
	k.alarms = alarmsKey{snoozed: a.Snoozed, local: a.Local, skipped: a.Skipped, followed: a.Followed}
	k.alarms.ringing, k.alarms.isRinging = deref(a.Ringing)
	k.alarms.next, k.alarms.isNext = deref(a.Next)
	k.alarms.nextAlarm, k.alarms.isNA = deref(a.NextAlarm)
	if n := s.nextUp; n != nil {
		k.nextUp = nextUpKey{on: true, ev: n.ev, days: n.days, color: n.color, bigColor: n.bigColor}
		k.nextUp.then, k.nextUp.isThen = deref(n.then)
		k.nextUp.big, k.nextUp.isBig = deref(n.big)
	}
	if c := s.addonCard; c != nil {
		k.addonCard = addonCardKey{on: true, id: c.id, name: c.name, icon: c.icon, rev: c.sc.Rev, set: c.sc.Set,
			imgs: c.sc.Images, loc: c.local, at: c.sc.At}
	}
	return k
}

// deref is what p points at, and whether it points anywhere.
func deref[T any](p *T) (T, bool) {
	if p == nil {
		var zero T
		return zero, false
	}
	return *p, true
}

// where is the picture img by where it is, 0 for none: which picture it is, for as long as it is held.
func where(img *image.RGBA) uintptr { return reflect.ValueOf(img).Pointer() }

// minuteClock is a clock page that changes only with the minute: the Weather style over a photo or the
// weather art (a moving background, Glow's, has neither), with no timer counting down on it and no call
// over it, whose details count its length by the second. Checked by reading what it draws; another
// style joins once it has been read the same way.
func minuteClock(s scene) bool {
	return s.style.style() == styleWeather && s.slideshow != nil && len(runningTimers(s)) == 0 &&
		s.call.Phase == phone.Idle
}
