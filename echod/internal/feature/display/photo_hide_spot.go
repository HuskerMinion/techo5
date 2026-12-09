//go:build spot

package display

import (
	"image"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// photoHideIdle is how long the hide-photo sheet stays up without a tap before closing on its own.
const photoHideIdle = 15 * time.Second

// photoHideView is the small sheet opened by a long press on a slideshow photo on the Spot.
// When opened over Background mode, fromBg adds a Menu button so the ring menu stays reachable.
type photoHideView struct {
	photoID  string
	folderID string
	fromBg   bool
	opened   time.Time
}

// Package variables so Spot display tests can verify hide actions without running the slideshow loop.
var (
	// holdSlideshow keeps the photo behind an open hide sheet from moving on under it.
	holdSlideshow       = func(d time.Duration) { home.Get().HoldSlideshow(d) }
	slideshowHideTarget = func(x, y, w, h int) (photoID, folderID string, ok bool) {
		return home.Get().CurrentSlideshowTarget(x, y, w, h)
	}
	hideSlideshowPhoto = func(id string) {
		go home.Get().HideSlideshowPhoto(id)
	}
	hideSlideshowFolder = func(id string) {
		go home.Get().HideSlideshowFolder(id)
	}
)

// photoHideSceneSpot returns the hide sheet for the current frame, clearing it once it times out
// or another face takes over.
func (d *Display) photoHideSceneSpot(now time.Time, keep bool) *photoHideView {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.photoHide == nil {
		return nil
	}
	if !keep || now.Sub(d.photoHide.opened) > photoHideIdle {
		d.photoHide = nil
		return nil
	}
	v := *d.photoHide
	return &v
}

// openPhotoHideSpot opens the hide sheet when a long press lands on a real slideshow photo
// (screensaver or background). Returns false when no photo is showing so the ring menu opens as usual.
func (d *Display) openPhotoHideSpot(x, y int) bool {
	d.mu.Lock()
	saver := d.saverUp
	bg := d.bgPhotoUp
	idle := pageIdle(d.view.Phase)
	already := d.photoHide != nil
	d.mu.Unlock()
	if already || !idle || (!saver && !bg) || d.answerUp(time.Now()) {
		return false
	}
	photoID, folderID, ok := slideshowHideTarget(x, y, side, side)
	if !ok || photoID == "" {
		return false
	}
	d.mu.Lock()
	holdSlideshow(photoHideIdle + time.Second)
	d.photoHide = &photoHideView{
		photoID:  photoID,
		folderID: folderID,
		fromBg:   !saver && bg,
		opened:   time.Now(),
	}
	d.mu.Unlock()
	d.wake()
	return true
}

// closePhotoHideSpot closes the hide sheet if open.
func (d *Display) closePhotoHideSpot() {
	d.mu.Lock()
	d.photoHide = nil
	d.mu.Unlock()
	d.wake()
}

// photoHideGestureSpot takes every gesture while the Spot's hide sheet is open.
func (d *Display) photoHideGestureSpot(g touch.Gesture) bool {
	d.mu.Lock()
	v := d.photoHide
	d.mu.Unlock()
	if v == nil {
		return false
	}
	if g.Kind != touch.Tap {
		return true
	}
	pt := image.Pt(g.X, g.Y)
	photoBtn, folderBtn, menuBtn, cancelBtn := photoHideButtonsSpot(v.folderID != "", v.fromBg)
	switch {
	case pt.In(photoBtn):
		d.closePhotoHideSpot()
		hideSlideshowPhoto(v.photoID)
	case v.folderID != "" && pt.In(folderBtn):
		d.closePhotoHideSpot()
		hideSlideshowFolder(v.folderID)
	case v.fromBg && pt.In(menuBtn):
		d.mu.Lock()
		d.photoHide = nil
		d.openMenu(modeMain, itemTalk)
		d.mu.Unlock()
		d.wake()
	case pt.In(cancelBtn):
		d.closePhotoHideSpot()
	default:
		d.closePhotoHideSpot()
	}
	return true
}

// photoHideButtonsSpot stacks the hide sheet's buttons centered inside the round face.
func photoHideButtonsSpot(hasFolder, showMenu bool) (photo, folder, menu, cancel image.Rectangle) {
	n := 2
	if hasFolder {
		n++
	}
	if showMenu {
		n++
	}
	btnW, btnH, gap := 300, 54, 14
	if n >= 4 {
		btnW, btnH, gap = 284, 48, 12
	}
	totalH := n*btnH + (n-1)*gap
	x0 := center - btnW/2
	x1 := x0 + btnW
	y := center - totalH/2

	photo = image.Rect(x0, y, x1, y+btnH)
	y += btnH + gap
	if hasFolder {
		folder = image.Rect(x0, y, x1, y+btnH)
		y += btnH + gap
	}
	if showMenu {
		menu = image.Rect(x0, y, x1, y+btnH)
		y += btnH + gap
	}
	cancel = image.Rect(x0, y, x1, y+btnH)
	return photo, folder, menu, cancel
}

// photoHideFace draws the hide sheet dimmed over the round face.
func (r *roundRenderer) photoHideFace(v *photoHideView) {
	if v == nil {
		return
	}
	r.dim(175)
	photoBtn, folderBtn, menuBtn, cancelBtn := photoHideButtonsSpot(v.folderID != "", v.fromBg)
	fc := r.faces().button
	maxW := photoBtn.Dx() - 28
	r.labelButton(photoBtn, clip(fc, r, tr("ui_hide_this_photo"), maxW), btnDanger)
	if v.folderID != "" {
		r.labelButton(folderBtn, clip(fc, r, tr("ui_hide_this_folder"), maxW), btnDanger)
	}
	if v.fromBg {
		r.labelButton(menuBtn, clip(fc, r, tr("ui_menu"), maxW), btnSecondary)
	}
	r.labelButton(cancelBtn, clip(fc, r, tr("cancel"), maxW), btnSecondary)
}
