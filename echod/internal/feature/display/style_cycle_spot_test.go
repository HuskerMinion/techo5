//go:build spot

package display

import (
	"image"
	"testing"
)

// Auto-cycle on the Echo Spot runs only on an unobstructed, daytime plain clock (or add-on home
// face), and pauses for every turn, sheet, ring menu, ring, Now Playing, night light, or overlay.
func TestStyleCycleEligibleSpot(t *testing.T) {
	plain := func() roundScene { return roundScene{phase: "idle"} }

	if s := plain(); !styleCycleEligibleSpot(&s, true, false, false) {
		t.Fatal("plain daytime Spot clock was not eligible")
	}
	if s := plain(); !func() bool { s.addonFace = &addonFaceView{}; return styleCycleEligibleSpot(&s, true, false, false) }() {
		t.Fatal("plain daytime Spot add-on home face was not eligible")
	}

	cases := []struct {
		name      string
		boring    bool
		nightGlow bool
		answerUp  bool
		mutate    func(*roundScene)
	}{
		{"not boring (turn/sheet/menu/ring/nowPlaying/camera/volume/addonPage)", false, false, false, nil},
		{"dimmed night light", true, true, false, nil},
		{"red night clock", true, false, false, func(s *roundScene) { s.redClock = true }},
		{"wake light sunrise", true, false, false, func(s *roundScene) { s.sunrise = 0.4 }},
		{"photo screensaver", true, false, false, func(s *roundScene) { s.slideshowScreensaver = image.NewRGBA(image.Rect(0, 0, 1, 1)) }},
		{"turn cue rim", true, false, false, func(s *roundScene) { s.cue = "listening" }},
		{"turn over add-on page", true, false, false, func(s *roundScene) { s.turnOver = true }},
		{"lingering voice answer", true, false, true, nil},
		{"dashboard face", true, false, false, func(s *roundScene) { s.showDash = true }},
		{"video face", true, false, false, func(s *roundScene) { s.showVideo = true }},
		{"DLNA video prompt", true, false, false, func(s *roundScene) { s.showVideoAsk = true }},
		{"weather alert face", true, false, false, func(s *roundScene) { s.showAlert = true }},
		{"Bluetooth pairing", true, false, false, func(s *roundScene) { s.btPairing = true }},
		{"setup let-in prompt", true, false, false, func(s *roundScene) { s.setupAsking = true }},
		{"first run", true, false, false, func(s *roundScene) { s.firstRunUp = true }},
		{"PIN pad open", true, false, false, func(s *roundScene) { s.pin = pinView{open: true} }},
		{"captive portal", true, false, false, func(s *roundScene) { s.portal = &portalView{} }},
		{"notification card", true, false, false, func(s *roundScene) { s.showNotification = true }},
		{"reminder card", true, false, false, func(s *roundScene) { s.showReminder = true }},
		{"announcement overlay", true, false, false, func(s *roundScene) { s.showAnnouncement = true }},
		{"recording announcement", true, false, false, func(s *roundScene) { s.announceRecording = true }},
		{"add-on card overlay", true, false, false, func(s *roundScene) { s.addonCard = &addonCardView{} }},
		{"hide-photo sheet", true, false, false, func(s *roundScene) { s.photoHide = &photoHideView{} }},
	}

	for _, tc := range cases {
		s := plain()
		if tc.mutate != nil {
			tc.mutate(&s)
		}
		if styleCycleEligibleSpot(&s, tc.boring, tc.nightGlow, tc.answerUp) {
			t.Errorf("%s: eligible = true, want false", tc.name)
		}
	}
}
