//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/draw"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// photoHideIdle is how long the hide-photo sheet stays up without a tap before closing on its own.
const photoHideIdle = 15 * time.Second

// photoHideView is the small sheet opened by a long press on a slideshow photo.
type photoHideView struct {
	photoID  string
	folderID string
	opened   time.Time
}

// Package variables so display tests can verify hide actions without running the full slideshow loop.
var (
	slideshowHideTarget = func(x, y, w, h int) (photoID, folderID string, ok bool) {
		return home.Get().CurrentSlideshowTarget(x, y, w, h)
	}
	// holdSlideshow keeps the photo behind an open hide sheet from moving on under it.
	holdSlideshow      = func(d time.Duration) { home.Get().HoldSlideshow(d) }
	hideSlideshowPhoto = func(id string) {
		go home.Get().HideSlideshowPhoto(id)
	}
	hideSlideshowFolder = func(id string) {
		go home.Get().HideSlideshowFolder(id)
	}
)

// photoHoldable is whether a frame is showing a slideshow photo (screensaver or background) with
// nothing over it that takes a tap of its own, so a long press can open the hide sheet.
func photoHoldable(s *scene, boring bool) bool {
	return boring && (s.slideshowScreensaver != nil || s.slideshow != nil) &&
		s.sunrise == 0 && !s.redClock && s.addonFace == nil && s.photoHide == nil &&
		!s.showDrawer && !s.setupAsking && !s.pin.open &&
		!s.showNotification && !s.showReminder && s.popup == nil && !s.showAnnouncement
}

// photoHoldScene asks the touchscreen to report holds while a real slideshow photo is up.
func (d *Display) photoHoldScene(want bool) {
	d.mu.Lock()
	changed := want != d.photoHolds
	d.photoHolds = want
	d.mu.Unlock()
	if changed {
		d.applyHolds()
	}
}

// photoHideScene returns the hide sheet for the current frame, clearing it once it times out or
// another page takes the screen.
func (d *Display) photoHideScene(now time.Time, keep bool) *photoHideView {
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

// openPhotoHide opens the hide sheet for the photo at (x, y) when a slideshow photo is taking holds.
func (d *Display) openPhotoHide(x, y int) bool {
	d.mu.Lock()
	ok := d.photoHolds && d.photoHide == nil && pageIdle(d.view.Phase)
	r := d.r
	d.mu.Unlock()
	if !ok {
		return false
	}
	w, h := drawnFor, 480
	if r != nil {
		w, h = r.w, r.h
	}
	photoID, folderID, found := slideshowHideTarget(x, y, w, h)
	if !found || photoID == "" {
		return false
	}
	d.mu.Lock()
	holdSlideshow(photoHideIdle + time.Second)
	d.photoHide = &photoHideView{photoID: photoID, folderID: folderID, opened: time.Now()}
	d.photoHolds = false
	d.mu.Unlock()
	d.applyHolds()
	d.wake()
	return true
}

// closePhotoHide closes the hide sheet if it is open.
func (d *Display) closePhotoHide() {
	d.mu.Lock()
	d.photoHide = nil
	d.mu.Unlock()
	d.wake()
}

// photoHideGesture takes every gesture while the hide sheet is open. Tapping a button acts on it;
// tapping Cancel or outside the sheet closes it; the release from the opening hold is ignored.
func (d *Display) photoHideGesture(g touch.Gesture) bool {
	d.mu.Lock()
	v := d.photoHide
	r := d.r
	d.mu.Unlock()
	if v == nil {
		return false
	}
	if g.Kind != touch.Tap {
		return true
	}
	if r == nil {
		d.closePhotoHide()
		return true
	}
	pt := image.Pt(g.X, g.Y)
	_, photoBtn, folderBtn, cancelBtn := r.photoHideButtons(v.folderID != "")
	switch {
	case pt.In(photoBtn):
		d.closePhotoHide()
		hideSlideshowPhoto(v.photoID)
	case v.folderID != "" && pt.In(folderBtn):
		d.closePhotoHide()
		hideSlideshowFolder(v.folderID)
	case pt.In(cancelBtn):
		d.closePhotoHide()
	default:
		d.closePhotoHide()
	}
	return true
}

// photoHideButtons lays out the centered hide sheet and its action buttons.
func (r *renderer) photoHideButtons(hasFolder bool) (card, photo, folder, cancel image.Rectangle) {
	pad := r.s(22)
	btnH := r.s(64)
	gap := r.s(14)
	n := 2
	if hasFolder {
		n = 3
	}
	cardW := min(r.s(420), r.w-2*r.margin)
	cardH := 2*pad + n*btnH + (n-1)*gap
	x0 := (r.w - cardW) / 2
	y0 := (r.h - cardH) / 2
	card = image.Rect(x0, y0, x0+cardW, y0+cardH)

	bx0, bx1 := card.Min.X+pad, card.Max.X-pad
	y := card.Min.Y + pad
	photo = image.Rect(bx0, y, bx1, y+btnH)
	y += btnH + gap
	if hasFolder {
		folder = image.Rect(bx0, y, bx1, y+btnH)
		y += btnH + gap
	}
	cancel = image.Rect(bx0, y, bx1, y+btnH)
	return card, photo, folder, cancel
}

// photoHideSheet draws the small centered sheet over the dimmed slideshow photo.
func (r *renderer) photoHideSheet(v *photoHideView) {
	if v == nil {
		return
	}
	draw.Draw(r.dst, r.dst.Rect, image.NewUniform(color.RGBA{A: 150}), image.Point{}, draw.Over)
	card, photoBtn, folderBtn, cancelBtn := r.photoHideButtons(v.folderID != "")
	rad := r.cardRad()
	r.roundShadow(card, rad, r.sf(16), r.s(6), shadowAlpha())
	r.roundFill(card, rad, surface(3), surface(2))
	r.roundStroke(card, rad, r.sk(), ember)
	fc := r.faces().button
	maxW := photoBtn.Dx() - r.s(32)
	r.labelButton(photoBtn, r.clipTo(fc, tr("ui_hide_this_photo"), maxW), btnDanger)
	if v.folderID != "" {
		r.labelButton(folderBtn, r.clipTo(fc, tr("ui_hide_this_folder"), maxW), btnDanger)
	}
	r.labelButton(cancelBtn, r.clipTo(fc, tr("cancel"), maxW), btnSecondary)
}
