//go:build !dot && !spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

func TestPhotoHoldableAndHoldsWanted(t *testing.T) {
	pic := image.NewRGBA(image.Rect(0, 0, 10, 10))
	if !photoHoldable(&scene{slideshowScreensaver: pic}, true) {
		t.Error("screensaver photo should allow holds")
	}
	if !photoHoldable(&scene{slideshow: pic}, true) {
		t.Error("background photo should allow holds")
	}
	if photoHoldable(&scene{}, true) {
		t.Error("plain clock with no photo should not be photoHoldable")
	}
	for name, s := range map[string]scene{
		"night clock":       {slideshow: pic, redClock: true},
		"sunrise":           {slideshow: pic, sunrise: 0.4},
		"drawer open":       {slideshow: pic, showDrawer: true},
		"notification":      {slideshow: pic, showNotification: true},
		"hide sheet open":   {slideshow: pic, photoHide: &photoHideView{photoID: "p1"}},
		"non-boring screen": {slideshow: pic},
	} {
		boring := name != "non-boring screen"
		if photoHoldable(&s, boring) {
			t.Errorf("%s should not be photoHoldable", name)
		}
	}

	d := &Display{on: true}
	wanted := func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.holdsWanted()
	}
	if wanted() {
		t.Fatal("holdsWanted true before photoHoldScene(true)")
	}
	d.photoHoldScene(true)
	if !wanted() {
		t.Error("holdsWanted false while slideshow photo is up")
	}
	d.photoHoldScene(false)
	if wanted() {
		t.Error("holdsWanted still true after photoHoldScene(false)")
	}
}

func TestPhotoHideSheetOpenAndActions(t *testing.T) {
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

	d := &Display{
		on:   true,
		r:    newRenderer(image.NewRGBA(image.Rect(0, 0, drawnFor, 480))),
		poke: make(chan struct{}, 1),
	}
	d.view.Phase = "idle"
	d.photoHoldScene(true)

	if !d.openPhotoHide(400, 200) {
		t.Fatal("openPhotoHide returned false")
	}
	if d.photoHide == nil {
		t.Fatal("photoHide sheet did not open")
	}

	// Release from the opening hold must leave the sheet open.
	if !d.photoHideGesture(touch.Gesture{Kind: touch.Release, X: 400, Y: 200}) {
		t.Error("photoHideGesture did not swallow Release")
	}
	if d.photoHide == nil {
		t.Fatal("Release closed the hide sheet")
	}

	// Tapping "Hide this photo" calls hideSlideshowPhoto and closes the sheet.
	_, photoBtn, folderBtn, cancelBtn := d.r.photoHideButtons(true)
	mid := func(rc image.Rectangle) image.Point { return image.Pt((rc.Min.X+rc.Max.X)/2, (rc.Min.Y+rc.Max.Y)/2) }

	p := mid(photoBtn)
	d.photoHideGesture(touch.Gesture{Kind: touch.Tap, X: p.X, Y: p.Y})
	if d.photoHide != nil {
		t.Error("sheet still open after tapping Hide this photo")
	}
	if hidPhoto != "media-source://media_source/photos/Trips/p1.jpg" {
		t.Errorf("hidPhoto = %q", hidPhoto)
	}

	// Re-open and tap "Hide this folder".
	d.photoHoldScene(true)
	if !d.openPhotoHide(400, 200) {
		t.Fatal("second openPhotoHide failed")
	}
	p = mid(folderBtn)
	d.photoHideGesture(touch.Gesture{Kind: touch.Tap, X: p.X, Y: p.Y})
	if hidFolder != "media-source://media_source/photos/Trips" {
		t.Errorf("hidFolder = %q", hidFolder)
	}

	// Re-open and tap "Cancel".
	hidPhoto, hidFolder = "", ""
	d.photoHoldScene(true)
	if !d.openPhotoHide(400, 200) {
		t.Fatal("third openPhotoHide failed")
	}
	p = mid(cancelBtn)
	d.photoHideGesture(touch.Gesture{Kind: touch.Tap, X: p.X, Y: p.Y})
	if d.photoHide != nil || hidPhoto != "" || hidFolder != "" {
		t.Errorf("Cancel left sheet=%v photo=%q folder=%q", d.photoHide, hidPhoto, hidFolder)
	}

	// Sheet auto-closes after photoHideIdle.
	d.photoHoldScene(true)
	d.openPhotoHide(400, 200)
	if v := d.photoHideScene(time.Now().Add(photoHideIdle+time.Second), true); v != nil {
		t.Error("hide sheet did not time out after photoHideIdle")
	}
}
