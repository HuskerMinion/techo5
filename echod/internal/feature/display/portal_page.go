//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/draw"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The sign-in page of a hotel's or guest network (feature/portal): a notice when the network the device
// is on wants a sign-in on a web page, and the hotspot a phone signs in through.
//
// The notice comes up once for each finding, over whatever is on the screen, and Not now puts it away;
// the header's pill says the same for as long as it holds, and a tap on the pill brings the notice back.
// Where the device can open the hotspot the notice offers it, and the press here is the only way it is
// ever started. Where it cannot, the notice says what else to do: register the device's Wi-Fi address
// with the network, or use a travel router.
//
// The hotspot's page has the code that joins it on the left, and its name and password beside it, in
// letters large enough to type from. Nothing else shows the password: not Home Assistant, not the logs.

// portalPage is which of the pages is up.
type portalPage int

const (
	portalNotice portalPage = iota + 1
	portalStarting
	portalRunning
	portalOnline
	portalFailed
)

// portalView is the page as one frame draws it.
type portalView struct {
	page     portalPage
	episode  uint64
	capable  bool
	mac      string
	name     string
	password string
	code     string
	left     time.Duration
	phones   int
}

// key is the page for the tap's latch: a new page, or the notice for a new finding, has to settle
// before a tap answers it.
func (v portalView) key() uint64 { return v.episode<<3 | uint64(v.page) }

// noticePut is the finding whose notice was put away (Not now, or the hotspot started).
var noticePut atomic.Uint64

// signInUp is whether a hotspot's page is up (starting, running, online or failed): while it is, the
// screen stays lit and out from under the night light, the dimming and the screensaver (asksAtDevice),
// as a browser asking to be let in keeps it. Somebody pressed Sign in at the screen and is reading the
// password from it. The notice alone is not: one found at night (a hotel's sign-in running out at 2 AM)
// keeps to the night's rules, under the red clock or dim, and does not light the room.
func signInUp() bool { return portalState().Hotspot.Phase != portal.Off }

// portalState is the portal's state; a variable for the tests.
var portalState = func() portal.State { return portal.Get().State() }

// portalViewAt is the page for the frame at now, or nil when none is up.
func (d *Display) portalViewAt(now time.Time) *portalView {
	st := portalState()
	v := portalView{episode: st.Episode, capable: st.Capable, mac: st.MAC}
	switch st.Hotspot.Phase {
	case portal.Starting:
		v.page = portalStarting
	case portal.Running:
		v.page = portalRunning
		v.name, v.password, v.code, v.phones = st.Hotspot.Name, st.Hotspot.Password, st.Hotspot.Code, st.Hotspot.Phones
		v.left = max(st.Hotspot.Until.Sub(now), 0)
	case portal.Online:
		v.page = portalOnline
	case portal.Failed:
		v.page = portalFailed
	default:
		if !st.Detected || st.Episode == noticePut.Load() {
			return nil
		}
		v.page = portalNotice
	}
	return &v
}

// portalLatch tells the tap's latch which page is drawn, once the frame's scene is whole: only when it
// is really on top, as the cast's question does (castLatch).
func (d *Display) portalLatch(s *scene, now time.Time) {
	drawn := uint64(0)
	if s.portal != nil && !s.callPageUp() && !s.ring.any() && !s.pin.open && !s.setupAsking && !s.showVideoAsk {
		drawn = s.portal.key()
	}
	d.portalAsk.drawn(drawn, now)
}

// portalGesture is a finger on the sign-in page, which takes every finger while it is up. It reports
// whether the page was up.
func (d *Display) portalGesture(g touch.Gesture) bool {
	v := d.portalViewAt(time.Now())
	if v == nil {
		return false
	}
	if g.Kind != touch.Tap || d.r == nil {
		return true
	}
	key, settled := d.portalAsk.answerable(time.Now())
	if !settled || key != v.key() {
		return true
	}
	put := func() { noticePut.Store(v.episode) }
	switch v.page {
	case portalNotice:
		if !d.r.actionDecided(g.Y) {
			return true
		}
		put()
		if v.capable && g.X >= d.r.w/2 {
			// The press on the screen that starts the hotspot: the only place it is started from.
			portal.Get().StartFromScreen()
		}
	case portalStarting, portalRunning:
		if image.Pt(g.X, g.Y).In(d.r.portalCancelRect()) {
			put()
			portal.Get().Cancel()
		}
	case portalOnline, portalFailed:
		if d.r.actionDecided(g.Y) {
			portal.Get().Dismiss()
		}
	}
	d.wake()
	return true
}

// portalPillGesture brings the notice back when the header's pill saying the network wants a sign-in
// is tapped. It reports whether it was.
func (d *Display) portalPillGesture(g touch.Gesture) bool {
	if g.Kind != touch.Tap || d.r == nil {
		return false
	}
	// Not an empty one grown by the margin: that is a box at the top left corner.
	pill := d.r.portalPillAt()
	if pill.Empty() || !image.Pt(g.X, g.Y).In(pill.Inset(-d.r.s(8))) {
		return false
	}
	noticePut.Store(0)
	d.wake()
	return true
}

// setPortalPill is where the header's pill was drawn saying the network wants a sign-in; empty when it
// was not.
func (r *renderer) setPortalPill(b image.Rectangle) {
	r.portalPillMu.Lock()
	r.portalPill = b
	r.portalPillMu.Unlock()
}

func (r *renderer) portalPillAt() image.Rectangle {
	r.portalPillMu.Lock()
	defer r.portalPillMu.Unlock()
	return r.portalPill
}

// portalCancelRect is Cancel on the hotspot's pages, at the foot on the right.
func (r *renderer) portalCancelRect() image.Rectangle {
	w, h, bottom := r.s(180), r.s(64), r.h-r.s(22)
	return image.Rect(r.w-r.margin-w, bottom-h, r.w-r.margin, bottom)
}

// portalPage draws the page that is up.
func (r *renderer) portalPage(s scene) {
	v := s.portal
	switch v.page {
	case portalNotice:
		r.portalWords(tr("portal_title"), tr("portal_wants_sign_in"), r.portalAdvice(v))
		if v.capable {
			no, yes := r.actionHalves()
			r.portalAnswer(no, tr("not_now"), btnSecondary)
			r.portalAnswer(yes, tr("portal_sign_in_phone"), btnPrimary)
		} else {
			_, ok := r.actionHalves()
			r.portalAnswer(ok, tr("ok"), btnPrimary)
		}
	case portalStarting:
		r.portalWords(tr("portal_sign_in_phone"), tr("portal_starting"), "")
		r.labelButton(r.portalCancelRect(), tr("cancel"), btnSecondary)
	case portalRunning:
		r.portalHotspot(v)
	case portalOnline:
		r.portalWords(tr("portal_online"), tr("portal_online_note"), "")
		_, ok := r.actionHalves()
		r.portalAnswer(ok, tr("ok"), btnPrimary)
	case portalFailed:
		r.portalWords(tr("portal_failed"), tr("portal_wants_sign_in"), fmt.Sprintf(tr("portal_no_hotspot"), portalMAC(v.mac)))
		_, ok := r.actionHalves()
		r.portalAnswer(ok, tr("ok"), btnPrimary)
	}
}

// portalAdvice is the notice's last lines: what the hotspot does, or what else to do without one.
func (r *renderer) portalAdvice(v *portalView) string {
	if v.capable {
		return tr("portal_how")
	}
	return fmt.Sprintf(tr("portal_no_hotspot"), portalMAC(v.mac))
}

func portalMAC(mac string) string {
	if mac == "" {
		return "?"
	}
	return mac
}

// portalWords is a page's title, what it says, and a note under it in dim, down from the top and clear
// of the answers at the foot.
func (r *renderer) portalWords(title, say, note string) {
	room := r.w - 2*r.margin
	y := r.s(84)
	for _, l := range r.wrapLines(r.title, title, room) {
		r.text(r.title, l, r.margin, y, amber)
		y += r.s(56)
	}
	y += r.s(6)
	for _, l := range r.wrapLines(r.body, say, room) {
		r.text(r.body, l, r.margin, y, cream)
		y += r.s(50)
	}
	y += r.s(4)
	for _, l := range r.wrapLines(r.small, note, room) {
		r.text(r.small, l, r.margin, y, dim)
		y += r.s(40)
	}
}

// portalAnswer is one of the large answers at the foot, its words in the smaller face when they would
// not fit the larger.
func (r *renderer) portalAnswer(b image.Rectangle, label string, style buttonStyle) {
	fg := r.buttonFace(b, float64(r.s(actionRadius)), style)
	face := r.title
	if r.width(face, label) > b.Dx()-r.s(24) {
		face = r.body
	}
	if r.width(face, label) > b.Dx()-r.s(24) {
		face = r.small
	}
	mid := (b.Min.Y + b.Max.Y) / 2
	r.text(face, label, b.Min.X+(b.Dx()-r.width(face, label))/2, mid+r.s(15), fg)
}

// portalHotspot is the running hotspot: the code that joins it, its name and password, what to do on
// the phone, and how long it stays.
func (r *renderer) portalHotspot(v *portalView) {
	side := min(r.h-2*r.s(16), r.w*7/20)
	box := image.Rect(r.margin, (r.h-side)/2, r.margin+side, (r.h+side)/2)
	r.qrCode(v.code, box)
	r.addSecret(box)

	x := box.Max.X + r.s(28)
	room := r.w - x - r.margin
	y := r.s(52)
	for _, l := range r.wrapLines(r.small, tr("portal_join"), room) {
		r.text(r.small, l, x, y, amber)
		y += r.s(40)
	}
	// Each word dim before what it names, on its line, so the steps under them have the room.
	y += r.s(14)
	labels := max(r.width(r.tiny, tr("portal_network")), r.width(r.tiny, tr("portal_password"))) + r.s(14)
	if labels > room/3 {
		labels = 0 // a long word for them: the names alone
	} else {
		r.text(r.tiny, tr("portal_network"), x, y, dim)
		r.text(r.tiny, tr("portal_password"), x, y+r.s(58), dim)
	}
	r.text(r.body, clipText(r, r.body, v.name, room-labels), x+labels, y, cream)
	y += r.s(58)
	r.text(r.title, v.password, x+labels, y, amber)
	m := r.title.Metrics()
	r.addSecret(image.Rect(x+labels-r.s(4), y-m.Ascent.Ceil()-r.s(4), x+labels+r.width(r.title, v.password)+r.s(4), y+m.Descent.Ceil()+r.s(4)))
	y += r.s(50)
	for _, l := range r.wrapLines(r.tiny, tr("portal_steps"), room) {
		if y > r.portalCancelRect().Min.Y-r.s(12) {
			break
		}
		r.text(r.tiny, l, x, y, cream)
		y += r.s(30)
	}
	// A phone that keeps the hotspot but opens no page (a Pixel, until its Wi-Fi entry is tapped).
	// Only whole: where all its lines don't fit over Cancel, it isn't drawn at all.
	if tap := r.wrapLines(r.tiny, tr("portal_tap_network"), room); y+r.s(8)+(len(tap)-1)*r.s(30) <= r.portalCancelRect().Min.Y-r.s(12) {
		y += r.s(8)
		for _, l := range tap {
			r.text(r.tiny, l, x, y, dim)
			y += r.s(30)
		}
	}
	left := int(v.left.Round(time.Second).Seconds())
	foot := fmt.Sprintf(tr("portal_stops_in"), fmt.Sprintf("%d:%02d", left/60, left%60))
	if v.phones > 0 {
		foot += "  ·  " + fmt.Sprintf(tr("portal_phones"), v.phones)
	}
	// Beside Cancel where it fits there, else on a line of its own over it.
	cancel := r.portalCancelRect()
	beside := cancel.Min.X - x - r.s(12)
	if r.width(r.tiny, foot) <= beside || y > cancel.Min.Y-r.s(12) {
		r.text(r.tiny, clipText(r, r.tiny, foot, beside), x, cancel.Min.Y+cancel.Dy()/2+r.s(9), dim)
	} else {
		r.text(r.tiny, clipText(r, r.tiny, foot, room), x, y+r.s(6), dim)
	}
	r.labelButton(cancel, tr("cancel"), btnSecondary)
}

// addSecret marks where the frame being drawn shows the hotspot's password or the code that joins it.
func (r *renderer) addSecret(b image.Rectangle) {
	r.portalPillMu.Lock()
	r.secrets = append(r.secrets, b)
	r.portalPillMu.Unlock()
}

// clearSecrets forgets them, as a frame starts.
func (r *renderer) clearSecrets() {
	r.portalPillMu.Lock()
	r.secrets = r.secrets[:0]
	r.portalPillMu.Unlock()
}

// hideSecrets covers the hotspot's password and its code in img, a copy of the last frame drawn, before
// it leaves the device: a screenshot (/screen.png, demo or not) is never a way to the password, which is
// only for whoever stands at the screen.
func (r *renderer) hideSecrets(img *image.RGBA) {
	if img == nil {
		return
	}
	r.portalPillMu.Lock()
	defer r.portalPillMu.Unlock()
	for _, b := range r.secrets {
		draw.Draw(img, b.Intersect(img.Rect), image.NewUniform(shift(walnut, 18)), image.Point{}, draw.Src)
	}
}
