//go:build !dot && !spot

package display

import (
	"image"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// Auto-cycle on Show, Skylight and Panel runs only on an unobstructed, daytime plain clock (or
// add-on home face), and pauses for every turn, sheet, ring, Now Playing, night light, or overlay.
func TestStyleCycleEligibleShow(t *testing.T) {
	plain := func() scene { return scene{phase: "idle"} }

	if s := plain(); !styleCycleEligible(&s, true, false) {
		t.Fatal("plain daytime clock was not eligible")
	}
	if s := plain(); !func() bool { s.addonFace = &addonFaceView{}; return styleCycleEligible(&s, true, false) }() {
		t.Fatal("plain daytime add-on home face was not eligible")
	}

	cases := []struct {
		name     string
		boring   bool
		answerUp bool
		mutate   func(*scene)
	}{
		{"not boring (turn/sheet/ring/nowPlaying/camera/dash/deck/weather/calendar/alert/video)", false, false, nil},
		{"red night clock", true, false, func(s *scene) { s.redClock = true }},
		{"dimmed night light", true, false, func(s *scene) { s.nightDim = true }},
		{"wake light sunrise", true, false, func(s *scene) { s.sunrise = 0.25 }},
		{"photo screensaver", true, false, func(s *scene) { s.slideshowScreensaver = image.NewRGBA(image.Rect(0, 0, 1, 1)) }},
		{"call bar / call active", true, false, func(s *scene) { s.call = phone.State{Phase: phone.Ringing} }},
		{"turn cue light", true, false, func(s *scene) { s.cue = "listening" }},
		{"turn over add-on page", true, false, func(s *scene) { s.turnOver = true }},
		{"lingering voice answer", true, true, nil},
		{"drawer open", true, false, func(s *scene) { s.showDrawer = true }},
		{"panel apps popup", true, false, func(s *scene) { s.appsPop = true }},
		{"setup let-in prompt", true, false, func(s *scene) { s.setupAsking = true }},
		{"PIN pad open", true, false, func(s *scene) { s.pin = pinView{open: true} }},
		{"notification card", true, false, func(s *scene) { s.showNotification = true }},
		{"reminder card", true, false, func(s *scene) { s.showReminder = true }},
		{"calendar popup", true, false, func(s *scene) { s.popup = &hass.Event{Summary: "Meeting"} }},
		{"announcement strip", true, false, func(s *scene) { s.showAnnouncement = true }},
		{"recording announcement", true, false, func(s *scene) { s.announceRecording = true }},
		{"add-on card overlay", true, false, func(s *scene) { s.addonCard = &addonCardView{} }},
		{"hide-photo sheet", true, false, func(s *scene) { s.photoHide = &photoHideView{} }},
		{"firmware update dialog", true, false, func(s *scene) { s.updateActive = true }},
		{"captive portal", true, false, func(s *scene) { s.portal = &portalView{} }},
		{"camera test", true, false, func(s *scene) { s.camtest = &camTestView{} }},
		{"QR scan", true, false, func(s *scene) { s.qrscan = &qrScanView{} }},
		{"volume overlay", true, false, func(s *scene) { s.showVolume = true }},
		{"volume slider", true, false, func(s *scene) { s.volSlider = volumeSliderView{open: true} }},
		{"DLNA video prompt", true, false, func(s *scene) { s.showVideoAsk = true }},
		{"cast accept prompt", true, false, func(s *scene) { s.showCastAsk = true }},
		{"color sheet", true, false, func(s *scene) { s.dashColor = &dashboard.LightColor{} }},
		{"media sheet", true, false, func(s *scene) { s.dashMedia = &mediaView{} }},
		{"climate sheet", true, false, func(s *scene) { s.dashClimate = &climateView{} }},
		{"fan sheet", true, false, func(s *scene) { s.dashFan = &fanView{} }},
		{"alarm sheet", true, false, func(s *scene) { s.dashAlarm = &alarmView{} }},
		{"music library sheet", true, false, func(s *scene) { s.dashLibrary = &libraryView{} }},
	}

	for _, tc := range cases {
		s := plain()
		if tc.mutate != nil {
			tc.mutate(&s)
		}
		if styleCycleEligible(&s, tc.boring, tc.answerUp) {
			t.Errorf("%s: eligible = true, want false", tc.name)
		}
	}
}
