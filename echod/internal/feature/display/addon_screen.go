//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// An add-on's page and card on the Show (stage 2 of the add-on API). The page is reached from the
// drawer's Add-ons tab, or brought up by the add-on in answer to somebody (the server allows screen.open
// only then), and is drawn full screen under a name bar that is the daemon's: the add-on's name and
// mark, and the way out, which always leaves. It waits behind everything more pressing, as the deck
// does: a turn (unless the page was brought up during that turn, in which case the turn draws over
// it), a ring, a call, the settings and their PIN pad, the setup page's and a video's questions,
// Cast, a camera, the Wi-Fi and Bluetooth pages, first-run, and the pages Home Assistant or a turn put
// up. While one of those is up the page is not drawn and gets no finger, and the add-on is told it is out
// of view. The card shows on the clock and the night clock alone, at the foot, at most a third of the
// screen, under the device's own cards and strips.

// addonPage draws the add-on's page: its name bar, then its scene.
func (r *renderer) addonPage(s scene) {
	v := s.addonPage
	pal := themePalette()
	bar, closeAt, content := r.addonPageRoomsFor(v.full)
	if v.held {
		closeAt = image.Rectangle{}
	}
	fillCanvas(r.dst, walnut)
	pill := r.addonPillAt(s).Min.X
	var lay, chips *sceneLayout
	if v.has {
		if v.full && v.sc.Root.Type == addonapi.BlockCanvas {
			content = image.Rect(0, 0, r.w, r.h)
			lay = r.laidCanvas(&r.addon.page, v.id, v.sc, v.local, content, canvasSurface{full: true}, v.images)
		} else {
			chips, content = r.addonBarChips(&r.addon.bar, v.id, v.name, v.sc, bar, closeAt, content, pill)
			lay = r.laid(&r.addon.page, v.id, v.sc, v.local, content, false, v.images)
		}
		if v.full {
			lay.thumbClear = closeAt
		}
		r.drawScene(lay, v.scrolls[:], image.Point{}, pal, timersIn(s.timers), v.pics)
	} else {
		f := sceneFace(r.faceKey(), r.sceneMetrics().text[1], false)
		msg := r.fit(f, fmt.Sprintf(tr("addon_waiting"), v.name), content.Dx())
		r.text(f, msg, content.Min.X+(content.Dx()-r.width(f, msg))/2, content.Min.Y+content.Dy()/2, dim)
	}
	if v.full {
		// No name bar: the chips' row, then the way out over the scene, drawn after it.
		if chips != nil {
			r.drawScene(chips, nil, image.Point{}, pal, nil, nil)
		}
		r.addonClose(closeAt, pal)
	} else {
		r.addonBar(v.name, v.icon, bar, closeAt, pal, pill)
		if chips != nil {
			r.drawScene(chips, nil, image.Point{}, pal, nil, nil)
		}
		r.addonBarClock(s.now, v.name, chips, bar, closeAt, pill, pal)
	}
	r.zmu.Lock()
	r.addon.pageAt.id, r.addon.pageAt.lay, r.addon.pageAt.scrolls = v.id, lay, v.scrolls
	r.addon.pageAt.bar = chips
	r.addon.pageAt.close, r.addon.pageAt.held, r.addon.pageAt.full = closeAt, v.held, v.full
	r.zmu.Unlock()
}

// addonPillAt is where the device's own pill (the microphone off, a lost connection, or the add-on
// listening mark) goes over an add-on's page: in its name bar, at the end before the way out,
// rather than across the middle of the bar where it covered the add-on's name, which says whose
// page it is. Empty with no pill.
func (r *renderer) addonPillAt(s scene) image.Rectangle {
	pw := r.headerPillWidth(s)
	if pw == 0 || s.addonPage == nil {
		return image.Rectangle{}
	}
	bar, closeAt, _ := r.addonPageRoomsFor(s.addonPage.full)
	right := closeAt.Min.X - r.s(14)
	if s.addonPage.held {
		right = r.w - r.s(cardInBase)
	}
	top := bar.Min.Y + (bar.Dy()-r.s(28))/2
	if s.addonPage.full {
		// Beside the way out, over the scene, as there is no bar to put it in.
		full, _ := r.addonFullRooms()
		top = full.Min.Y + (full.Dy()-r.s(28))/2
	}
	return image.Rect(right-pw, top, right, top+r.s(28))
}

// addonCardRoom is where the card goes over the clock: along the foot, where the Next up card is, at most
// a third of the screen tall; h is how tall what it holds is.
func (r *renderer) addonCardRoom(s scene) (box, inner image.Rectangle) {
	left := r.margin
	if s.callButton {
		left = r.callButtonRect().Max.X + r.s(12)
	}
	bottom := r.h - r.s(24)
	if footerBusy(s) {
		bottom = r.h - r.s(46)
	}
	m := r.sceneMetrics()
	labelH := lineH(sceneFace(r.faceKey(), m.text[0], true))
	most := r.h / 3
	inner = image.Rect(left+m.pad, bottom-most+m.pad+labelH+m.gap[1], r.w-r.margin-m.pad, bottom-m.pad)
	return image.Rect(left, bottom-most, r.w-r.margin, bottom), inner
}

// addonCard draws the card over the clock, by day or in the night clock's tone.
func (r *renderer) addonCard(s scene) {
	if s.addonCard == nil || addonCardUnpainted {
		return
	}
	if s.addonCard.line() {
		lay, box := r.addonLineAt(s)
		night := s.redClockFace()
		line := func() { r.addonLineIn(s.addonCard, box, lay, &r.addon, timersIn(s.timers), night, &r.nightBuf) }
		if s.slideshow != nil && !night {
			// On the photo the clock stands on, its words looked after as the clock's are. walnut is read
			// inside, in the palette onPhoto puts in force, as the clock's own patches are.
			onPhoto(func() { r.readableOver(s.slideshow, walnut, slideshowWash, line) })
		} else {
			line()
		}
		return
	}
	box, inner := r.addonCardRoom(s)
	r.addonCardIn(s.addonCard, box, inner, &r.addon, timersIn(s.timers), s.redClockFace(), &r.nightBuf)
}

// addonCardReserve is how much of the night clock's foot the card takes, for the clock to keep clear of.
func (r *renderer) addonCardReserve(s scene) int {
	if s.addonCard == nil {
		return 0
	}
	if s.addonCard.line() {
		_, box := r.addonLineAt(s)
		return r.h - box.Min.Y + r.s(nightInfoGap)
	}
	box, inner := r.addonCardRoom(s)
	return r.h - box.Max.Y + r.addonCardHeight(s.addonCard, box, inner, &r.addon, s.redClockFace()) + r.s(nightInfoGap)
}

// addonCardHeight is how tall v's card is in box, laid out in inner, over the night clock or not.
func (p *paint) addonCardHeight(v *addonCardView, box, inner image.Rectangle, drawn *addonDrawn, night bool) int {
	lay := p.laidAt(&drawn.card, v.id, v.sc, v.local, inner, true, night, v.images)
	m := p.sceneMetrics()
	return min(box.Dy(), lay.height+2*m.pad+lineH(sceneFace(p.faceKey(), m.text[0], true))+m.gap[1])
}

// addonCardTop is where the card over the clock begins, as tall as what it holds; 0 with none, and with
// a line card by a clock at the foot, which keeps its place (addonLineByClock).
func (r *renderer) addonCardTop(s scene) int {
	if s.addonCard == nil || addonLineByClock(s) {
		return 0
	}
	if s.addonCard.line() {
		_, box := r.addonLineAt(s)
		return box.Min.Y
	}
	box, inner := r.addonCardRoom(s)
	return box.Max.Y - r.addonCardHeight(s.addonCard, box, inner, &r.addon, s.redClockFace())
}

// addonLineByClock is whether a line card goes by a clock at the foot that keeps its place there, in its
// corner or between them (Clock position): the compact clock, or a style's small version. The card moves
// such a clock up and draws it whole; a line is one line, and sits just above it instead. A style that
// keeps the whole screen at the foot too (cornerStyle), the big timer, the night clock and the C64's
// screen have the line along the foot, as the card.
func addonLineByClock(s scene) bool {
	if s.addonCard == nil || !s.addonCard.line() || s.redClockFace() || c64Skin() {
		return false
	}
	if _, foot := clockAlign(); !foot || (timerStyle() == timerBig && len(runningTimers(s)) > 0) {
		return false
	}
	return cornerStyle(s.style.style())
}

// addonLineAt is a line card's layout and its box over the clock: just above a clock at the foot that
// keeps its place there, on its side (addonLineByClock), its mark where the clock's left edge is, its end
// where its right edge is, or in the middle over a clock in the middle; else along the foot in the
// middle, where the card goes, under the date of a clock across the middle, which moves up clear of it
// as it does for the card. It is at most as wide as the card.
func (r *renderer) addonLineAt(s scene) (*sceneLayout, image.Rectangle) {
	foot, _ := r.addonCardRoom(s)
	lay, sz := r.addonLineLaid(s.addonCard, foot.Dx(), &r.addon, s.redClockFace())
	if addonLineByClock(s) && r.footTop > 0 {
		x := max(foot.Min.X, (r.w-sz.X)/2)
		switch align, _ := clockAlign(); {
		case align < 0:
			x = r.margin
			if s.callButton {
				x = r.callButtonRect().Max.X + r.s(24) // where the clock starts, clear of the Call button
			}
			x = min(x, foot.Max.X-sz.X)
		case align > 0:
			x = r.w - r.margin - sz.X
		}
		bottom := r.footTop - r.s(8)
		return lay, image.Rect(x, bottom-sz.Y, x+sz.X, bottom)
	}
	x := max(foot.Min.X, (r.w-sz.X)/2)
	return lay, image.Rect(x, foot.Max.Y-sz.Y, x+sz.X, foot.Max.Y)
}

// addonLineYields is whether a tap at p on a line card is the date's: a line along the foot sits close
// under the clock's date, and the date's tap room, a finger's width round it, reaches a few pixels into
// the line's top (most with a style that draws its date at the foot of its box, as Flip and LED do).
// There the date opens the calendar, as it does without the line. With no calendar shown the date opens
// nothing, and the tap is the line's.
func (d *Display) addonLineYields(p image.Point) bool {
	return calendarsShown() && d.r.dateTapped(p)
}

// addonFace draws the chosen add-on's page as the home screen: whole screen, no name bar, no ×,
// with the optional small time overlay and the temporary style name tag after a swipe.
func (r *renderer) addonFace(s scene) {
	r.addonFaceDraw(s.addonFace, s.now, &r.addon, timersIn(s.timers), r.headerPillAt(s))
	r.styleNameTag(s)
}

// addonClear forgets where the add-on's page, face and card were drawn, for a frame that draws them no more.
func (r *renderer) addonClear(s scene) {
	r.addonForget(&r.addon, s.addonPage == nil, s.addonCard == nil)
	r.addonForgetFace(&r.addon, s.addonFace == nil)
}

// openAddon puts the add-on's page up: the drawer goes, and the page is drawn once nothing more pressing
// is up. Ignored while another add-on holds the screen.
func (d *Display) openAddon(id, name string) {
	if h := addonHost(); h != nil {
		if held := h.Holding(); held != "" && held != id {
			return
		}
	}
	keeps := addonKeeps(id)
	d.mu.Lock()
	if d.addon.page != id {
		d.addon.scrolls = [maxSceneLists]int{}
	}
	now := time.Now()
	d.addon.page, d.addon.name, d.addon.opened, d.addon.touched, d.addon.voiced = id, name, now, now, false
	d.addon.answer, d.addon.keeps = false, keeps
	d.standinOpenedLocked(id, now)
	d.drawer, d.drawerPick, d.appsPop = false, "", false
	d.mu.Unlock()
	slog.Info("add-on page up", "addon", id)
	d.wake()
}

// holdAddon puts the add-on's page up with the screen held on it: settings, any settings PIN pad, the
// Wi-Fi page, the drawer and the apps popup are closed so the held page takes the screen at once, under
// only a call, a ring, the setup page's let-in, a network sign-in, a critical notification or a voice turn.
func (d *Display) holdAddon(id, name string) {
	closePIN()
	keeps := addonKeeps(id)
	d.mu.Lock()
	if d.addon.page != id {
		d.addon.scrolls = [maxSceneLists]int{}
	}
	now := time.Now()
	d.addon.page, d.addon.name, d.addon.opened, d.addon.touched, d.addon.voiced = id, name, now, now, false
	d.addon.answer, d.addon.keeps = false, keeps
	d.sheet, d.wifiOpen, d.drawer, d.drawerPick, d.appsPop, d.dashNight = false, false, false, "", false, false
	d.mu.Unlock()
	slog.Info("add-on holding the screen", "addon", id)
	d.wake()
}

// addonScene fills in the add-on's page, when one is up and nothing that comes before it has the screen;
// called before the deck, the custom screens and the dashboard, which it comes before.
func (d *Display) addonScene(s *scene, now time.Time) {
	h := addonHost()
	if h == nil {
		return
	}
	if heldID := h.Holding(); heldID != "" {
		if !s.pin.forAsk {
			s.pin = pinView{}
		}
		s.bt.Pairing = false
		s.showWifi, s.qrscan, s.camtest = false, nil, nil
		s.showSheet, s.showDrawer, s.appsPop = false, false, false
		s.showCamera, s.showAlert, s.showCalendar = false, false, false
		s.showWeather, s.showRadar, s.showCast, s.showCastAsk = false, false, false, false
		over := s.callPageUp() || s.ring.any() || s.pin.open || s.setupAsking || s.portal != nil || s.redClockFace() || s.phase != "idle"
		if over {
			return
		}
		s.addonPage = d.addonPageNow(h, heldID, addonName(heldID))
		return
	}
	over := s.showSheet || s.showDrawer || s.showCamera || s.showWifi || s.showAlert || s.showCalendar ||
		s.showWeather || s.showRadar || s.bt.Pairing || s.showCast || s.showVideo || s.showVideoAsk || s.setupAsking ||
		s.portal != nil || s.pin.open || s.ring.any() || s.callPageUp() || s.camtest != nil || s.qrscan != nil ||
		s.redClockFace() || s.phase != "idle"
	d.mu.Lock()
	id, name, touched := d.addon.page, d.addon.name, d.addon.touched
	d.mu.Unlock()
	if id == "" || d.addonPageGone(id, touched) || over {
		return
	}
	s.addonPage = d.addonPageNow(h, id, name)
	_ = now
}

// addonFaceScene fills in the chosen add-on's home face when the frame is the daytime clock slot
// and reports face.state (shown / night / preempted) for addonSettle.
func (d *Display) addonFaceScene(s *scene, boring bool, now time.Time) {
	chosen, ok := addonFaceID(clockStyle())
	if !ok {
		d.addonFaceClearDue()
		return
	}
	if s.redClockFace() {
		d.addonFaceClearDue()
		d.addonFaceReason(addonapi.FaceReasonNight)
		return
	}
	fullCover := !boring || s.nowPlaying || s.redClock || s.sunrise > 0 || s.slideshowScreensaver != nil ||
		s.pin.open || s.setupAsking || s.showVideoAsk || s.portal != nil || s.qrscan != nil || s.camtest != nil ||
		(timerStyle() == timerBig && len(runningTimers(*s)) > 0 && !addonFaceOwnTimers(chosen))
	if fullCover {
		d.addonFaceClearDue()
		d.addonFaceReason(addonapi.FaceReasonPreempted)
		return
	}
	overlayCover := s.showDrawer || s.appsPop || s.showAnnouncement || s.announceRecording ||
		s.showReminder || s.showNotification || s.popup != nil
	if v := d.addonFaceNow(addonHost(), chosen, now); v != nil {
		s.addonFace = v
		s.nextUp, s.glance = nil, nil
	}
	if overlayCover {
		d.addonFaceReason(addonapi.FaceReasonPreempted)
		return
	}
	d.addonFaceShown(chosen)
}

// addonCardScene fills in the newest card over the clock, when the frame is the clock (by day, not under
// the screensaver or the light before an alarm, nor with the drawer or a strip over it) or the night
// clock with nothing over it. An add-on's own card is not drawn over its own home face.
func (d *Display) addonCardScene(s *scene, clock bool) {
	h := addonHost()
	if h == nil {
		return
	}
	night := s.redClockFace() && !s.ring.any() && !s.showNotification
	day := clock && !s.redClock && s.sunrise == 0 && s.slideshowScreensaver == nil && !s.showDrawer && !s.appsPop &&
		!s.showAnnouncement && !s.announceRecording
	if !night && !day {
		return
	}
	skip := ""
	if !night && s.addonFace != nil {
		skip = s.addonFace.id
	}
	best := d.addonCardNowSkip(h, night, skip)
	if best == nil {
		return
	}
	v := *best
	v.local = d.addonChangedIn(v.id, addonapi.OnCard, &v.sc)
	s.addonCard = &v
	// It takes the foot: the Next up card and the chips wait under it until it goes. A line by a clock at
	// the foot that keeps its place there (addonLineByClock) sits above the clock and leaves the foot as
	// it is without one: the chips stay under the clock, which moves up clear of them as ever (Next up is
	// not drawn beside such a clock either way).
	if !addonLineByClock(*s) {
		s.nextUp, s.glance = nil, nil
	}
	d.mu.Lock()
	d.addon.frameCard = addonShown{best.id, best.sc.Set}
	d.mu.Unlock()
}

// addonCovered takes the page out of a frame whose setup page's question or video turned out, once the
// frame had looked further, to be over it. When the add-on holds the screen, only the setup page's
// question or a network sign-in covers it.
func (d *Display) addonCovered(s *scene) {
	if s.addonPage == nil {
		return
	}
	if s.addonPage.held {
		s.showVideo, s.showVideoAsk = false, false
	}
	if !(s.setupAsking || s.portal != nil || s.showVideo || s.showVideoAsk) {
		return
	}
	s.addonPage = nil
	d.mu.Lock()
	d.addon.framePage = addonShown{}
	d.mu.Unlock()
}

// addonHeldSuppress keeps non-critical cards, reminders, announcements and pop-ups off the screen
// whenever an add-on holds it (including over the red night clock, where s.addonPage was left nil and an
// unsuppressed reminder or announcement would otherwise knock redClockFace off and fall through to the
// unheld day clock); critical notifications and the setup let-in notice stay over it.
func (d *Display) addonHeldSuppress(s *scene) {
	h := addonHost()
	heldID := ""
	if h != nil {
		heldID = h.Holding()
	}
	if (s.addonPage == nil || !s.addonPage.held) && heldID == "" {
		return
	}
	s.announceRecording, s.showAnnouncement = false, false
	s.showReminder, s.popup = false, nil
	if !keptOverHeld(s.notification) {
		s.showNotification = false
	}
	if s.addonPage == nil && heldID != "" {
		over := s.callPageUp() || s.ring.any() || s.pin.open || s.setupAsking || s.portal != nil || s.redClockFace() || s.phase != "idle"
		if !over {
			s.addonPage = d.addonPageNow(h, heldID, addonName(heldID))
		}
	}
}

// addonRows is the drawer's Add-ons tab: each running add-on that has a page, to open it, but those that
// leave their tile out (drawerTiles).
func addonRows() ([]settingRow, string) {
	tiles := drawerTiles()
	if len(tiles) == 0 {
		return nil, tr("drawer_no_addons")
	}
	rows := make([]settingRow, 0, len(tiles))
	for _, t := range tiles {
		rows = append(rows, settingRow{id: "addon:" + t.ID, label: t.Name, kind: ctlButton, button: tr("ui_open"), rowTap: true,
			mark: &rowMark{name: t.Name, icon: t.Icon}})
	}
	return rows, ""
}

// addonTileTap is a tap on an add-on's row under the Add-ons tab: its page comes up, and the add-on may
// bring it up itself for a moment after (screen.open), somebody having asked for it.
func (d *Display) addonTileTap(id string) {
	h := addonHost()
	if h == nil || !addonRunning(id) {
		return
	}
	d.closeDrawer()
	h.Asked(id)
	d.openAddon(id, addonName(id))
}

// addonLiftNight lifts the night light for a page somebody asked for, as a long press does.
func (d *Display) addonLiftNight() { d.liftNightLight("an add-on's page somebody asked for") }

func (d *Display) addonClearIdleDim(now time.Time) {
	d.mu.Lock()
	was := d.idleDimmed
	d.idleDimmed = false
	d.dimAskedAt = time.Time{}
	d.usedAt = now
	d.mu.Unlock()
	if !was {
		return
	}
	if d.dimSensor != nil {
		d.dimSensor.Set(false)
	}
	d.relight(true)
}

func (d *Display) panelBusyNow(now time.Time) (string, bool) {
	d.mu.Lock()
	phase := d.view.Phase
	upd := d.updateShown(now)
	d.mu.Unlock()
	return phase, d.panelBoardBusy(d.ringing(now).any(), upd)
}

// panelBoardBusy is what keeps an add-on off the panel, for the frame's check (display.go) and for a
// take alike, so a panel taken while one is up is not given and then taken back a frame later: a call
// or ring, the lens cover, an update, first run, an alarm going off (its keypad must be seen) and the
// room's announcement being recorded (its banner and buttons).
func (d *Display) panelBoardBusy(ringing, update bool) bool {
	return phone.Get().State().Phase != phone.Idle || ringing || coverClosed() || update || d.firstRunActive() ||
		d.alarmUrgent() || announce.Get().Recording()
}

// addonBackEdge is how near the left edge a swipe right starts to be the back gesture: where a swipe in
// opens the dashboard from the clock.
func (d *Display) addonBackEdge() int { return d.r.drawerEdge() }

// faceShowsMusic reports whether the chosen home face shows Music Assistant's music itself ("face":
// {"music": true}) and has a page to show it on. Without one, Now Playing shows as on any face.
func faceShowsMusic() bool {
	id, ok := addonFaceID(clockStyle())
	t := addonFacesNow.Load()
	return ok && t != nil && t.ownMusic[id] && faceHasPage(id)
}

// addonFaceOwnTimers reports whether face add-on id draws the running timers itself.
func addonFaceOwnTimers(id string) bool {
	t := addonFacesNow.Load()
	return t != nil && t.ownTimers[id]
}
