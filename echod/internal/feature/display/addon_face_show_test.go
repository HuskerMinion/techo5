//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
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

	// Touch on a button reaches the add-on as touch on page.
	turns := standInTurn(t)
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
	if *turns != 0 {
		t.Error("tap on face button started a voice turn")
	}
	// A tap on an empty spot does what Tap on the clock says and sends the add-on nothing. The top band
	// is the settings sheet's: a tap there does nothing.
	tap := func(y int) {
		t.Helper()
		before := len(sh.calls)
		if !d.addonFaceGesture(touch.Gesture{Kind: touch.Tap, X: 2, Y: y}) {
			t.Fatal("tap on empty face area was not consumed")
		}
		if len(sh.calls) != before {
			t.Errorf("tap on empty face area sent calls: %v", sh.calls[before:])
		}
	}
	tap(2)
	if *turns != 0 {
		t.Error("tap in the top band started a voice turn")
	}
	foot := showHigh - 2
	d.view.Phase = "idle"
	tap(foot)
	if *turns != 1 {
		t.Errorf("Assist: %d turns, want 1", *turns)
	}
	_ = config.Set().Screen().ClockTap("nothing")
	tap(foot)
	if *turns != 1 {
		t.Error("Nothing: the tap started a voice turn")
	}
	_ = config.Set().Dashboard().Mode(config.DashboardDrawn)
	_ = config.Set().Screen().ClockTap("dashboard")
	tap(foot)
	if *turns != 1 || !d.dash {
		t.Errorf("Dashboard: %d turns, dashboard %v", *turns, d.dash)
	}
	d.dash = false
	_ = config.Set().Dashboard().Mode(config.DashboardOff)
	_ = config.Set().Screen().ClockTap("")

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

	// Now Playing (of other media) outranks the face -> preempted even if boring was passed true,
	// and drawing Now Playing clears stale r.addon.faceAt so addonFaceShowing() becomes false.
	d.addonFrameBegin()
	sMusic := scene{now: at, phase: "idle", nowPlaying: true}
	d.addonFaceScene(&sMusic, true, at)
	d.addonSettle()
	if sMusic.addonFace != nil {
		t.Error("Now Playing did not outrank the face")
	}
	if st, ok := fh.lastState(); !ok || st.shown || st.reason != addonapi.FaceReasonPreempted {
		t.Fatalf("face.state under Now Playing = %+v", st)
	}
	r.draw(sMusic)
	if d.addonFaceShowing() {
		t.Error("addonFaceShowing remained true after Now Playing drew")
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

// On a Show with a home face active: a running timer in the "big" style outranks the face (clearing
// faceAt and reporting preempted); the other timer styles (corner, line), the weather alert badge
// and the missed-call/missed-alarm line draw over the face with their tap zones active.
func TestAddonFaceShowTimersAlertAndMissed(t *testing.T) {
	previewFont(t)
	fh, d, _ := useFaceHost(t)
	sh := &fakeHost{tiles: []addonhost.ScreenTile{{ID: "radio", Name: "Radio"}}}
	useHost(t, sh)
	t.Cleanup(func() { _ = config.Set().Screen().TimerStyle(timerLine) })

	fh.mu.Lock()
	fh.addons = []addonhost.FaceAddon{{ID: "radio", Name: "Radio"}}
	fh.mu.Unlock()
	refreshAddonFaces()
	if err := config.Set().Screen().ClockStyle("addon:radio"); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	sh.set("radio", addonapi.OnPage, sampleFacePage(), at)

	running := []timer.Countdown{{ID: "t1", Name: "Pasta", Left: 3 * time.Minute, Total: 10 * time.Minute, Active: true}}

	// Big timer style outranks the face in addonFaceScene and clears faceAt on draw.
	if err := config.Set().Screen().TimerStyle(timerBig); err != nil {
		t.Fatal(err)
	}
	d.addonFrameBegin()
	sBig := scene{now: at, phase: "idle", style: styleFactsFor(clockStyle(), at), timers: running}
	d.addonFaceScene(&sBig, true, at)
	d.addonSettle()
	if sBig.addonFace != nil {
		t.Fatal("big timer style did not outrank the face")
	}
	if st, ok := fh.lastState(); !ok || st.shown || st.reason != addonapi.FaceReasonPreempted {
		t.Fatalf("face.state under big timer = %+v", st)
	}

	// Corner timer, weather alert badge, and missed line all draw over the face.
	if err := config.Set().Screen().TimerStyle(timerCorner); err != nil {
		t.Fatal(err)
	}
	d.addonFrameBegin()
	sBase := scene{now: at, phase: "idle", style: styleFactsFor(clockStyle(), at)}
	d.addonFaceScene(&sBase, true, at)
	d.addonSettle()
	if sBase.addonFace == nil {
		t.Fatal("face did not populate sBase.addonFace")
	}
	imgPlain := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	newRenderer(imgPlain).draw(sBase)

	sOver := sBase
	sOver.timers = running
	sOver.alerts = home.AlertView{Here: []home.Alert{{Event: "Wind Advisory", Color: color.RGBA{0xe9, 0xa2, 0x3b, 0xff}}}}
	sOver.missed = "Missed alarm · 7:00 AM"
	imgOver := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	r := newRenderer(imgOver)
	r.draw(sOver)
	if r.alertBadgeAt().Empty() {
		t.Error("weather alert badge was not drawn over the home face")
	}
	r.weatherMu.Lock()
	timersBox := r.timersAt
	r.weatherMu.Unlock()
	if timersBox.Empty() {
		t.Error("corner timer was not drawn over the home face")
	}
	// Missed line at bottom-left footer (y around showHigh-40..showHigh) must differ from plain face.
	footDiff := 0
	for y := showHigh - 44; y < showHigh; y++ {
		for x := 0; x < showWide/2; x++ {
			if imgPlain.RGBAAt(x, y) != imgOver.RGBAAt(x, y) {
				footDiff++
			}
		}
	}
	if footDiff == 0 {
		t.Error("missed-call/missed-alarm line did not draw over the home face")
	}

	// Foot timer style (Line) also draws over the face and registers timersAt.
	if err := config.Set().Screen().TimerStyle(timerLine); err != nil {
		t.Fatal(err)
	}
	rFoot := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	rFoot.draw(sOver)
	rFoot.weatherMu.Lock()
	footTimersBox := rFoot.timersAt
	rFoot.weatherMu.Unlock()
	if footTimersBox.Empty() {
		t.Error("foot timer (line style) was not drawn over the home face")
	}
}

// A face that draws the running timers itself ("face": {"timers": true}) stays up in every timer style,
// with nothing of the device's timers over it and no tap zone for them. A ring still takes the screen.
func TestAddonFaceDrawsItsOwnTimers(t *testing.T) {
	previewFont(t)
	fh, d, _ := useFaceHost(t)
	sh := &fakeHost{tiles: []addonhost.ScreenTile{{ID: "radio", Name: "Radio"}}}
	useHost(t, sh)
	t.Cleanup(func() { _ = config.Set().Screen().TimerStyle(timerLine) })

	fh.mu.Lock()
	fh.addons = []addonhost.FaceAddon{{ID: "radio", Name: "Radio", OwnTimers: true}}
	fh.mu.Unlock()
	refreshAddonFaces()
	if err := config.Set().Screen().ClockStyle("addon:radio"); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	sh.set("radio", addonapi.OnPage, sampleFacePage(), at)
	running := []timer.Countdown{{ID: "t1", Name: "Pasta", Left: 3 * time.Minute, Total: 10 * time.Minute, Active: true}}

	for _, style := range timerStyles {
		if err := config.Set().Screen().TimerStyle(style.value); err != nil {
			t.Fatal(err)
		}
		d.addonFrameBegin()
		s := scene{now: at, phase: "idle", style: styleFactsFor(clockStyle(), at), timers: running}
		d.addonFaceScene(&s, true, at)
		d.addonSettle()
		if s.addonFace == nil {
			t.Errorf("%s: the timer took the screen from the face", style.label)
			continue
		}
		with := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		r := newRenderer(with)
		r.draw(s)
		r.weatherMu.Lock()
		zone := r.timersAt
		r.weatherMu.Unlock()
		if !zone.Empty() {
			t.Errorf("%s: the device's timers have a tap zone over the face: %v", style.label, zone)
		}
		s.timers = nil
		without := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		newRenderer(without).draw(s)
		if !bytes.Equal(with.Pix, without.Pix) {
			t.Errorf("%s: the device drew its timers over the face", style.label)
		}

		s.timers, s.ring = running, ringState{timer: "Pasta"}
		ringing := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		newRenderer(ringing).draw(s)
		if bytes.Equal(ringing.Pix, without.Pix) {
			t.Errorf("%s: a ringing timer did not take the screen", style.label)
		}
	}
}

// On a light theme, drawFaceTime uses pal.ground for its backing rather than hard-coded black, so
// dark pal.text stays readable. And on a plain face with bar chips, the chips sit below the small
// time overlay and clear of the Show's centered status pill.
func TestAddonFaceTimeLightThemeAndBarChipsPlacement(t *testing.T) {
	previewFont(t)
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)

	// Light theme: bright ground, dark text.
	oldW, oldA, oldC, oldD, oldE := walnut, amber, cream, dim, ember
	t.Cleanup(func() { walnut, amber, cream, dim, ember = oldW, oldA, oldC, oldD, oldE })
	walnut = color.RGBA{0xf4, 0xf0, 0xe8, 0xff}
	cream = color.RGBA{0x1a, 0x16, 0x12, 0xff}
	dim = color.RGBA{0x5a, 0x52, 0x48, 0xff}
	ember = color.RGBA{0xd4, 0xcc, 0xc0, 0xff}

	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	// Paint a dark background underneath so the backing's light ground stands out clearly.
	r := newRenderer(img)
	fillCanvas(img, color.RGBA{0x10, 0x10, 0x10, 0xff})
	r.drawFaceTime(at, image.Rectangle{})
	_, box, _, _ := r.faceTimeBox(clockText(at), image.Rectangle{})
	// Inside the left padding of the time pill, the blended backing must be light (pal.ground at
	// 0.80 alpha over #101010 gives ~#c6c3bd), never hard-coded black.
	sample := img.RGBAAt(box.Min.X+4, box.Min.Y+box.Dy()/2)
	if sample.R < 150 || sample.G < 150 || sample.B < 150 {
		t.Errorf("light theme drawFaceTime backing pixel = %v, expected light pal.ground backing", sample)
	}

	// Bar chips on a plain face with showTime=true must start below faceTimeBox (no overlap).
	barPage := addonapi.Block{
		Type: addonapi.BlockColumn,
		Bar: []addonapi.Block{
			addonapi.Chip("favs", "Favorites", ""),
			addonapi.Chip("local", "Nearby", ""),
		},
		Children: []addonapi.Block{addonapi.Title("Stations")},
	}
	rChips := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	v := &addonFaceView{id: "radio", name: "Radio", sc: hostScene{Root: barPage, Rev: 1}, showTime: true}
	rChips.addonFace(scene{now: at, addonFace: v})
	rChips.zmu.Lock()
	barLay := rChips.addon.faceAt.bar
	rChips.zmu.Unlock()
	if barLay == nil || len(barLay.boxes) == 0 {
		t.Fatal("face bar chips were not laid out")
	}
	_, timeBox, _, _ := rChips.faceTimeBox(clockText(at), image.Rectangle{})
	for _, b := range barLay.boxes {
		if b.r.Overlaps(timeBox) {
			t.Errorf("face bar chip %v overlaps small time box %v", b.r, timeBox)
		}
	}

	// With showTime=false and the muted status pill up, bar chips must stay clear of the centered
	// status pill (either stopping before pill.Min.X or wrapping below it).
	rPill := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	sMuted := scene{
		now:       at,
		muted:     true,
		unlitMute: true,
		addonFace: &addonFaceView{id: "radio", name: "Radio", sc: hostScene{Root: barPage, Rev: 1}, showTime: false},
	}
	pill := rPill.headerPillAt(sMuted)
	if pill.Empty() {
		t.Fatal("expected non-empty headerPillAt when muted")
	}
	rPill.addonFace(sMuted)
	rPill.zmu.Lock()
	pillBar := rPill.addon.faceAt.bar
	rPill.zmu.Unlock()
	if pillBar == nil || len(pillBar.boxes) == 0 {
		t.Fatal("muted face bar chips were not laid out")
	}
	for _, b := range pillBar.boxes {
		if b.r.Overlaps(pill) {
			t.Errorf("face bar chip %v overlaps status pill %v", b.r, pill)
		}
	}
}
