//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// artScene is the Weather clock style over the weather art with snow falling, at.
func artScene(t *testing.T, at time.Time) scene {
	t.Helper()
	rise, set := at.Add(-7*time.Hour), at.Add(5*time.Hour)
	k := artKey{artSnow, artDay, showWide, showHigh, artSeed()}
	arts.mu.Lock()
	if arts.land == nil || arts.land.key != k {
		arts.land, arts.frame, arts.frameAt = paintLandscape(k), nil, 0
	}
	arts.mu.Unlock()
	frame := artFrame(at, "snowy", rise, set, true, artMoon{}, showWide, showHigh)
	if frame == nil {
		t.Fatal("no weather art frame")
	}
	return scene{now: at, phase: "idle", weather: home.Weather{Condition: "snowy", Temp: "28°"}, slideshow: frame, artFx: fxSnow,
		style: styleFacts{kind: styleWeather, chosen: true}}
}

// The Weather style's key holds through the minute and changes with it; another style's changes each
// second; and a frame that is more than the clock has none.
func TestClockFrameKeyHoldsForWhatThePageShows(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 6, 14, 7, 1, 0, time.Local)
	a, b := artScene(t, at), artScene(t, at.Add(8*time.Second))
	if ka, kb := clockFrameKey(a), clockFrameKey(b); ka == "" || ka != kb {
		t.Fatalf("Weather style, same minute and art: keys differ or empty")
	}
	if c := artScene(t, at.Add(time.Minute)); clockFrameKey(c) == clockFrameKey(a) {
		t.Fatal("Weather style: the key did not change with the minute")
	}
	a.style, b.style = styleFacts{kind: styleBig, chosen: true}, styleFacts{kind: styleBig, chosen: true}
	if clockFrameKey(a) == clockFrameKey(b) {
		t.Fatal("another style: the key held across seconds")
	}
	a.phase = "listening"
	if clockFrameKey(a) != "" {
		t.Fatal("a turn's frame has a key")
	}
	a.phase, a.slideshowCollageTitle = "idle", "On this day"
	if clockFrameKey(a) == "" {
		t.Fatal("a collage with its title there has no key")
	}
	a.photoWordsShort = 26
	if clockFrameKey(a) != "" {
		t.Fatal("a collage whose title is still fading in has a key: the frame could stay as it is")
	}
}

// A frame that only moves the sky is the frame kept by the last whole one with the snow at its own
// time: the same as drawing it all again, where the page has not changed.
func TestSkyAgainIsTheWholeFrame(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 6, 14, 7, 1, 0, time.Local)
	later := at.Add(300 * time.Millisecond)

	whole := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	newRenderer(whole).draw(artScene(t, later))

	kept := image.NewRGBA(whole.Rect)
	r := newRenderer(kept)
	r.draw(artScene(t, at))
	if !r.skyKept {
		t.Fatal("the frame with snow over the art kept nothing")
	}
	if !r.skyAgain(artScene(t, later)) {
		t.Fatal("skyAgain could not lay the sky again")
	}
	if !bytes.Equal(whole.Pix, kept.Pix) {
		t.Fatal("the sky laid again over the kept frame is not the frame drawn whole")
	}
}

// Only rain or snow falling keeps the frame: the art with a calm sky, or a photo, has nothing to lay
// again, and its frames a second apart are skipped instead.
func TestNothingFallingKeepsNoFrame(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 6, 14, 7, 1, 0, time.Local)
	for name, mod := range map[string]func(*scene){
		"calm art": func(s *scene) { s.artFx = fxNone },
		"a photo":  func(s *scene) { s.artFx, s.slideshow = fxNone, image.NewRGBA(image.Rect(0, 0, showWide, showHigh)) },
	} {
		s := artScene(t, at)
		mod(&s)
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		r.draw(s)
		if r.skyKept || r.artDrawn {
			t.Errorf("%s: a frame was kept for a sky with nothing falling", name)
		}
		if !r.plainDrawn {
			t.Errorf("%s: the clock page was not noted as drawn", name)
		}
	}
}

// The key is printed, so it holds values: no map, which printing walks while somebody else may write it,
// and no pointer, which prints as where it is rather than what it holds; a time's zone is the one
// pointer allowed, since it is the same zone for as long as the device runs. The station's pictures are
// in the key by where they are (radioArt, radioThumb), and their pointers left empty.
func TestClockKeyHoldsValues(t *testing.T) {
	emptied := map[string]bool{"clockKey.radio.Art": true, "clockKey.radio.Thumb": true}
	pic := image.NewRGBA(image.Rect(0, 0, 4, 4))
	if k := clockKeyOf(scene{radio: home.Radio{Art: pic, Thumb: pic}}, time.Time{}); k.radio.Art != nil || k.radio.Thumb != nil || k.radioArt == 0 {
		t.Fatal("the station's pictures are in the key as pointers")
	}
	seen := map[reflect.Type]bool{}
	var walk func(tp reflect.Type, path string)
	walk = func(tp reflect.Type, path string) {
		if seen[tp] && tp.Kind() != reflect.Pointer {
			return
		}
		seen[tp] = true
		switch tp.Kind() {
		case reflect.Pointer:
			if tp != reflect.TypeOf(&time.Location{}) && !emptied[path] {
				t.Errorf("%s is a pointer (%v)", path, tp)
			}
		case reflect.Map, reflect.Func, reflect.Chan, reflect.Interface, reflect.UnsafePointer:
			t.Errorf("%s is a %v (%v)", path, tp.Kind(), tp)
		case reflect.Struct:
			for i := 0; i < tp.NumField(); i++ {
				walk(tp.Field(i).Type, path+"."+tp.Field(i).Name)
			}
		case reflect.Slice, reflect.Array:
			walk(tp.Elem(), path+"[]")
		}
	}
	walk(reflect.TypeOf(clockKey{}), "clockKey")
}

// A pointer made again for each scene with the same thing in it is the same key: an alarm set (the
// alarms' view makes its Next for each call) and an add-on's card (copied for each frame) keep the
// Weather style's key through the minute, and what they point at changing changes it.
func TestClockKeyFollowsPointers(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 6, 14, 7, 1, 0, time.Local)
	due := at.Add(9 * time.Hour)
	withAlarm := func(s scene, label string) scene {
		s.alarms = alarm.View{
			Next:      &alarm.Upcoming{Key: "a1", Label: label, At: due},
			NextAlarm: &alarm.Upcoming{Key: "a1", Label: label, At: due},
			Local:     []config.Alarm{{ID: "a1", Hour: 23, Minute: 7, Label: "Work", On: true}},
		}
		return s
	}
	a, b := withAlarm(artScene(t, at), "Work"), withAlarm(artScene(t, at.Add(8*time.Second)), "Work")
	if ka := clockFrameKey(a); ka == "" || ka != clockFrameKey(b) {
		t.Fatal("an alarm set: the key changed within the minute")
	}
	if c := withAlarm(artScene(t, at.Add(8*time.Second)), "Gym"); clockFrameKey(a) == clockFrameKey(c) {
		t.Fatal("the next alarm changed and the key did not") // only what the pointers hold differs
	}

	withCard := func(s scene, rev uint64) scene {
		v := addonCardView{id: "weather-plus", name: "Weather Plus"}
		v.sc.Rev, v.sc.Set = rev, 1
		s.addonCard = &v
		s.artFx = fxNone // a card over the art has rain behind the page, which has no key
		return s
	}
	a, b = withCard(artScene(t, at), 3), withCard(artScene(t, at.Add(8*time.Second)), 3)
	if ka := clockFrameKey(a); ka == "" || ka != clockFrameKey(b) {
		t.Fatal("an add-on's card: the key changed within the minute")
	}
	if c := withCard(artScene(t, at.Add(8*time.Second)), 4); clockFrameKey(a) == clockFrameKey(c) {
		t.Fatal("the card's scene changed and the key did not")
	}
}

// Whatever the clock page shows changes the key, each thing on its own.
func TestClockKeyChangesWithThePage(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 6, 14, 7, 1, 0, time.Local)
	base := artScene(t, at)
	base.artFx = fxNone
	ev := hass.Event{Summary: "Dentist", Start: at.Add(3 * time.Hour)}
	for name, mod := range map[string]func(*scene){
		"temperature":     func(s *scene) { s.weather.Temp = "29°" },
		"condition":       func(s *scene) { s.weather.Condition = "rainy" },
		"glance":          func(s *scene) { s.glance = []home.Chip{{Entity: "sensor.door", Text: "Open"}} },
		"timer":           func(s *scene) { s.timers = []timer.Countdown{{Name: "Tea", Left: time.Minute, Active: true}} },
		"next up":         func(s *scene) { s.nextUp = &nextUpCard{ev: ev} },
		"next then":       func(s *scene) { s.nextUp = &nextUpCard{ev: ev, then: &hass.Event{Summary: "Lunch"}} },
		"alarm":           func(s *scene) { s.alarms.NextAlarm = &alarm.Upcoming{Key: "a1", At: at.Add(time.Hour)} },
		"ringing":         func(s *scene) { s.ring.alarm = &alarm.Ring{Key: "a1", Label: "Work"} },
		"alerts":          func(s *scene) { s.alerts = home.AlertView{Here: []home.Alert{{Event: "Wind Advisory"}}} },
		"muted":           func(s *scene) { s.muted = true },
		"link":            func(s *scene) { s.linkDown = "wifi" },
		"addon listening": func(s *scene) { s.addonListening = true },
		"playing":         func(s *scene) { s.playing = true },
		"strip":           func(s *scene) { s.strip = true },
		"slider":          func(s *scene) { s.volSlider.open = true },
		"call button":     func(s *scene) { s.callButton = true },
		"missed":          func(s *scene) { s.missed = "1 missed call" },
		"trouble":         func(s *scene) { s.slideshowTrouble = "no photos" },
		"press":           func(s *scene) { s.press.on = true },
		"photo":           func(s *scene) { s.slideshow = image.NewRGBA(image.Rect(0, 0, showWide, showHigh)) },
		"collage title":   func(s *scene) { s.slideshowCollageTitle = "On this day" },
		"night dim":       func(s *scene) { s.nightDim = true },
		"radio":           func(s *scene) { s.radio.Configured = !s.radio.Configured },
		"card":            func(s *scene) { s.addonCard = &addonCardView{id: "x"} },
	} {
		k := base
		mod(&k)
		if clockFrameKey(k) == clockFrameKey(base) {
			t.Errorf("%s: the key did not change", name)
		}
	}
}

// Only rain or snow goes in front of the clock page, and only over a page with nothing on it: a storm,
// fog or wind is drawn under the page as before, and so is rain with the music strip, an add-on's card
// or the Call button up; those frames are drawn whole each time and keep nothing. The kept picture is
// let go once a frame keeps none.
func TestSkyInFrontOnlyOverThePlainPage(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 12, 6, 14, 7, 1, 0, time.Local)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	for name, mod := range map[string]func(*scene){
		"storm":       func(s *scene) { s.artFx = fxStorm },
		"fog":         func(s *scene) { s.artFx = fxFog },
		"strip":       func(s *scene) { s.strip = true },
		"call button": func(s *scene) { s.callButton = true },
		"slider":      func(s *scene) { s.volSlider.open = true },
		"card":        func(s *scene) { s.addonCard = &addonCardView{id: "x"} },
	} {
		r.draw(artScene(t, at))
		if !r.skyKept || r.skyUnder == nil {
			t.Fatal("snow over the plain page kept no frame")
		}
		s := artScene(t, at)
		mod(&s)
		if clockFrameKey(s) != "" {
			t.Errorf("%s: the weather under the page has a key", name)
		}
		r.draw(s)
		if r.skyKept || r.skyUnder != nil {
			t.Errorf("%s: a frame was kept, or the one before still held", name)
		}
		if !r.artDrawn {
			t.Errorf("%s: the weather was not drawn under the page", name)
		}
	}
}

// A page drawn instead of the clock has no key, so its frames are never skipped.
func TestPagesInsteadOfTheClockHaveNoKey(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	s := artScene(t, time.Date(2026, 12, 6, 14, 7, 1, 0, time.Local))
	for name, mod := range map[string]func(*scene){
		"sign-in": func(s *scene) { s.portal = &portalView{} },
		"qr":      func(s *scene) { s.qrscan = &qrScanView{} },
		"camtest": func(s *scene) { s.camtest = &camTestView{} },
		"ask":     func(s *scene) { s.showVideoAsk = true },
	} {
		k := s
		mod(&k)
		if clockFrameKey(k) != "" {
			t.Errorf("%s: has a clock key", name)
		}
	}
}
