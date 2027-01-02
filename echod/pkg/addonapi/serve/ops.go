package serve

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// needs is the capability each op needs. hello needs none; command.reply needs commands, as only a
// command event asks for one.
var needs = map[string]string{
	addonapi.OpCommandReply:       addonapi.CapCommands,
	addonapi.OpEventFire:          addonapi.CapEvents,
	addonapi.OpSpeak:              addonapi.CapSpeak,
	addonapi.OpSpeakCancel:        addonapi.CapSpeak,
	addonapi.OpSoundPlay:          addonapi.CapSound,
	addonapi.OpToneSet:            addonapi.CapSoundTone,
	addonapi.OpToneClear:          addonapi.CapSoundTone,
	addonapi.OpVolumeSet:          addonapi.CapVolumeSet,
	addonapi.OpButtonsClaim:       addonapi.CapButtonsClaim,
	addonapi.OpTimerStart:         addonapi.CapTimers,
	addonapi.OpTimerCancel:        addonapi.CapTimers,
	addonapi.OpTimerList:          addonapi.CapTimers,
	addonapi.OpAwakeHold:          addonapi.CapKeepAwake,
	addonapi.OpAwakeRenew:         addonapi.CapKeepAwake,
	addonapi.OpAwakeRelease:       addonapi.CapKeepAwake,
	addonapi.OpSettingsGet:        addonapi.CapSettings,
	addonapi.OpSettingsReply:      addonapi.CapSettings,
	addonapi.OpEntitySet:          addonapi.CapEntities,
	addonapi.OpMediaPlay:          addonapi.CapMedia,
	addonapi.OpMediaPause:         addonapi.CapMedia,
	addonapi.OpMediaResume:        addonapi.CapMedia,
	addonapi.OpMediaStop:          addonapi.CapMedia,
	addonapi.OpMediaStatus:        addonapi.CapMedia,
	addonapi.OpNowPlayingSet:      addonapi.CapNowPlaying,
	addonapi.OpTransportReply:     addonapi.CapNowPlaying,
	addonapi.OpRadioList:          addonapi.CapRadioControl,
	addonapi.OpRadioPlay:          addonapi.CapRadioControl,
	addonapi.OpRadioStop:          addonapi.CapRadioControl,
	addonapi.OpRadioStatus:        addonapi.CapRadioControl,
	addonapi.OpSceneSet:           addonapi.CapScreen,
	addonapi.OpScenePatch:         addonapi.CapScreen,
	addonapi.OpScreenOpen:         addonapi.CapScreen,
	addonapi.OpScreenHold:         addonapi.CapScreenHold,
	addonapi.OpScreenRelease:      addonapi.CapScreenHold,
	addonapi.OpScreenClose:        addonapi.CapScreen,
	addonapi.OpCardClear:          addonapi.CapScreen,
	addonapi.OpImagePut:           addonapi.CapScreen,
	addonapi.OpImageDrop:          addonapi.CapScreen,
	addonapi.OpPanelTake:          addonapi.CapPanel,
	addonapi.OpPanelRelease:       addonapi.CapPanel,
	addonapi.OpVideoStreamOpen:    addonapi.CapVideoStream,
	addonapi.OpVideoStreamControl: addonapi.CapVideoStream,
	addonapi.OpVideoStreamClose:   addonapi.CapVideoStream,
	addonapi.OpVoiceStatus:        addonapi.CapVoiceEvents,
	addonapi.OpHAGet:              addonapi.CapHARead,
	addonapi.OpHACall:             addonapi.CapHACall,
	addonapi.OpAnswerCall:         addonapi.CapAnswerControl,
	addonapi.OpTurnFrame:          addonapi.CapTurnStyle,
	addonapi.OpTurnPack:           addonapi.CapTurnStyle,
	addonapi.OpTurnClear:          addonapi.CapTurnStyle,
	addonapi.OpSkinFile:           addonapi.CapScreenSkin,
	addonapi.OpSkinPack:           addonapi.CapScreenSkin,
	addonapi.OpSkinClear:          addonapi.CapScreenSkin,
	addonapi.OpFaceStatus:         addonapi.CapScreenFace,
	addonapi.OpLibraryStatus:      addonapi.CapLibraryRead,
	addonapi.OpLibraryList:        addonapi.CapLibraryRead,
	addonapi.OpLibraryStat:        addonapi.CapLibraryRead,
	addonapi.OpLibraryOpen:        addonapi.CapLibraryRead,
	addonapi.OpLibraryClose:       addonapi.CapLibraryRead,
	addonapi.OpLibraryForget:      addonapi.CapLibraryRead,
	addonapi.OpDeviceStatus:       addonapi.CapDeviceState,
	addonapi.OpAlarmsList:         addonapi.CapAlarmsRead,
	addonapi.OpWeatherGet:         addonapi.CapWeatherRead,
	addonapi.OpCalendarGet:        addonapi.CapCalendarRead,
	addonapi.OpCameraList:         addonapi.CapCameraView,
	addonapi.OpCameraOpen:         addonapi.CapCameraView,
	addonapi.OpCameraStill:        addonapi.CapCameraView,
	addonapi.OpCameraClose:        addonapi.CapCameraView,
	addonapi.OpBLEConnect:         addonapi.CapBLEConnect,
	addonapi.OpBLEDisconnect:      addonapi.CapBLEConnect,
	addonapi.OpBLEWrite:           addonapi.CapBLEConnect,
	addonapi.OpBLESubscribe:       addonapi.CapBLEConnect,
	addonapi.OpUploadsList:        addonapi.CapSoundUpload,
	addonapi.OpMicStart:           addonapi.CapMicListen,
	addonapi.OpMicStop:            addonapi.CapMicListen,
	addonapi.OpMicStatus:          addonapi.CapMicListen,
	addonapi.OpTalkReady:          addonapi.CapTalk,
	addonapi.OpTalkState:          addonapi.CapTalk,
	addonapi.OpTalkFlush:          addonapi.CapTalk,
	addonapi.OpTalkEnd:            addonapi.CapTalk,
	addonapi.OpWakeRegister:       addonapi.CapWakeDetect,
	addonapi.OpWakeUnregister:     addonapi.CapWakeDetect,
	addonapi.OpWakeStatus:         addonapi.CapWakeDetect,
	addonapi.OpWakeReport:         addonapi.CapWakeDetect,
}

func bad(format string, a ...any) error {
	return addonapi.Errorf(addonapi.CodeBadRequest, format, a...)
}

// args reads a request's arguments strictly into v. Missing arguments are an empty object.
func args(req addonapi.Request, v any) error {
	b := []byte(req.Args)
	if len(b) == 0 {
		b = []byte("{}")
	}
	if err := addonapi.Unmarshal(b, v); err != nil {
		return bad("%s's arguments do not read: %v", req.Op, err)
	}
	return nil
}

// handle answers one request: its result, or an error, an *addonapi.Error for a refusal.
func (s *Server) handle(c *conn, req addonapi.Request) (any, error) {
	g := c.a.grant
	if req.Op != addonapi.OpHello && !c.greeted() {
		return nil, bad("the first request is hello")
	}
	if want, ok := needs[req.Op]; ok && !g.Has(want) {
		return nil, addonapi.Errorf(addonapi.CodeDenied, "%s needs the %s capability, which this add-on was not granted", req.Op, want)
	}
	switch req.Op {
	case addonapi.OpHello:
		var h addonapi.Hello
		if err := args(req, &h); err != nil {
			return nil, err
		}
		if h.API < 1 {
			return nil, bad("hello says the API level the add-on was written for, 1 or more")
		}
		c.mu.Lock()
		c.hello = true
		c.mu.Unlock()
		w := addonapi.Welcome{API: addonapi.Version, Addon: g.ID, Capabilities: slices.Clone(g.Caps), Device: s.Device.Info()}
		if g.Has(addonapi.CapSettings) {
			w.Settings = s.Device.Settings(g.ID)
		}
		return w, nil

	case addonapi.OpCommandReply:
		var r addonapi.CommandReply
		if err := args(req, &r); err != nil {
			return nil, err
		}
		if utf8.RuneCountInString(r.Text) > addonapi.MaxAnswer && !s.longAnswer(c.a, r.Call) {
			return nil, addonapi.Errorf(addonapi.CodeTooLarge, "an answer is at most %d characters", addonapi.MaxAnswer)
		}
		if r.ListenSeconds != 0 {
			if !g.Has(addonapi.CapListenLonger) {
				return nil, addonapi.Errorf(addonapi.CodeDenied, "listen_seconds needs the %s capability, which this add-on was not granted", addonapi.CapListenLonger)
			}
			if r.ListenSeconds < 1 || r.ListenSeconds > addonapi.MaxListenSeconds {
				return nil, bad("listen_seconds is 1 to %d", addonapi.MaxListenSeconds)
			}
		}
		if !s.answer(c.a, r.Call, addonapi.OpCommandReply, r) {
			return nil, bad("no command is waiting for call %d", r.Call)
		}
		return nil, nil

	case addonapi.OpSettingsReply:
		var r addonapi.SettingsReply
		if err := args(req, &r); err != nil {
			return nil, err
		}
		if utf8.RuneCountInString(r.Text) > addonapi.MaxTestAnswer {
			return nil, addonapi.Errorf(addonapi.CodeTooLarge, "a test's answer is at most %d characters", addonapi.MaxTestAnswer)
		}
		if !s.answer(c.a, r.Call, addonapi.OpSettingsReply, addonapi.CommandReply{Call: r.Call, OK: r.OK, Text: r.Text}) {
			return nil, bad("no test is waiting for call %d", r.Call)
		}
		return nil, nil

	case addonapi.OpNowPlayingSet:
		var n addonapi.NowPlaying
		if err := args(req, &n); err != nil {
			return nil, err
		}
		// The names are a file's tags, shown on the screen and to Home Assistant: cleaned, not refused.
		for _, v := range []*string{&n.Source, &n.Title, &n.Artist, &n.Album} {
			*v = addonapi.StripHidden(*v)
		}
		if err := checkNowPlaying(n); err != nil {
			return nil, err
		}
		s.mu.Lock()
		ok := c.a.tracks.take(s.Now())
		s.mu.Unlock()
		if !ok {
			s.strike(c.a)
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "nowplaying.set at most %d times a second", addonapi.NowPlayingSetsPerSecond)
		}
		return nil, s.nowPlayingSet(c, n)

	case addonapi.OpTransportReply:
		var r addonapi.TransportReply
		if err := args(req, &r); err != nil {
			return nil, err
		}
		if !s.answer(c.a, r.Call, addonapi.OpTransportReply, addonapi.CommandReply{Call: r.Call, OK: r.OK}) {
			return nil, bad("no transport command is waiting for call %d", r.Call)
		}
		return nil, nil

	case addonapi.OpEventFire:
		var f addonapi.Fire
		if err := args(req, &f); err != nil {
			return nil, err
		}
		if !addonapi.ValidName(f.Name) {
			return nil, bad("an event's name is lowercase letters, digits and underscores, starting with a letter")
		}
		if b, _ := json.Marshal(f.Data); len(b) > addonapi.MaxEventData {
			return nil, addonapi.Errorf(addonapi.CodeTooLarge, "an event's data is at most %d bytes", addonapi.MaxEventData)
		}
		s.mu.Lock()
		ok := c.a.events.take(s.Now())
		s.mu.Unlock()
		if !ok {
			s.strike(c.a)
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "at most %d events a second", addonapi.EventsPerSecond)
		}
		if !s.Device.Connected() {
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "Home Assistant is not connected")
		}
		return nil, s.Device.Fire(g.ID, f.Name, f.Data)

	case addonapi.OpSpeak:
		var sp addonapi.Speak
		if err := args(req, &sp); err != nil {
			return nil, err
		}
		return s.speak(c.a, sp.Text)

	case addonapi.OpSpeakCancel:
		s.mu.Lock()
		n := len(c.a.speech)
		c.a.speech = nil
		s.mu.Unlock()
		return addonapi.Dropped{Dropped: n}, nil

	case addonapi.OpSoundPlay:
		var so addonapi.Sound
		if err := args(req, &so); err != nil {
			return nil, err
		}
		return nil, s.sound(c.a, so)

	case addonapi.OpTimerStart:
		var t addonapi.TimerStart
		if err := args(req, &t); err != nil {
			return nil, err
		}
		d := time.Duration(t.Seconds * float64(time.Second))
		switch {
		case t.Seconds <= 0 || d > addonapi.MaxTimer:
			return nil, bad("a timer runs for more than nothing and at most %v", addonapi.MaxTimer)
		case utf8.RuneCountInString(t.Name) > addonapi.MaxLabel || strings.ContainsFunc(t.Name, control):
			return nil, bad("a timer's name is at most %d characters, without control characters", addonapi.MaxLabel)
		}
		if err := s.timerToken(c.a); err != nil {
			return nil, err
		}
		c.a.timerMu.Lock()
		defer c.a.timerMu.Unlock()
		if len(s.Device.Timers(g.ID)) >= addonapi.MaxTimers {
			return nil, addonapi.Errorf(addonapi.CodeBusy, "an add-on has at most %d timers at once", addonapi.MaxTimers)
		}
		id, err := s.Device.StartTimer(g.ID, strings.TrimSpace(t.Name), d)
		if err != nil {
			return nil, err
		}
		return addonapi.TimerRef{ID: id}, nil

	case addonapi.OpTimerCancel:
		var t addonapi.TimerRef
		if err := args(req, &t); err != nil {
			return nil, err
		}
		if err := s.timerToken(c.a); err != nil {
			return nil, err
		}
		if !s.Device.CancelTimer(g.ID, t.ID) {
			return nil, bad("the add-on has no timer %q", t.ID)
		}
		return nil, nil

	case addonapi.OpTimerList:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		list := s.Device.Timers(g.ID)
		if list == nil {
			list = []addonapi.Timer{}
		}
		return addonapi.Timers{Timers: list}, nil

	case addonapi.OpAwakeHold, addonapi.OpAwakeRenew:
		var h addonapi.AwakeHold
		if err := args(req, &h); err != nil {
			return nil, err
		}
		return s.hold(c, req.Op == addonapi.OpAwakeRenew, h)

	case addonapi.OpAwakeRelease:
		var r addonapi.AwakeRelease
		if err := args(req, &r); err != nil {
			return nil, err
		}
		if !s.release(c.a, r.Handle) {
			return nil, bad("the add-on holds no %q", r.Handle)
		}
		return nil, nil

	case addonapi.OpSettingsGet:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		return addonapi.Values{Values: s.Device.Settings(g.ID)}, nil

	case addonapi.OpEntitySet:
		var e addonapi.EntitySet
		if err := args(req, &e); err != nil {
			return nil, err
		}
		ent, ok := addonapi.FindEntity(g.Entities, e.ID)
		if !ok {
			return nil, bad("the add-on declares no entity %q", e.ID)
		}
		if err := ent.CheckState(e.State); err != nil {
			return nil, bad("%v", err)
		}
		// A state it already has is not sent on, and costs nothing of the add-on's limits.
		state := string(mustJSON(e.State))
		s.mu.Lock()
		if c.a.shown[e.ID] == state {
			s.mu.Unlock()
			return nil, nil
		}
		b := c.a.sets[e.ID]
		if b == nil {
			b = &bucket{rate: addonapi.EntitySetsPerSecond, burst: addonapi.EntitySetsPerSecond}
			c.a.sets[e.ID] = b
		}
		now := s.Now()
		one := b.take(now)
		all := one && c.a.states.take(now)
		s.mu.Unlock()
		if !all {
			s.strike(c.a)
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "an entity is set at most %d times a second, and all of them together %d",
				addonapi.EntitySetsPerSecond, addonapi.StatesPerSecond)
		}
		if err := s.Device.SetEntity(g.ID, ent, e.State); err != nil {
			return nil, err
		}
		s.mu.Lock()
		c.a.shown[e.ID] = state
		s.mu.Unlock()
		return nil, nil

	case addonapi.OpMediaPlay:
		var m addonapi.MediaPlay
		if err := args(req, &m); err != nil {
			return nil, err
		}
		u, err := url.Parse(m.URL)
		switch {
		case m.Kind != addonapi.MediaVideo && m.Kind != addonapi.MediaAudio:
			return nil, bad("media is a %q or an %q", addonapi.MediaVideo, addonapi.MediaAudio)
		case len(m.URL) > addonapi.MaxURL || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
			return nil, bad("media plays from an http or https address of at most %d characters", addonapi.MaxURL)
		case utf8.RuneCountInString(m.Title) > addonapi.MaxTitle || strings.ContainsFunc(m.Title, control):
			return nil, bad("a title is at most %d characters", addonapi.MaxTitle)
		case m.StartMs < 0 || m.StartMs > addonapi.MaxMediaStartMs:
			return nil, bad("start_ms is between 0 and %d", addonapi.MaxMediaStartMs)
		case m.StartMs > 0 && m.Kind != addonapi.MediaVideo:
			return nil, bad("start_ms is only for %q", addonapi.MediaVideo)
		case m.Referer != "" && m.Kind != addonapi.MediaVideo:
			return nil, bad("a referer is only for %q", addonapi.MediaVideo)
		case m.Referer != "" && !webAddress(m.Referer):
			return nil, bad("a referer is an http or https address of at most %d characters", addonapi.MaxURL)
		case m.UserAgent != "" && m.Kind != addonapi.MediaVideo:
			return nil, bad("a user_agent is only for %q", addonapi.MediaVideo)
		case !headerWords(m.UserAgent):
			return nil, bad("a user_agent is at most %d plain characters", addonapi.MaxUserAgent)
		case s.Device.Quiet() && !s.consumeTapForMedia(c.a):
			return nil, addonapi.Errorf(addonapi.CodeBusy, "it is quiet hours on this device")
		}
		s.mu.Lock()
		ok := c.a.plays.take(s.Now())
		s.mu.Unlock()
		if !ok {
			s.strike(c.a)
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "media.play %d at once, then once every %v",
				addonapi.MediaPlayBurst, addonapi.MediaPlayEvery)
		}
		media, err := s.Device.Media(g.ID, req.Op, m)
		if err != nil {
			return nil, err
		}
		s.MediaChanged(g.ID)
		return addonapi.MediaStarted{Media: media}, nil

	case addonapi.OpMediaStatus:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		return s.Device.MediaStatus(g.ID), nil

	case addonapi.OpMediaPause, addonapi.OpMediaResume, addonapi.OpMediaStop:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		// Carrying on is making a sound again, which quiet hours do not allow unless someone just tapped
		// the add-on on this device's screen; pausing and stopping are allowed anytime.
		if req.Op == addonapi.OpMediaResume && s.Device.Quiet() && !s.consumeTapForMedia(c.a) {
			return nil, addonapi.Errorf(addonapi.CodeBusy, "it is quiet hours on this device")
		}
		if _, err := s.Device.Media(g.ID, req.Op, addonapi.MediaPlay{}); err != nil {
			return nil, err
		}
		s.MediaChanged(g.ID)
		return nil, nil

	case addonapi.OpSceneSet, addonapi.OpScenePatch, addonapi.OpScreenOpen, addonapi.OpScreenHold, addonapi.OpScreenRelease,
		addonapi.OpScreenClose, addonapi.OpCardClear:
		return s.screenOp(c, req)
	case addonapi.OpImagePut, addonapi.OpImageDrop:
		if s.screenSink() == nil {
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device has no screen for an add-on")
		}
		return s.imageOp(c.a, req)
	case addonapi.OpPanelTake, addonapi.OpPanelRelease:
		return s.panelOp(c, req)
	case addonapi.OpVideoStreamOpen, addonapi.OpVideoStreamControl, addonapi.OpVideoStreamClose:
		return s.videoStreamOp(c, req)
	case addonapi.OpTurnFrame, addonapi.OpTurnPack, addonapi.OpTurnClear:
		return s.turnOp(c.a, req)
	case addonapi.OpSkinFile, addonapi.OpSkinPack, addonapi.OpSkinClear:
		return s.skinOp(c.a, req)
	case addonapi.OpFaceStatus:
		return s.faceOp(c.a, req)
	case addonapi.OpRadioList, addonapi.OpRadioPlay, addonapi.OpRadioStop, addonapi.OpRadioStatus:
		return s.radioOp(c.a, req)
	case addonapi.OpCameraList, addonapi.OpCameraOpen, addonapi.OpCameraStill, addonapi.OpCameraClose:
		return s.cameraOp(c.a, req)
	case addonapi.OpBLEConnect, addonapi.OpBLEDisconnect, addonapi.OpBLEWrite, addonapi.OpBLESubscribe:
		return s.bleOp(c.a, req)
	case addonapi.OpToneSet, addonapi.OpToneClear:
		return s.toneOp(c, req)
	case addonapi.OpVolumeSet:
		return s.volumeOp(c, req)
	case addonapi.OpButtonsClaim:
		return s.claimOp(c, req)

	case addonapi.OpDeviceStatus:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		return s.deviceStatus()

	case addonapi.OpAlarmsList:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		return s.alarmsList()

	case addonapi.OpWeatherGet:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		return s.weatherGet()

	case addonapi.OpCalendarGet:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		return s.calendarGet()

	case addonapi.OpUploadsList:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		return s.uploadsList(c.a)

	case addonapi.OpVoiceStatus:
		if err := args(req, &addonapi.None{}); err != nil {
			return nil, err
		}
		return s.voiceStatus(), nil
	case addonapi.OpHAGet, addonapi.OpHACall:
		return s.haOp(c, req)
	case addonapi.OpAnswerCall:
		return s.answerOp(c, req)
	case addonapi.OpLibraryStatus, addonapi.OpLibraryList, addonapi.OpLibraryStat,
		addonapi.OpLibraryOpen, addonapi.OpLibraryClose, addonapi.OpLibraryForget:
		return s.libraryOp(c, req)
	case addonapi.OpTalkReady, addonapi.OpTalkState, addonapi.OpTalkFlush, addonapi.OpTalkEnd:
		return s.talkOp(c, req)

	case addonapi.OpMicStart, addonapi.OpMicStop, addonapi.OpMicStatus:
		return s.micOp(c, req)
	case addonapi.OpWakeRegister, addonapi.OpWakeUnregister, addonapi.OpWakeStatus, addonapi.OpWakeReport:
		return s.wakeOp(c, req)
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "there is no op %q at API level %d", req.Op, addonapi.Version)
}

func control(r rune) bool { return r < 0x20 || r == 0x7f }

// speak queues words to be said, and starts saying them if nothing of the add-on's is being said.
func (s *Server) speak(a *addon, text string) (any, error) {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return nil, bad("speak says something")
	case utf8.RuneCountInString(text) > addonapi.MaxSpeak:
		return nil, addonapi.Errorf(addonapi.CodeTooLarge, "speak says at most %d characters", addonapi.MaxSpeak)
	case s.Device.Quiet():
		return nil, addonapi.Errorf(addonapi.CodeBusy, "it is quiet hours on this device")
	case !s.Device.Connected():
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "Home Assistant is not connected, and it is what speaks")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(a.speech) >= addonapi.MaxSpeakQueue {
		return nil, addonapi.Errorf(addonapi.CodeBusy, "%d of the add-on's are waiting to be said already", addonapi.MaxSpeakQueue)
	}
	a.speech = append(a.speech, text)
	n := len(a.speech)
	if a.speaking {
		n++ // the one being said
	} else {
		a.speaking = true
		go s.sayAll(a)
	}
	return addonapi.Queued{Queued: n}, nil
}

// sayAll says the add-on's words one after the other, until none are left or it stops.
func (s *Server) sayAll(a *addon) {
	for {
		s.mu.Lock()
		if len(a.speech) == 0 || a.ctx.Err() != nil {
			a.speaking = false
			s.mu.Unlock()
			return
		}
		text := a.speech[0]
		a.speech = a.speech[1:]
		s.mu.Unlock()
		// Quiet hours may have begun while it waited.
		if s.Device.Quiet() {
			continue
		}
		if err := s.Device.Say(a.ctx, a.grant.ID, text); err != nil && a.ctx.Err() == nil {
			s.warn(a.grant.ID, "unsaid", "addonapi: words of an add-on's were not said", "err", err)
		}
	}
}

// sound plays one of the fixed sounds, or a WAV of the add-on's own files.
func (s *Server) sound(a *addon, so addonapi.Sound) error {
	g := a.grant
	named := 0
	for _, n := range []string{so.Name, so.File, so.Upload} {
		if n != "" {
			named++
		}
	}
	if named != 1 {
		return bad("sound.play names one of %s, one of the add-on's files, or one sound uploaded for it", strings.Join(addonapi.Sounds, ", "))
	}
	if s.Device.Quiet() {
		return addonapi.Errorf(addonapi.CodeBusy, "it is quiet hours on this device")
	}
	var wav *addonapi.WAV
	if so.Name != "" && !slices.Contains(addonapi.Sounds, so.Name) {
		return bad("there is no sound %q; there are %s", so.Name, strings.Join(addonapi.Sounds, ", "))
	}
	if so.File != "" {
		// Only a name its addon.json lists, which the catalog pinned and which is in its bin folder: a
		// path, or a file it wrote itself, is never read.
		if !slices.Contains(g.Files, so.File) || !strings.HasSuffix(so.File, ".wav") || filepath.Base(so.File) != so.File {
			return bad("%q is not a .wav among the add-on's extra files", so.File)
		}
		w, err := readWAV(filepath.Join(g.BinDir, so.File))
		if err != nil {
			return bad("%v", err)
		}
		wav = &w
	}
	if so.Upload != "" {
		// Only a name in its own uploads folder, which only the device writes, read again here through no
		// link (uploads.go).
		w, err := uploadedWAV(g, so.Upload)
		if err != nil {
			return err
		}
		wav = &w
	}
	now := s.Now()
	s.mu.Lock()
	tooSoon := now.Sub(a.soundAt) < time.Second/addonapi.SoundsPerSecond
	if !tooSoon {
		a.soundAt = now
	}
	s.mu.Unlock()
	if tooSoon {
		s.strike(a)
		return addonapi.Errorf(addonapi.CodeRateLimited, "at most %d sound a second", addonapi.SoundsPerSecond)
	}
	return s.Device.PlaySound(g.ID, so.Name, wav)
}

// readWAV reads a sound, never more of it than a sound may be: a regular file, not through a link. The
// add-on's own folder is its to write, and a link there named as the sound, or a FIFO, would have the
// device read whatever it points at, or hang on it.
func readWAV(path string) (addonapi.WAV, error) {
	f, err := openNoFollow(path)
	if err != nil {
		return addonapi.WAV{}, fmt.Errorf("%s cannot be read: it is missing, or a link", filepath.Base(path))
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return addonapi.WAV{}, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	b, err := io.ReadAll(io.LimitReader(f, addonapi.MaxWAV+1))
	if err != nil {
		return addonapi.WAV{}, err
	}
	return addonapi.ParseWAV(b)
}

// hold is one keep-awake hold: its connection, and the timer that ends it.
type hold struct {
	conn  *conn
	until time.Time
	timer *time.Timer
	gen   int // renewals, so a timer a renewal replaced does nothing
}

// expireAfter ends the hold after d, unless it was renewed since.
func (s *Server) expireAfter(a *addon, handle string, gen int, d time.Duration) *time.Timer {
	return time.AfterFunc(d, func() {
		s.mu.Lock()
		ho, ok := a.holds[handle]
		current := ok && ho.gen == gen
		s.mu.Unlock()
		if current {
			s.release(a, handle)
		}
	})
}

// hold takes a new keep-awake hold, or renews one of the add-on's.
func (s *Server) hold(c *conn, renew bool, h addonapi.AwakeHold) (any, error) {
	d := time.Duration(h.Seconds * float64(time.Second))
	if h.Seconds <= 0 || d > addonapi.MaxAwake {
		return nil, bad("a hold lasts more than nothing and at most %v", addonapi.MaxAwake)
	}
	if !renew && h.Handle != "" {
		return nil, bad("awake.hold makes a handle of its own; awake.renew takes one")
	}
	a := c.a
	until := s.Now().Add(d)
	s.mu.Lock()
	// A connection closing now releases its holds under this lock (releaseConn), after it has marked
	// itself gone: one taken here once it is gone would be released by nobody, so none is.
	select {
	case <-c.gone:
		s.mu.Unlock()
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the connection has closed")
	default:
	}
	if a.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on has stopped")
	}
	if renew {
		ho, ok := a.holds[h.Handle]
		if !ok {
			s.mu.Unlock()
			return nil, bad("the add-on holds no %q", h.Handle)
		}
		// A new timer, not a Reset: the old one may be firing now, and its expire then finds a newer
		// generation and leaves the hold alone.
		ho.timer.Stop()
		ho.gen++
		ho.until = until
		ho.timer = s.expireAfter(a, h.Handle, ho.gen, d)
		s.mu.Unlock()
		return addonapi.Awake{Handle: h.Handle, Until: until}, nil
	}
	if len(a.holds) >= addonapi.MaxAwakeHolds {
		s.mu.Unlock()
		return nil, addonapi.Errorf(addonapi.CodeBusy, "an add-on has at most %d holds at once", addonapi.MaxAwakeHolds)
	}
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	handle := hex.EncodeToString(raw[:])
	ho := &hold{conn: c, until: until}
	ho.timer = s.expireAfter(a, handle, 0, d)
	a.holds[handle] = ho
	s.holds++
	s.mu.Unlock()
	s.syncAwake()
	return addonapi.Awake{Handle: handle, Until: until}, nil
}

// syncAwake serializes SetAwake calls so concurrent hold/panel transitions never apply out of order.
func (s *Server) syncAwake() {
	s.awakeMu.Lock()
	defer s.awakeMu.Unlock()
	s.mu.Lock()
	want := s.holds > 0
	s.mu.Unlock()
	if want != s.awakeSent {
		s.awakeSent = want
		s.Device.SetAwake(want)
	}
}

// release ends one hold of the add-on's, and says whether there was one.
func (s *Server) release(a *addon, handle string) bool {
	s.mu.Lock()
	ho, ok := a.holds[handle]
	if ok {
		ho.timer.Stop()
		delete(a.holds, handle)
		s.holds--
	}
	s.mu.Unlock()
	if ok {
		s.syncAwake()
	}
	return ok
}

// releaseConn ends every hold a connection took: one that drops leaves nothing on.
func (s *Server) releaseConn(c *conn) {
	s.mu.Lock()
	var mine []string
	for h, ho := range c.a.holds {
		if ho.conn == c {
			mine = append(mine, h)
		}
	}
	s.mu.Unlock()
	for _, h := range mine {
		s.release(c.a, h)
	}
}

// releaseAll ends every hold of an add-on's, and fails every call waiting on it.
func (s *Server) releaseAll(a *addon) {
	s.mu.Lock()
	var all []string
	for h := range a.holds {
		all = append(all, h)
	}
	calls := a.calls
	a.calls = map[uint64]*pending{}
	s.mu.Unlock()
	for _, h := range all {
		s.release(a, h)
	}
	for _, p := range calls {
		close(p.ch)
	}
}

// Awake is whether any add-on holds the screen awake now.
func (s *Server) Awake() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.holds > 0
}

// answer hands a reply to the call waiting for it, when it is a call of that kind: a command's reply
// cannot answer a settings test, which is held to a shorter answer, nor the other way round.
func (s *Server) answer(a *addon, call uint64, op string, r addonapi.CommandReply) bool {
	s.mu.Lock()
	p, ok := a.calls[call]
	ok = ok && p.op == op
	if ok {
		delete(a.calls, call)
	}
	s.mu.Unlock()
	if ok {
		p.ch <- r
	}
	return ok
}

// longAnswer is whether call is the assistant's, whose answer may be longer than Home Assistant's.
func (s *Server) longAnswer(a *addon, call uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := a.calls[call]
	return ok && p.long
}

// timerToken takes one of the add-on's timer.start and timer.cancel tokens: each writes nothing to
// the flash now, but a timer that rings is a sound and a line on the screen, and churning them is
// never what an add-on means to do.
func (s *Server) timerToken(a *addon) error {
	s.mu.Lock()
	ok := a.timerOp.take(s.Now())
	s.mu.Unlock()
	if !ok {
		s.strike(a)
		return addonapi.Errorf(addonapi.CodeRateLimited, "timers are started and canceled %d at once, then one every %v",
			addonapi.TimerOpBurst, addonapi.TimerOpEvery)
	}
	return nil
}

// The daemon's half: what Home Assistant, the setup page and the device send an add-on.

// errNotRunning is an add-on that is not connected to hear it.
func errNotRunning(id string) error {
	return addonapi.Errorf(addonapi.CodeUnavailable, "the add-on %s is not running, or not connected to the device", id)
}

// first is the add-on and its first connection that said hello, for something that goes to one of them.
func (s *Server) first(id string) (*addon, *conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.addons[id]
	if a == nil {
		return nil, nil
	}
	var best *conn
	for c := range a.conns {
		if c.greeted() && (best == nil || c.id < best.id) {
			best = c
		}
	}
	return a, best
}

// ask sends an event to the add-on's first connection and waits for its reply, as a command or a test
// does, until ctx ends. long lets the answer be past addonapi.MaxAnswer.
func (s *Server) ask(ctx context.Context, id, event, op string, long bool, data func(call uint64) any) (addonapi.CommandReply, error) {
	a, c := s.first(id)
	if c == nil {
		return addonapi.CommandReply{}, errNotRunning(id)
	}
	ch := make(chan addonapi.CommandReply, 1)
	s.mu.Lock()
	a.nextCall++
	call := a.nextCall
	a.calls[call] = &pending{ch: ch, op: op, long: long}
	s.mu.Unlock()
	c.send(addonapi.Event{Event: event, Data: mustJSON(data(call))})
	select {
	case r, ok := <-ch:
		if !ok {
			return r, errNotRunning(id)
		}
		return r, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(a.calls, call)
		s.mu.Unlock()
		return addonapi.CommandReply{}, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on %s did not answer in time", id)
	}
}

func mustJSON(v any) json.RawMessage {
	b, err := addonapi.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// Command calls one of an add-on's commands, checked against its declaration. With wait it waits,
// until ctx ends, for the add-on's answer, which it returns; without, it returns once the command is
// sent. from is "action", "button" or, through Assistant, addonapi.FromAssistant.
func (s *Server) Command(ctx context.Context, id, name string, args map[string]any, from string, wait bool) (string, error) {
	r, err := s.command(ctx, id, name, args, from, wait)
	return r.Text, err
}

// command is Command with the whole of the answer.
func (s *Server) command(ctx context.Context, id, name string, args map[string]any, from string, wait bool) (addonapi.CommandReply, error) {
	var none addonapi.CommandReply
	g, ok := s.Grant(id)
	if !ok {
		return none, errNotRunning(id)
	}
	if !g.Has(addonapi.CapCommands) {
		return none, addonapi.Errorf(addonapi.CodeDenied, "the add-on %s has no commands", id)
	}
	cmd, ok := addonapi.FindCommand(g.Commands, name)
	if !ok {
		return none, bad("the add-on %s has no command %q", id, name)
	}
	args = cmd.CoerceArgs(args)
	if err := cmd.CheckArgs(args); err != nil {
		return none, bad("%v", err)
	}
	assistant := from == addonapi.FromAssistant
	if assistant {
		s.assistantAsked(id)
	} else {
		// Home Assistant asked something of the add-on: for a moment it may bring its page up or hold the
		// screen (screen.open, screen.hold).
		s.homeAsked(id)
	}
	if !wait {
		_, c := s.first(id)
		if c == nil {
			return none, errNotRunning(id)
		}
		c.send(addonapi.Event{Event: addonapi.EventCommand, Data: mustJSON(addonapi.CommandEvent{Command: name, Args: args, From: from})})
		return none, nil
	}
	r, err := s.ask(ctx, id, addonapi.EventCommand, addonapi.OpCommandReply, assistant, func(call uint64) any {
		return addonapi.CommandEvent{Call: call, Command: name, Args: args, From: from}
	})
	if err != nil {
		return none, err
	}
	if assistant && len(r.Text) > addonapi.MaxAssistantAnswer {
		r.Text = strings.ToValidUTF8(r.Text[:addonapi.MaxAssistantAnswer], "")
	}
	if !r.OK {
		why := r.Text
		if why == "" {
			why = "it did not work"
		}
		return none, fmt.Errorf("%s: %s", id, why)
	}
	return r, nil
}

// Assistant is Command for the device's voice assistant: only a command the add-on gives it, and one at a
// time, a call it stopped waiting for no longer counted.
func (s *Server) Assistant(ctx context.Context, id, name string, args map[string]any) (string, error) {
	r, err := s.AssistantAnswer(ctx, id, name, args)
	return r.Text, err
}

// AssistantAnswer is Assistant with the whole of the answer: its words, and how long the add-on asks the
// device to go on listening after them.
func (s *Server) AssistantAnswer(ctx context.Context, id, name string, args map[string]any) (addonapi.CommandReply, error) {
	var none addonapi.CommandReply
	s.mu.Lock()
	a := s.addons[id]
	switch {
	case a == nil:
		s.mu.Unlock()
		return none, errNotRunning(id)
	case !a.grant.Has(addonapi.CapAssistant) || !slices.Contains(a.grant.Assistant, name):
		s.mu.Unlock()
		return none, addonapi.Errorf(addonapi.CodeDenied, "the add-on %s does not give the assistant a command %q", id, name)
	case a.assisting:
		s.mu.Unlock()
		return none, addonapi.Errorf(addonapi.CodeBusy, "the add-on %s is still working on the last command", id)
	}
	a.assisting = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		a.assisting = false
		s.mu.Unlock()
	}()
	return s.command(ctx, id, name, args, addonapi.FromAssistant, true)
}

// Test asks an add-on whether the settings in the form work: ok, or why not.
func (s *Server) Test(ctx context.Context, id string, values map[string]any) (bool, string, error) {
	g, ok := s.Grant(id)
	if !ok {
		return false, "", errNotRunning(id)
	}
	if !g.Has(addonapi.CapSettings) || g.Settings == nil || !g.Settings.Test {
		return false, "", addonapi.Errorf(addonapi.CodeDenied, "the add-on %s has no settings test", id)
	}
	r, err := s.ask(ctx, id, addonapi.EventSettingsTest, addonapi.OpSettingsReply, false, func(call uint64) any {
		return addonapi.SettingsTest{Call: call, Values: values}
	})
	if err != nil {
		return false, "", err
	}
	return r.OK, r.Text, nil
}

// EntityCommand tells an add-on Home Assistant set one of its entities or pressed one of its buttons.
// A switch turned on or off from Home Assistant is Home Assistant asking the add-on, so for a moment
// it may bring its page up or hold the screen (screen.open, screen.hold), as a command allows. A text
// set from Home Assistant allows bringing the page up, and never holding the screen.
func (s *Server) EntityCommand(id string, ev addonapi.EntityCommand) {
	if g, ok := s.Grant(id); ok {
		if ent, found := addonapi.FindEntity(g.Entities, ev.ID); found {
			switch ev.State.(type) {
			case bool:
				if ent.Domain == addonapi.DomainSwitch {
					s.homeAsked(id)
				}
			case string:
				if ent.Domain == addonapi.DomainText {
					s.textAsked(id)
				}
			}
		}
	}
	s.Emit(id, addonapi.EventEntityCommand, ev)
}

// Emit sends an event to every connection of the add-on that has said hello.
func (s *Server) Emit(id, event string, data any) {
	s.mu.Lock()
	a := s.addons[id]
	var conns []*conn
	if a != nil {
		for c := range a.conns {
			if c.greeted() {
				conns = append(conns, c)
			}
		}
	}
	s.mu.Unlock()
	if len(conns) == 0 {
		return
	}
	ev := addonapi.Event{Event: event, Data: mustJSON(data)}
	for _, c := range conns {
		c.send(ev)
	}
}

// webAddress is whether s is an http or https address with a host, of at most MaxURL plain ASCII
// characters, with no space or control character, which would end the header it is sent in, and no user or
// password, which would be sent to the server with it.
func webAddress(s string) bool {
	if len(s) > addonapi.MaxURL || strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
}

// headerWords is whether s may be a User-Agent: at most MaxUserAgent of ASCII's characters that are seen,
// and spaces.
func headerWords(s string) bool {
	return len(s) <= addonapi.MaxUserAgent && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r > '~' })
}
