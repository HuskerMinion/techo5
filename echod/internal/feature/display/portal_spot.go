//go:build spot

package display

import (
	"fmt"
	"image"
	"image/draw"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The sign-in pages of a hotel's or guest network on the Spot (feature/portal): the Show's pages
// (portal_page.go) fitted to the round screen. The notice comes up once for each finding, over the
// clock; Not now puts it away, and while the network still wants a sign-in a tap on the clock brings it
// back. Where the Spot can open the hotspot the notice offers it, and the press here is the only way it
// is ever started. The hotspot's face is its code at the top, the network's name and the password under
// it in letters large enough to type from, Cancel, and how long it stays. Answers are one above the
// other, as on the setup page's face (setupask_spot.go), at the same heights.

const (
	// portalCodeTop and portalCodeSide are the code's square, centered at the top where the circle is
	// still wide enough for it.
	portalCodeTop  = 44
	portalCodeSide = 176
	// portalCancelY is Cancel's middle on the hotspot's face, under the password.
	portalCancelY = 372
)

// portalSceneSpot fills in the page that is up, and tells the tap's latch which one is drawn: only when
// it is really on top (a call, a ring, the PIN pad and a browser's question are over it).
func (d *Display) portalSceneSpot(s *roundScene, now time.Time) {
	s.portal = d.portalViewAt(now)
	drawn := uint64(0)
	if s.portal != nil && s.call.Phase == phone.Idle && !s.ringing.any() && !s.pin.open && !s.setupAsking {
		drawn = s.portal.key()
	}
	d.portalAsk.drawn(drawn, now)
}

// portalFaceSpot draws the page that is up.
func (r *roundRenderer) portalFaceSpot(s roundScene) {
	v := s.portal
	switch v.page {
	case portalNotice:
		y := r.portalWordsSpot(tr("portal_title"), tr("portal_wants_sign_in"), 118)
		if v.capable {
			r.portalPillSpot(askNoY, tr("not_now"), btnSecondary)
			r.portalPillSpot(askYesY, tr("portal_sign_in_phone"), btnPrimary)
			return
		}
		r.portalNoteSpot(fmt.Sprintf(tr("portal_no_hotspot"), portalMAC(v.mac)), y+8, askYesY-36)
		r.portalPillSpot(askYesY, tr("ok"), btnPrimary)
	case portalStarting:
		r.portalWordsSpot(tr("portal_sign_in_phone"), tr("portal_starting"), 170)
		r.portalPillSpot(askYesY, tr("cancel"), btnSecondary)
	case portalRunning:
		r.portalHotspotSpot(v)
	case portalOnline:
		r.portalWordsSpot(tr("portal_online"), tr("portal_online_note"), 150)
		r.portalPillSpot(askYesY, tr("ok"), btnPrimary)
	case portalFailed:
		y := r.portalWordsSpot(tr("portal_failed"), tr("portal_wants_sign_in"), 118)
		r.portalNoteSpot(fmt.Sprintf(tr("portal_no_hotspot"), portalMAC(v.mac)), y+8, askYesY-36)
		r.portalPillSpot(askYesY, tr("ok"), btnPrimary)
	}
}

// portalWordsSpot is a page's title and what it says under it, centered from baseline top and kept
// inside the circle; it returns the baseline after the last line.
func (r *roundRenderer) portalWordsSpot(title, say string, top int) int {
	y := top
	for _, l := range r.wrapClip(r.title, title, chordAt(y), 2) {
		r.centered(r.title, l, y, colText)
		y += 40
	}
	y += 8
	for _, l := range r.wrapClip(r.small, say, chordAt(y), 3) {
		r.centered(r.small, l, y, colDim)
		y += 30
	}
	return y
}

// portalNoteSpot is a note in the smaller face from baseline top, as many lines as fit above bottom.
func (r *roundRenderer) portalNoteSpot(note string, top, bottom int) {
	y := top
	lines := r.wrapLines(r.small, note, chordAt(y))
	for i, l := range lines {
		if y+30 > bottom && i < len(lines)-1 {
			// The last line that fits carries the rest, cut, rather than the words running into the answer.
			l = r.fit(r.small, l+" "+lines[i+1], chordAt(y))
			r.centered(r.small, l, y, colDim)
			return
		}
		r.centered(r.small, r.fit(r.small, l, chordAt(y)), y, colDim)
		y += 30
	}
}

// portalPillSpot is an answer centered at height cy, its words in the smaller face when they would not
// fit the button's own between the circle's edges there.
func (r *roundRenderer) portalPillSpot(cy int, label string, style buttonStyle) {
	fc := r.faces()
	room := chordAt(cy) + 40
	face := fc.button
	if r.paint.width(face, label)+44 > room {
		face = r.small
	}
	w := min(r.paint.width(face, label)+44, room)
	b := image.Rect(center-w/2, cy-20, center+w/2, cy+20)
	fg := r.buttonFace(b, 20, style)
	label = r.fit(face, label, w-24)
	r.text(face, label, center-r.paint.width(face, label)/2, cy+8, fg)
}

// portalHotspotSpot is the running hotspot: the code that joins it, its name and password, Cancel, and
// how long it stays and how many phones joined.
func (r *roundRenderer) portalHotspotSpot(v *portalView) {
	box := image.Rect(center-portalCodeSide/2, portalCodeTop, center+portalCodeSide/2, portalCodeTop+portalCodeSide)
	r.qrCode(v.code, box)
	r.addSecretSpot(box)

	y := box.Max.Y + 36
	r.centered(r.small, r.fit(r.small, v.name, chordAt(y)), y, colText)
	y += 46
	pw := r.fit(r.title, v.password, chordAt(y))
	r.centered(r.title, pw, y, colTimer)
	m := r.title.Metrics()
	w := r.paint.width(r.title, pw)
	r.addSecretSpot(image.Rect(center-w/2-4, y-m.Ascent.Ceil()-4, center+w/2+4, y+m.Descent.Ceil()+4))

	r.portalPillSpot(portalCancelY, tr("cancel"), btnSecondary)

	left := int(v.left.Round(time.Second).Seconds())
	foot := fmt.Sprintf(tr("portal_stops_in"), fmt.Sprintf("%d:%02d", left/60, left%60))
	if v.phones > 0 {
		foot += "  ·  " + fmt.Sprintf(tr("portal_phones"), v.phones)
	}
	fy := portalCancelY + 50
	r.centered(r.tiny, r.fit(r.tiny, foot, chordAt(fy)), fy, colDim)
}

// portalTapSpot is what a tap at height y answers on page p: start (the notice's Sign in), put away
// (Not now, OK on a notice without the hotspot), cancel, or dismiss; nothing when it is on no answer.
func portalTapSpot(p portalPage, capable bool, y int) (start, put, cancel, dismiss bool) {
	on := func(cy int) bool { return y >= cy-askReach && y <= cy+askReach }
	switch p {
	case portalNotice:
		switch {
		case capable && on(askYesY):
			return true, true, false, false
		case capable && on(askNoY), !capable && on(askYesY):
			return false, true, false, false
		}
	case portalStarting:
		if on(askYesY) {
			return false, true, true, false
		}
	case portalRunning:
		if on(portalCancelY) {
			return false, true, true, false
		}
	case portalOnline, portalFailed:
		if on(askYesY) {
			return false, false, false, true
		}
	}
	return false, false, false, false
}

// portalGestureSpot is a finger on the sign-in page, which takes every finger while it is up. It
// reports whether the page was up.
func (d *Display) portalGestureSpot(g touch.Gesture) bool {
	v := d.portalViewAt(time.Now())
	if v == nil {
		return false
	}
	if g.Kind != touch.Tap {
		return true
	}
	key, settled := d.portalAsk.answerable(time.Now())
	if !settled || key != v.key() {
		return true
	}
	start, put, cancel, dismiss := portalTapSpot(v.page, v.capable, g.Y)
	if put {
		noticePut.Store(v.episode)
	}
	switch {
	case start:
		// The press on the screen that starts the hotspot: the only place it is started from.
		portal.Get().StartFromScreen()
	case cancel:
		portal.Get().Cancel()
	case dismiss:
		portal.Get().Dismiss()
	}
	d.wake()
	return true
}

// portalNoticeAgain brings the notice back on a tap of the clock while the network still wants a
// sign-in and the notice was put away: the Spot's way to the pill the Show's header has. It reports
// whether it did. A voice turn is no loss there: the network lets nothing through to Home Assistant
// until somebody signs in.
func portalNoticeAgain() bool {
	st := portalState()
	if !st.Detected || st.Hotspot.Phase != portal.Off || noticePut.Load() != st.Episode {
		return false
	}
	noticePut.Store(0)
	return true
}

// addSecretSpot marks where the frame shows the hotspot's password or its code (hideSecretsSpot).
func (r *roundRenderer) addSecretSpot(b image.Rectangle) {
	r.zmu.Lock()
	r.secrets = append(r.secrets, b)
	r.zmu.Unlock()
}

// hideSecretsSpot covers the hotspot's password and its code in img, a copy of the last frame drawn,
// before it leaves the device: a screenshot is never a way to the password, which is only for whoever
// stands at the screen.
func (r *roundRenderer) hideSecretsSpot(img *image.RGBA) {
	if img == nil {
		return
	}
	r.zmu.Lock()
	defer r.zmu.Unlock()
	for _, b := range r.secrets {
		draw.Draw(img, b.Intersect(img.Rect), image.NewUniform(colBackground), image.Point{}, draw.Src)
	}
}
