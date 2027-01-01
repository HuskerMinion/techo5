//go:build spot

package display

import (
	"image"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

func TestPhotoHideSpotScreensaverAndBackground(t *testing.T) {
	oldTarget := slideshowHideTarget
	oldHidePhoto := hideSlideshowPhoto
	oldHideFolder := hideSlideshowFolder
	var hidPhoto, hidFolder string
	slideshowHideTarget = func(x, y, w, h int) (string, string, bool) {
		return "media-source://media_source/photos/Trips/p1.jpg", "media-source://media_source/photos/Trips", true
	}
	hideSlideshowPhoto = func(id string) { hidPhoto = id }
	hideSlideshowFolder = func(id string) { hidFolder = id }
	t.Cleanup(func() {
		slideshowHideTarget = oldTarget
		hideSlideshowPhoto = oldHidePhoto
		hideSlideshowFolder = oldHideFolder
	})

	mid := func(rc image.Rectangle) image.Point { return image.Pt((rc.Min.X+rc.Max.X)/2, (rc.Min.Y+rc.Max.Y)/2) }

	// Screensaver photo: opens 3-button sheet (no Menu button).
	d := &Display{on: true, saverUp: true, poke: make(chan struct{}, 1)}
	d.view.Phase = "idle"
	if !d.openPhotoHideSpot(center, center) {
		t.Fatal("openPhotoHideSpot failed on screensaver")
	}
	if d.photoHide == nil || d.photoHide.fromBg {
		t.Fatalf("unexpected screensaver photoHide = %+v", d.photoHide)
	}
	photoBtn, _, _, _ := photoHideButtonsSpot(true, false)
	p := mid(photoBtn)
	d.photoHideGestureSpot(touch.Gesture{Kind: touch.Tap, X: p.X, Y: p.Y})
	if hidPhoto != "media-source://media_source/photos/Trips/p1.jpg" || d.photoHide != nil {
		t.Errorf("after Hide photo: hid=%q open=%v", hidPhoto, d.photoHide != nil)
	}

	// Background photo: opens 4-button sheet with Menu button that opens the ring menu.
	d.saverUp, d.bgPhotoUp = false, true
	if !d.openPhotoHideSpot(center, center) {
		t.Fatal("openPhotoHideSpot failed on background photo")
	}
	if d.photoHide == nil || !d.photoHide.fromBg {
		t.Fatalf("expected fromBg=true, got %+v", d.photoHide)
	}
	_, folderBtn, menuBtn, cancelBtn := photoHideButtonsSpot(true, true)
	p = mid(menuBtn)
	d.photoHideGestureSpot(touch.Gesture{Kind: touch.Tap, X: p.X, Y: p.Y})
	if d.photoHide != nil || !d.menuOpen {
		t.Errorf("tapping Menu on background sheet: photoHide=%v menuOpen=%v", d.photoHide != nil, d.menuOpen)
	}

	// Hide folder and Cancel on background sheet.
	d.menuOpen = false
	d.openPhotoHideSpot(center, center)
	p = mid(folderBtn)
	d.photoHideGestureSpot(touch.Gesture{Kind: touch.Tap, X: p.X, Y: p.Y})
	if hidFolder != "media-source://media_source/photos/Trips" {
		t.Errorf("hidFolder = %q", hidFolder)
	}
	d.openPhotoHideSpot(center, center)
	p = mid(cancelBtn)
	d.photoHideGestureSpot(touch.Gesture{Kind: touch.Tap, X: p.X, Y: p.Y})
	if d.photoHide != nil {
		t.Error("Cancel did not close Spot hide sheet")
	}
}
