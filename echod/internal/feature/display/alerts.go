//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"log/slog"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// Weather alerts on the Show (home/alerts.go fetches them): a badge on the clock while any is in force
// at home, pills over the rain map, and a page with an alert's full text, opened from either. The
// page goes from one alert to the next with its ‹ › buttons or a sideways swipe, is swiped up or down
// through a long one, and is put away with Close or by leaving it a minute. Anything else opened (the forecast, the calendar, "go home")
// puts it away too. While none at home is orange or red, the page has Mark as read too: it puts the page
// away and leaves the badge off until the alerts at home change (home.MarkAlertsRead).

// alertShow is how long the alert page stays without a touch.
const alertShow = time.Minute

// OpenAlert puts alert i of those at home up; false, and nothing, when there is no such alert.
func (d *Display) OpenAlert(i int) bool {
	here := home.Get().Alerts().Here
	if i < 0 || i >= len(here) {
		return false
	}
	d.mu.Lock()
	d.alertUntil, d.alertIdx, d.alertScroll = time.Now().Add(alertShow), i, 0
	d.weatherUntil, d.sheet, d.calUntil = time.Time{}, false, time.Time{}
	d.mu.Unlock()
	slog.Info("screen: alert opened", "event", here[i].Event)
	d.wake()
	return true
}

// closeAlert puts the alert page away. Called with d.mu held, by whatever opens another page.
func (d *Display) closeAlert() { d.alertUntil = time.Time{} }

// alertUp is whether the alert page is on the screen: the same test alertScene draws it by.
func (d *Display) alertUp() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Now().Before(d.alertUntil) && pageIdle(d.view.Phase)
}

// alertScene fills in the alerts every page may show (the badge, the pills), and the page when up.
// Only while idle: a turn, and its answer, draw over it.
func (d *Display) alertScene(s *scene, now time.Time) {
	s.alerts = home.Get().Alerts()
	d.mu.Lock()
	up := now.Before(d.alertUntil) && s.phase == "idle"
	i, scroll := d.alertIdx, d.alertScroll
	if now.Before(d.alertUntil) && len(s.alerts.Here) == 0 {
		d.alertUntil, up = time.Time{}, false // it ended while it was open
	}
	d.mu.Unlock()
	if up {
		s.showAlert, s.alertIdx, s.alertScroll = true, min(i, len(s.alerts.Here)-1), scroll
	}
}

// alertGesture is a touch on the alert page. Every touch keeps it up a while longer.
func (d *Display) alertGesture(g touch.Gesture) {
	v := home.Get().Alerts()
	n := len(v.Here)
	if g.Kind == touch.Tap && d.r != nil && d.r.alertTapped(image.Pt(g.X, g.Y), n, alertReadOffered(v)) == alertTapRead {
		// Outside d.mu: marking them read tells home's listeners, the screen among them.
		home.Get().MarkAlertsRead()
		d.mu.Lock()
		d.alertUntil = time.Time{}
		d.mu.Unlock()
		return
	}
	limit := 0
	if d.r != nil {
		limit = d.r.alertScrollLimit()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.alertUntil = time.Now().Add(alertShow)
	if n == 0 {
		d.alertUntil = time.Time{}
		return
	}
	switch g.Kind {
	case touch.SwipeLeft:
		d.alertIdx, d.alertScroll = alertStep(d.alertIdx, n, 1), 0
	case touch.SwipeRight:
		d.alertIdx, d.alertScroll = alertStep(d.alertIdx, n, -1), 0
	case touch.SwipeUp:
		d.alertScroll = min(d.alertScroll+3, limit)
	case touch.SwipeDown:
		d.alertScroll = max(min(d.alertScroll, limit)-3, 0)
	case touch.Tap:
		if d.r == nil {
			return
		}
		switch d.r.alertTapped(image.Pt(g.X, g.Y), n, alertReadOffered(v)) {
		case alertTapClose:
			d.alertUntil = time.Time{}
			slog.Info("screen: alert put away")
		case alertTapPrev:
			d.alertIdx, d.alertScroll = alertStep(d.alertIdx, n, -1), 0
		case alertTapNext:
			d.alertIdx, d.alertScroll = alertStep(d.alertIdx, n, 1), 0
		}
	}
}

// alertStep is the alert step places on from i of n, around the end either way.
func alertStep(i, n, step int) int { return ((i+step)%n + n) % n }

// What a tap on the alert page lands on.
type alertTap int

const (
	alertTapNone alertTap = iota
	alertTapClose
	alertTapPrev
	alertTapNext
	alertTapRead
)

// alertReadOffered is whether the alert page offers Mark as read: the alerts at home may be marked
// read, and are not already.
func alertReadOffered(v home.AlertView) bool { return !v.Read && home.AlertsReadable(v.Here) }

// alertTapped is what a tap at p lands on with n alerts at home: Close, Mark as read when read is
// offered, or with more than one, the ‹ › beside them, each a little larger than drawn, as the
// calendar's are.
func (r *renderer) alertTapped(p image.Point, n int, read bool) alertTap {
	switch {
	case p.In(r.alertCloseButton()):
		return alertTapClose
	case read && p.In(r.alertReadButton(n)):
		return alertTapRead
	case n < 2:
		return alertTapNone
	case p.In(r.alertPrevButton().Inset(-r.s(6))):
		return alertTapPrev
	case p.In(r.alertNextButton().Inset(-r.s(6))):
		return alertTapNext
	}
	return alertTapNone
}

// ---- drawing

// clearAlertTaps forgets where the badge and the pills were: a frame that does not draw them must not
// leave them tappable. Called at the start of every frame.
func (r *renderer) clearAlertTaps() {
	r.alertMu.Lock()
	r.badgeAt, r.pillsAt, r.pillsIdx = image.Rectangle{}, nil, nil
	r.alertMu.Unlock()
}

// alertCloseButton is the page's Close, where the weather page keeps its toggle.
func (r *renderer) alertCloseButton() image.Rectangle { return r.weatherButton() }

// alertNextButton is the page's ›, left of Close and as tall: the calendar header's arrow button.
func (r *renderer) alertNextButton() image.Rectangle {
	return r.alertArrowBox("›", r.alertCloseButton().Min.X-r.s(14))
}

// alertPrevButton is the page's ‹, left of ›.
func (r *renderer) alertPrevButton() image.Rectangle {
	return r.alertArrowBox("‹", r.alertNextButton().Min.X-r.s(14))
}

// alertReadButton is the page's Mark as read, left of the ‹ › with n alerts at home, else of Close:
// as wide as Close, or its label and room either side when that is wider.
func (r *renderer) alertReadButton(n int) image.Rectangle {
	c := r.alertCloseButton()
	right := c.Min.X - r.s(14)
	if n > 1 {
		right = r.alertPrevButton().Min.X - r.s(14)
	}
	w := max(c.Dx(), r.width(r.faces().button, tr("ui_alert_mark_read"))+r.s(48))
	return image.Rect(right-w, c.Min.Y, right, c.Max.Y)
}

// alertArrowBox is an arrow button ending at right on Close's row, as wide as the calendar's
// (calButtonBox) for the same mark.
func (r *renderer) alertArrowBox(label string, right int) image.Rectangle {
	c := r.alertCloseButton()
	return image.Rect(right-r.width(r.small, label)-r.s(36), c.Min.Y, right, c.Max.Y)
}

// alertScrollLimit is how far the alert on the page could scroll in the frame last drawn.
func (r *renderer) alertScrollLimit() int {
	r.alertMu.Lock()
	defer r.alertMu.Unlock()
	return r.alertMax
}

// alertPage is one alert's full text: what it is and when, who issued it and where, then what the NWS
// says, scrolled by s.alertScroll lines, with what to do in the accent color.
func (r *renderer) alertPage(s scene) {
	a := s.alerts.Here[s.alertIdx]
	r.fillRect(r.dst.Rect, walnut)
	r.fillRect(image.Rect(0, 0, r.s(12), r.h), a.Color)
	x := r.s(40)
	r.text(r.title, a.Event, x, r.s(66), cream)
	sub := alertWhen(a, s.now)
	if is := alertIssued(a, s.now); is != "" {
		sub += "  ·  " + is // and who issued it goes under the text, where it has room
	} else if a.Sender != "" {
		sub += "  ·  " + a.Sender
	}
	r.text(r.small, r.clipTo(r.small, sub, r.w-x-r.margin), x, r.s(112), amber)
	r.text(r.tiny, r.clipTo(r.tiny, a.Area, r.w-x-r.margin), x, r.s(148), dim)

	type line struct {
		s string
		c color.RGBA
	}
	var lines []line
	width := r.w - x - r.margin
	// A MeteoAlarm warning's own headline, which Event stands in for, comes first.
	for _, l := range r.wrap(r.tiny, a.Headline, width) {
		lines = append(lines, line{l, cream})
	}
	for _, p := range strings.Split(a.Description, "\n") {
		for _, l := range r.wrap(r.tiny, p, width) {
			lines = append(lines, line{l, cream})
		}
	}
	for _, p := range strings.Split(a.Instruction, "\n") {
		for _, l := range r.wrap(r.tiny, p, width) {
			lines = append(lines, line{l, amber})
		}
	}
	if !a.Issued.IsZero() {
		for _, l := range r.wrap(r.tiny, a.Sender, width) {
			lines = append(lines, line{l, dim})
		}
	}
	top, step := r.s(196), r.s(34)
	rows := max((r.h-r.s(112)-top)/step+1, 1)
	most := max(len(lines)-rows, 0)
	first := min(s.alertScroll, most)
	r.alertMu.Lock()
	r.alertMax = most
	r.alertMu.Unlock()
	for i := 0; i < rows && first+i < len(lines); i++ {
		l := lines[first+i]
		r.text(r.tiny, l.s, x, top+i*step, l.c)
	}

	// The program's buttons: Close, with more than one alert the ‹ › that go round them (a sideways
	// swipe still does), and Mark as read while it is offered. The footer says which this is, short of
	// the buttons.
	n := len(s.alerts.Here)
	read := alertReadOffered(s.alerts)
	right := r.alertCloseButton().Min.X
	foot := ""
	if n > 1 {
		foot = fmt.Sprintf(tr("ui_alert_n_of_n"), s.alertIdx+1, n)
		right = r.alertPrevButton().Min.X
	}
	if read {
		right = r.alertReadButton(n).Min.X
	}
	if first < most {
		if foot != "" {
			foot += "  ·  "
		}
		foot += tr("ui_alert_swipe_more")
	}
	r.text(r.micro, r.clipTo(r.micro, foot, right-r.s(20)-x), x, r.h-r.s(62), dim)
	if n > 1 {
		r.calIconButtonAt(r.alertPrevButton(), "chevron-left")
		r.calIconButtonAt(r.alertNextButton(), "chevron-right")
	}
	if read {
		r.labelButton(r.alertReadButton(n), tr("ui_alert_mark_read"), btnSecondary)
	}
	r.labelButton(r.alertCloseButton(), tr("close"), btnSecondary)
}

// alertPills lays out the pills for the kinds of alert at home in a row from x, y, as many as fit and
// then one saying how many more there are. Each is the alert it opens (its kind's first; the "+N"
// pill opens the first it stands for) with where it is.
func (r *renderer) alertPills(here []home.Alert, x, y int) (rects []image.Rectangle, idx []int, labels []string) {
	kinds := alertKinds(here)
	h, pad, gap := r.s(40), r.s(16), r.s(10)
	pillW := func(label string) int { return r.width(r.tiny, label) + 2*pad }
	for i, k := range kinds {
		w := pillW(k.event)
		rest := len(kinds) - i - 1
		// Room is kept for a "+N" after this one while any are left.
		need := w
		if rest > 0 {
			need += gap + pillW("+"+itoa(rest))
		}
		if i >= 3 || x+need > r.w-r.margin {
			more := "+" + itoa(len(kinds)-i)
			rects = append(rects, image.Rect(x, y, x+pillW(more), y+h))
			idx, labels = append(idx, k.idx), append(labels, more)
			break
		}
		rects, idx, labels = append(rects, image.Rect(x, y, x+w, y+h)), append(idx, k.idx), append(labels, k.event)
		x += w + gap
	}
	return rects, idx, labels
}

// drawAlertPills draws the row, and keeps where it is for taps.
func (r *renderer) drawAlertPills(here []home.Alert, x, y int) {
	rects, idx, labels := r.alertPills(here, x, y)
	for k, b := range rects {
		c := here[idx[k]].Color
		if strings.HasPrefix(labels[k], "+") {
			c = color.RGBA{60, 56, 52, 255}
		}
		r.roundButton(b, float64(b.Dy())/2, c)
		r.text(r.tiny, labels[k], b.Min.X+r.s(16), b.Max.Y-r.s(12), inkOn(c))
	}
	r.alertMu.Lock()
	r.pillsAt, r.pillsIdx = rects, idx
	r.alertMu.Unlock()
}

// pillTapped is the alert a tap on the rain map's pills opens, or -1.
func (r *renderer) pillTapped(p image.Point) int {
	r.alertMu.Lock()
	defer r.alertMu.Unlock()
	for k, b := range r.pillsAt {
		if p.In(b.Inset(-r.s(6))) {
			return r.pillsIdx[k]
		}
	}
	return -1
}

// micPillRight is where the header's pill ("microphone off", what the device has lost, or the
// add-on listening mark) ends, in the middle of the top row.
func (r *renderer) micPillRight(s scene) int {
	return (r.w + r.headerPillWidth(s)) / 2
}

// alertBadge is the clock's word that something is in force: the most severe alert's name, and how
// many more, in its color at the top right, with a warning mark. It keeps clear of the header's
// "microphone off" pill in the middle. With the weather at the top right it sits beside the weather,
// or under it when the room beside it is too little for a word. None while the alerts are marked read.
func (r *renderer) alertBadge(s scene) {
	here := s.alerts.Here
	if len(here) == 0 || s.alerts.Read {
		return
	}
	a := here[0]
	more := ""
	if n := otherKinds(here); n > 0 {
		more = "  +" + itoa(n)
	}
	h, mark := r.s(40), r.s(30)
	right := r.w - r.margin
	left := r.w / 2 // never past the middle
	if s.headerShown() {
		left = r.micPillRight(s) + r.s(12)
	}
	top := r.badgeTop()
	if r.weatherRight {
		right = r.weatherLeft - r.s(16)
		// Judge whether the badge fits beside the weather at worst-case leftward drift so the
		// layout never flips between beside and under as the weather drifts.
		minRight := r.weatherBaseLeft - r.s(driftAcross) - r.s(16)
		if minRight-left-mark-r.s(28)-r.width(r.tiny, more) < r.width(r.tiny, "Wind…") {
			right, top = r.w-r.margin, r.weatherFoot
		}
	}
	room := right - left - mark - r.s(28)
	label := r.clipTo(r.tiny, a.Event, room-r.width(r.tiny, more)) + more
	w := r.width(r.tiny, label) + mark + r.s(28)
	b := image.Rect(right-w, top, right, top+h)
	r.roundButton(b, float64(h)/2, a.Color)
	ink := inkOn(a.Color)
	// The mark: a triangle with an exclamation point.
	cx, top, bot := b.Min.X+r.s(14)+mark/2, b.Min.Y+r.s(8), b.Max.Y-r.s(8)
	tri := []image.Point{{cx, top}, {cx + mark/2, bot}, {cx - mark/2, bot}}
	strokeRing(r.dst, tri, ink, float64(r.s(3)))
	strokeRing(r.dst, []image.Point{{cx, top + r.s(8)}, {cx, bot - r.s(9)}}, ink, float64(r.s(3)))
	strokeRing(r.dst, []image.Point{{cx, bot - r.s(4)}, {cx, bot - r.s(4)}}, ink, float64(r.s(3)))
	r.text(r.tiny, label, b.Min.X+mark+r.s(22), b.Max.Y-r.s(12), ink)
	r.alertMu.Lock()
	r.badgeAt = b
	r.alertMu.Unlock()
}

// alertBadgeAt is where the clock's alert badge was drawn in this frame, or empty.
func (r *renderer) alertBadgeAt() image.Rectangle {
	r.alertMu.Lock()
	defer r.alertMu.Unlock()
	return r.badgeAt
}

// badgeTapped is whether p is on the clock's alert badge.
func (r *renderer) badgeTapped(p image.Point) bool {
	r.alertMu.Lock()
	defer r.alertMu.Unlock()
	return !r.badgeAt.Empty() && p.In(r.badgeAt.Inset(-r.s(10)))
}
