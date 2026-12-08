//go:build !dot && !spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// On a Show: a chosen add-on face draws its page scene whole screen, falls back to Classic when
// absent (keeping the choice), suppresses its own card while allowing another add-on's card, is
// outranked by rings / Now Playing / night clock / screen off (reporting face.state), ignores Clock
// position, and routes taps and sideways swipes per face1 rules.
func TestAddonFaceShowBehavior(t *testing.T) {
	previewFont(t)
	fh, d, _ := useFaceHost(t)
	sh := &fakeHost{tiles: []addonhost.ScreenTile{
		{ID: "radio", Name: "Radio"},
		{ID: "meals", Name: "Meals"},
	}}
	useHost(t, sh)

	fh.mu.Lock()
	fh.addons = []addonhost.FaceAddon{{ID: "radio", Name: "Radio", ShowTime: true}}
	fh.mu.Unlock()
	refreshAddonFaces()
	if err := config.Set().Screen().ClockStyle("addon:radio"); err != nil {
		t.Fatal(err)
	}
	if cornerStyle("addon:radio") {
		t.Error("cornerStyle(addon:radio) = true; Clock position must not apply to a face")
	}

	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)

	// Fallback: no scene set yet -> s.addonFace is nil, Classic clock is drawn, choice stays.
	d.addonFrameBegin()
	sFallback := scene{now: at, phase: "idle", style: styleFactsFor(clockStyle(), at)}
	d.addonFaceScene(&sFallback, true, at)
	d.addonSettle()
	if sFallback.addonFace != nil {
		t.Fatal("face without scene populated s.addonFace")
	}
	if config.Get().Screen.ClockStyle != "addon:radio" {
		t.Fatal("fallback cleared saved ClockStyle")
	}
	imgClassic := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	newRenderer(imgClassic).draw(scene{now: at, phase: "idle", style: styleFactsFor(styleClassic, at)})
	imgFallback := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	newRenderer(imgFallback).draw(sFallback)
	if string(imgFallback.Pix) != string(imgClassic.Pix) {
		t.Error("fallback frame did not match Classic clock")
	}

	// Once the add-on sets a scene, the face draws (whole screen, no name bar, no ×) and reports
	// face.state shown. Its own card is suppressed; another add-on's card may still show.
	sh.set("radio", addonapi.OnPage, sampleFacePage(), at)
	sh.set("radio", addonapi.OnCard, addonapi.Text("Radio own card"), at.Add(time.Second))
	sh.set("meals", addonapi.OnCard, addonapi.Text("Meals card"), at)

	d.addonFrameBegin()
	sFace := scene{now: at, phase: "idle", style: styleFactsFor(clockStyle(), at)}
	d.addonFaceScene(&sFace, true, at)
	d.addonCardScene(&sFace, true)
	d.addonSettle()
	if sFace.addonFace == nil {
		t.Fatal("face with scene did not populate s.addonFace")
	}
	if !sFace.addonFace.showTime {
		t.Error("sFace.addonFace.showTime = false, want true")
	}
	if sFace.addonCard == nil || sFace.addonCard.id != "meals" {
		t.Fatalf("addonCard over radio face = %+v, want meals (own radio card suppressed)", sFace.addonCard)
	}
	if got := clockFrameKey(sFace); got != "" {
		t.Errorf("clockFrameKey for add-on face = %q, want empty", got)
	}
	if st, ok := fh.lastState(); !ok || !st.shown || st.reason != addonapi.FaceReasonShown || st.chosen != "radio" {
		t.Fatalf("face.state when shown = %+v (ok=%v)", st, ok)
	}

	imgFace := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	r := newRenderer(imgFace)
	r.draw(sFace)
	if string(imgFace.Pix) == string(imgClassic.Pix) {
		t.Error("drawn add-on face was identical to Classic clock")
	}
	d.r = r

	// Touch on a button reaches the add-on as touch on page; tap elsewhere does nothing.
	var playPt image.Point
	r.zmu.Lock()
	for _, b := range r.addon.faceAt.lay.boxes {
		if b.tap == "play" {
			playPt = b.r.Min.Add(b.r.Size().Div(2))
			break
		}
	}
	r.zmu.Unlock()
	if playPt == (image.Point{}) {
		t.Fatal("play button not found in face layout")
	}
	if !d.addonFaceGesture(touch.Gesture{Kind: touch.Tap, X: playPt.X, Y: playPt.Y}) {
		t.Fatal("tap on face button was not handled")
	}
	if !sh.said("touch radio page play") {
		t.Errorf("tap on face button did not send touch: %v", sh.calls)
	}
	// Tap on empty area is consumed and sends nothing.
	before := len(sh.calls)
	if !d.addonFaceGesture(touch.Gesture{Kind: touch.Tap, X: 2, Y: 2}) {
		t.Fatal("tap on empty face area was not consumed")
	}
	if len(sh.calls) != before {
		t.Errorf("tap on empty face area sent calls: %v", sh.calls[before:])
	}

	// Sideways swipe with "Swipe between clock styles" off goes to the add-on as swipe.
	_ = config.Set().Screen().NoStyleSwipe(true)
	if !d.addonFaceGesture(touch.Gesture{Kind: touch.SwipeLeft, X: 500, Y: 240}) {
		t.Fatal("swipe left on face was not handled")
	}
	if !sh.said("swipe radio left") {
		t.Errorf("swipe with style swipe off did not reach add-on: %v", sh.calls)
	}
	if clockStyle() != "addon:radio" {
		t.Errorf("swipe with style swipe off changed clock style to %q", clockStyle())
	}

	// Sideways swipe with "Swipe between clock styles" on steps Clock style off the face.
	_ = config.Set().Screen().NoStyleSwipe(false)
	if !d.addonFaceGesture(touch.Gesture{Kind: touch.SwipeLeft, X: 500, Y: 240}) {
		t.Fatal("swipe left with style swipe on was not handled")
	}
	if clockStyle() == "addon:radio" {
		t.Error("swipe with style swipe on did not step off the face")
	}

	// Restore radio as chosen to test outranking states (ring, Now Playing, night clock, screen off).
	_ = config.Set().Screen().ClockStyle("addon:radio")

	// Ring outranks the face -> preempted.
	d.addonFrameBegin()
	sRing := scene{now: at, phase: "idle", ring: ringState{alarm: &alarm.Ring{Label: "Wake"}}}
	d.addonFaceScene(&sRing, false, at)
	d.addonSettle()
	if sRing.addonFace != nil {
		t.Error("ring did not outrank the face")
	}
	if st, ok := fh.lastState(); !ok || st.shown || st.reason != addonapi.FaceReasonPreempted {
		t.Fatalf("face.state under ring = %+v", st)
	}

	// Now Playing (of other media) outranks the face -> preempted.
	d.addonFrameBegin()
	sMusic := scene{now: at, phase: "idle", nowPlaying: true}
	d.addonFaceScene(&sMusic, false, at)
	d.addonSettle()
	if sMusic.addonFace != nil {
		t.Error("Now Playing did not outrank the face")
	}

	// Night clock outranks the face -> night.
	d.addonFrameBegin()
	sNight := scene{now: at, phase: "idle", redClock: true}
	d.addonFaceScene(&sNight, true, at)
	d.addonSettle()
	if sNight.addonFace != nil {
		t.Error("night clock did not outrank the face")
	}
	if st, ok := fh.lastState(); !ok || st.shown || st.reason != addonapi.FaceReasonNight {
		t.Fatalf("face.state under night clock = %+v", st)
	}

	// Screen off -> off.
	d.addonFrameBegin()
	d.addonFaceOff()
	d.addonSettle()
	if st, ok := fh.lastState(); !ok || st.shown || st.reason != addonapi.FaceReasonOff {
		t.Fatalf("face.state when screen off = %+v", st)
	}
}
