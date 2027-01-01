//go:build !dot && !spot

package display

import (
	"image"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// On the Show, a sideways swipe in the full camera view steps to the next (left) or previous (right)
// camera in the Camera list order, wrapping around either end (#930).
func TestShowCameraSidewaysSwipeStepsInListOrder(t *testing.T) {
	d := noticeDisplay(t, showWide, showHigh)
	t.Cleanup(func() { home.Get().HideCamera() })

	cams := []config.Camera{
		{Entity: "camera.front_door", Name: "Front door"},
		{Entity: "camera.deck", Name: "Deck"},
		{Entity: "camera.garage", Name: "Garage"},
	}
	if err := home.SetCameras(cams, false); err != nil {
		t.Fatal(err)
	}
	if err := home.SetCameraList(true, []string{"camera.garage", "camera.front_door", "camera.deck"}); err != nil {
		t.Fatal(err)
	}

	home.Get().ShowCamera("camera.garage", time.Minute)
	swipe := func(k touch.Kind, want string) {
		t.Helper()
		d.gesture(touch.Gesture{Kind: k, X: showWide / 2, Y: showHigh / 2})
		within(t, string(k)+" to "+want, func() bool {
			v, up := home.Get().Camera()
			return up && v.Entity == want
		})
	}

	swipe(touch.SwipeLeft, "camera.front_door")
	swipe(touch.SwipeLeft, "camera.deck")
	swipe(touch.SwipeLeft, "camera.garage")
	swipe(touch.SwipeRight, "camera.deck")
	swipe(touch.SwipeRight, "camera.front_door")
	swipe(touch.SwipeRight, "camera.garage")
}

// Sideways swipes on a captioned notification view or on the camera grid leave the view as it is (#930).
func TestShowCameraCaptionedAndGridIgnoreSidewaysSwipe(t *testing.T) {
	d := noticeDisplay(t, showWide, showHigh)
	t.Cleanup(func() { home.Get().HideCamera() })

	cams := []config.Camera{
		{Entity: "camera.front_door", Name: "Front door"},
		{Entity: "camera.deck", Name: "Deck"},
	}
	if err := home.SetCameras(cams, false); err != nil {
		t.Fatal(err)
	}
	if err := home.SetCameraList(true, nil); err != nil {
		t.Fatal(err)
	}

	var stepped atomic.Int32
	oldShow := showCameraAlone
	showCameraAlone = func(string) { stepped.Add(1) }
	t.Cleanup(func() { showCameraAlone = oldShow })

	if err := notify.Get().NotifyPicture("Someone is here", "Doorbell", "camera.front_door", "", "", "", "", 60); err != nil {
		t.Fatal(err)
	}
	d.gesture(touch.Gesture{Kind: touch.SwipeLeft, X: showWide / 2, Y: showHigh / 2})
	d.gesture(touch.Gesture{Kind: touch.SwipeRight, X: showWide / 2, Y: showHigh / 2})
	time.Sleep(50 * time.Millisecond)
	if stepped.Load() != 0 {
		t.Errorf("a sideways swipe stepped off a captioned notification view (%d times)", stepped.Load())
	}
	if v, up := home.Get().Camera(); !up || v.Caption == nil || v.Entity != "camera.front_door" {
		t.Errorf("captioned view after sideways swipes: up=%v entity=%q caption=%v", up, v.Entity, v.Caption)
	}
	if !noticeUp() {
		t.Error("a sideways swipe dismissed the picture notification")
	}
	notify.Get().Dismiss()

	if err := home.Get().ShowGrid(nil, time.Minute); err != nil {
		t.Fatal(err)
	}
	d.gesture(touch.Gesture{Kind: touch.SwipeLeft, X: showWide / 2, Y: showHigh / 2})
	d.gesture(touch.Gesture{Kind: touch.SwipeRight, X: showWide / 2, Y: showHigh / 2})
	time.Sleep(50 * time.Millisecond)
	if stepped.Load() != 0 {
		t.Errorf("a sideways swipe stepped off the camera grid (%d times)", stepped.Load())
	}
	if v, up := home.Get().Camera(); !up || v.Entity != home.GridEntity || len(v.Grid) != 2 {
		t.Errorf("grid view after sideways swipes: up=%v entity=%q cells=%d", up, v.Entity, len(v.Grid))
	}
}

// A swipe up or down closes a camera view as a tap does: hiding a plain camera or grid and dismissing
// a captioned notification view (#930).
func TestShowCameraVerticalSwipeClosesView(t *testing.T) {
	d := noticeDisplay(t, showWide, showHigh)
	t.Cleanup(func() { home.Get().HideCamera() })

	cams := []config.Camera{
		{Entity: "camera.front_door", Name: "Front door"},
		{Entity: "camera.deck", Name: "Deck"},
	}
	if err := home.SetCameras(cams, false); err != nil {
		t.Fatal(err)
	}
	if err := home.SetCameraList(true, nil); err != nil {
		t.Fatal(err)
	}

	home.Get().ShowCamera("camera.front_door", time.Minute)
	d.gesture(touch.Gesture{Kind: touch.SwipeUp, X: showWide / 2, Y: showHigh / 2})
	within(t, "swipe up closing the camera view", func() bool { _, up := home.Get().Camera(); return !up })

	home.Get().ShowCamera("camera.deck", time.Minute)
	d.gesture(touch.Gesture{Kind: touch.SwipeDown, X: showWide / 2, Y: showHigh / 2})
	within(t, "swipe down closing the camera view", func() bool { _, up := home.Get().Camera(); return !up })

	if err := notify.Get().NotifyPicture("Someone is here", "Doorbell", "camera.front_door", "", "", "", "", 60); err != nil {
		t.Fatal(err)
	}
	listenForNotice()
	d.gesture(touch.Gesture{Kind: touch.SwipeDown, X: showWide / 2, Y: showHigh / 2})
	dismissedByTap(t, "swipe down dismissing a picture notification")
	within(t, "the picture notification view coming down", func() bool { _, up := home.Get().Camera(); return !up })

	if err := home.Get().ShowGrid(nil, time.Minute); err != nil {
		t.Fatal(err)
	}
	d.gesture(touch.Gesture{Kind: touch.SwipeUp, X: showWide / 2, Y: showHigh / 2})
	within(t, "swipe up closing the camera grid", func() bool { _, up := home.Get().Camera(); return !up })
}

// A vertical swipe reports one notch per stretch the finger travels; once the first notch closes the
// camera view, the remaining notches of that finger do not change the volume or open the settings
// sheet, and the next finger acts normally again (#930).
func TestShowCameraCloseSwipeSwallowsRemainingNotches(t *testing.T) {
	d := noticeDisplay(t, showWide, showHigh)
	t.Cleanup(func() { home.Get().HideCamera() })

	var volSteps atomic.Int32
	oldVol := adjustVolume
	adjustVolume = func(step int) { volSteps.Add(int32(step)) }
	t.Cleanup(func() { adjustVolume = oldVol })

	fingerDown := true
	oldDown := camFingerDown
	camFingerDown = func() bool { return fingerDown }
	t.Cleanup(func() { camFingerDown = oldDown })

	// Swipe down starting in the top edge band: must close the camera and not open Settings on the
	// next notch of the same finger.
	home.Get().ShowCamera("camera.front_door", time.Minute)
	top := touch.Gesture{Kind: touch.SwipeDown, X: showWide / 2, Y: 10}
	d.gesture(top)
	within(t, "top-edge swipe down closing the camera view", func() bool { _, up := home.Get().Camera(); return !up })
	d.gesture(top)
	if d.sheetUp() {
		t.Error("the second notch of the swipe that closed the camera opened Settings")
	}
	if volSteps.Load() != 0 {
		t.Errorf("volume changed by %d from the closing swipe", volSteps.Load())
	}

	// Swipe up in the middle of the screen: must close the camera and not change volume on the next
	// notch, then allow a new finger after the lift to adjust the volume as usual.
	d.clearCameraClose()
	home.Get().ShowCamera("camera.front_door", time.Minute)
	mid := touch.Gesture{Kind: touch.SwipeUp, X: showWide / 2, Y: showHigh / 2}
	d.gesture(mid)
	within(t, "mid-screen swipe up closing the camera view", func() bool { _, up := home.Get().Camera(); return !up })
	d.gesture(mid)
	if volSteps.Load() != 0 {
		t.Errorf("volume changed by %d from the second notch of the closing swipe", volSteps.Load())
	}

	fingerDown = false
	d.clearCameraClose()
	d.gesture(mid)
	if volSteps.Load() != 1 {
		t.Errorf("volume step after lifting the finger = %d, want 1", volSteps.Load())
	}
}

// Camera buttons, Talk, Mute, and long presses on the night light keep working alongside the new
// camera swipes (#930).
func TestShowCameraGesturesKeepButtonsTalkMuteAndNightHold(t *testing.T) {
	d := noticeDisplay(t, showWide, showHigh)
	t.Cleanup(func() { home.Get().HideCamera() })

	cams := []config.Camera{
		{Entity: "camera.gate", Name: "Gate"},
		{Entity: "camera.deck", Name: "Deck"},
	}
	if err := home.SetCameras(cams, false); err != nil {
		t.Fatal(err)
	}
	if err := home.SetCameraList(true, nil); err != nil {
		t.Fatal(err)
	}
	gate := config.CameraButton{Label: "Open gate", Service: "script.open_gate"}
	if err := home.SetCameraButtons("camera.gate", []config.CameraButton{gate}); err != nil {
		t.Fatal(err)
	}

	ran := fakeButtonRuns(t, true)
	var talked, muted atomic.Int32
	oldTalk, oldSound := toggleTalk, toggleSound
	toggleTalk = func(string) { talked.Add(1) }
	toggleSound = func() { muted.Add(1) }
	t.Cleanup(func() { toggleTalk, toggleSound = oldTalk, oldSound })

	home.Get().ShowCamera("camera.gate", time.Minute)
	v, _ := home.Get().Camera()
	redraw := func() {
		now := time.Now()
		d.r.draw(scene{
			now: now, phase: "idle", showCamera: true, camera: v,
			talkOffered: true, cameraSound: true,
			camButtons: d.camButtons.faces(v.Entity, cameraButtonsFor(v), now),
		})
	}
	redraw()
	midOf := func(b image.Rectangle) image.Point { return b.Min.Add(image.Pt(b.Dx()/2, b.Dy()/2)) }

	tapAt(d, midOf(d.r.cameraButtonsAt[0]))
	noRun(t, ran, "the first button tap")
	redraw()
	tapAt(d, midOf(d.r.cameraButtonsAt[0]))
	if got := ranOne(t, ran, "the second button tap"); got != gate {
		t.Errorf("ran %+v, want %+v", got, gate)
	}
	tapAt(d, midOf(d.r.cameraTalkAt))
	within(t, "Talk toggling", func() bool { return talked.Load() == 1 })
	tapAt(d, midOf(d.r.cameraSoundAt))
	if muted.Load() != 1 {
		t.Errorf("sound toggled %d times, want 1", muted.Load())
	}
	if cur, up := home.Get().Camera(); !up || cur.Entity != "camera.gate" {
		t.Fatalf("camera view after control taps: up=%v entity=%q", up, cur.Entity)
	}

	// On the night light, a sideways swipe steps between cameras without lifting the night light,
	// a long press still lifts the night light, and a vertical swipe closes the view.
	atNight(t)
	t.Cleanup(func() { _ = config.Set().Screen().NightOverride("", 0) })
	if err := config.Set().Screen().AtNight(true, true); err != nil {
		t.Fatal(err)
	}
	d.nightGlow = true

	d.gesture(touch.Gesture{Kind: touch.SwipeLeft, X: showWide / 2, Y: showHigh / 2})
	within(t, "stepping on the night light", func() bool {
		cur, up := home.Get().Camera()
		return up && cur.Entity == "camera.deck"
	})
	d.mu.Lock()
	stillGlowing := d.nightGlow
	d.mu.Unlock()
	if !stillGlowing {
		t.Error("a sideways camera swipe lifted the night light")
	}

	d.gesture(touch.Gesture{Kind: touch.Hold, X: showWide / 2, Y: showHigh / 2})
	d.mu.Lock()
	lifted := !d.nightGlow
	d.mu.Unlock()
	if !lifted {
		t.Error("a long press on the camera view did not lift the night light")
	}
	if cur, up := home.Get().Camera(); !up || cur.Entity != "camera.deck" {
		t.Errorf("the long press closed or changed the camera view: up=%v entity=%q", up, cur.Entity)
	}

	d.gesture(touch.Gesture{Kind: touch.SwipeDown, X: showWide / 2, Y: showHigh / 2})
	within(t, "swipe down closing the camera view after lifting the night light", func() bool {
		_, up := home.Get().Camera()
		return !up
	})
}
