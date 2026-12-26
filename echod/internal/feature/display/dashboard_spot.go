//go:build spot

package display

import (
	"image"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The dashboard on the Spot: the Dashboard item of the ring menu puts it up and takes it down, and it
// can stand in for the clock. Drawn, it is one column inside the circle, scrolled by a finger; a
// finger sliding along a tile sets its level, as on the Show. A finger held still, and let go, brings
// the ring menu up, which is the way back to everything else. Streamed, the page is the whole round
// face, the corners Home Assistant draws falling outside it.

// spotDashArea is where a drawn dashboard goes on the round panel: a column the circle has room for
// from top to bottom, clear of the rim.
var spotDashArea = image.Rect(76, 60, 404, 430)

const (
	// spotDashAway is the Show's dashAway: how long the clock stays after the idle dashboard is put
	// away.
	spotDashAway = 2 * time.Minute

	// spotStill is how far a finger may wander on this panel and still be held still (the touch
	// screen's own tapMove), and spotHold how long it stays for the ring menu.
	spotStill = 40
	spotHold  = 450 * time.Millisecond
)

// spotDashForgotten is the Show's dashForgotten: whether a dashboard opened by hand has been left
// long enough, by the Dashboard returns setting, for the clock to come back.
func spotDashForgotten(touched time.Time) bool {
	after, ok := config.Get().Dashboard.Return()
	return ok && time.Since(touched) > after
}

// toggleDashboard is the menu's Dashboard item: up if it is down, down if it is up. From a secondary
// view opened by dashboard_show_view in another mode, leaving returns to the saved mode's dashboard
// first, and a second pick goes back to the clock (#931).
func (d *Display) toggleDashboard() {
	f := dashboard.Get()
	secondary := f.Secondary()
	d.mu.Lock()
	up := d.dashShowing
	d.closeMenu()
	if up && secondary {
		d.dash, d.dashHeld, d.dashTouched, d.dashAwayUntil = true, false, time.Now(), time.Time{}
		d.mu.Unlock()
		f.ClearOverride()
		slog.Info("dashboard", "returned", f.Mode())
		d.wake()
		return
	}
	if up {
		d.dash = false
		if f.Idle() {
			d.dashAwayUntil = time.Now().Add(spotDashAway)
		}
	} else {
		d.dash, d.dashHeld, d.dashTouched, d.dashAwayUntil = true, false, time.Now(), time.Time{}
	}
	d.mu.Unlock()
	f.ClearOverride()
	slog.Info("dashboard", "up", !up)
	d.wake()
}

// listenDashboard takes Home Assistant's dashboard_show and dashboard_hide, and wakes the loop for
// each picture a streamed dashboard sends, as on the Show: the loop's own tick is a second while the
// dashboard is up (techo5#549).
func (d *Display) listenDashboard() {
	f := dashboard.Get()
	f.Asked.Listen(d.dashboardAsked)
	f.Changed.Listen(func(struct{}) { d.wake() })
}

// dashboardAsked is dashboard_show, dashboard_show_view and dashboard_hide, as on the Show: shown in
// the saved mode (or when the saved mode is Off), the dashboard stays until it is hidden or put away
// from the menu; a secondary view opened in another mode follows ReturnAfter so walking away returns
// to the clock too (#931). The settings, a camera or a call keep the face until they are done.
func (d *Display) dashboardAsked(up bool) {
	f := dashboard.Get()
	if up {
		secondary := f.Secondary()
		d.mu.Lock()
		d.dash, d.dashHeld, d.dashTouched, d.dashAwayUntil = true, !secondary, time.Now(), time.Time{}
		// As on the Show: a dashboard asked for now wins over the forecast a weather answer arms (#903).
		d.weatherArmed, d.weatherUntil = false, time.Time{}
		st, closed := d.standinDropLocked() // and over an add-on's page standing in for it
		d.mu.Unlock()
		d.standinDropped(st, closed)
		d.wake()
		return
	}
	f.ClearOverride()
	d.mu.Lock()
	if d.dash || d.dashShowing {
		d.dash = false
		if f.Idle() {
			d.dashAwayUntil = time.Now().Add(spotDashAway)
		}
	}
	d.mu.Unlock()
	d.wake()
}

// dashSceneSpot decides whether the dashboard is the face, and fetches what it shows. A call, a
// ring, the settings, a camera and a turn come first; music only when the dashboard is standing in
// for the clock rather than asked for.
func (d *Display) dashSceneSpot(s *roundScene) {
	f := dashboard.Get()
	holding := addonHoldingNow()
	d.mu.Lock()
	timedOut := d.dash && !d.dashHeld && spotDashForgotten(d.dashTouched)
	if timedOut {
		d.dash = false
	}
	asked, away, menu := d.dash, time.Now().Before(d.dashAwayUntil), d.menuOpen
	if d.roomsAsked && !asked {
		d.rooms = roomsView{} // put away: the first room again next time
	}
	d.roomsAsked = asked
	d.mu.Unlock()
	if timedOut {
		// ReturnAfter ends a secondary view too and closes its renderer (#931).
		f.ClearOverride()
	}
	mode := f.ActiveMode()

	want := mode != config.DashboardOff && s.phase == "idle" && !s.sheetOpen && !s.showCamera &&
		s.addonPage == nil && !holding &&
		(asked || (f.Idle() && !away && !s.nowPlaying))
	s.showDash, s.dashMode = want, mode

	if want && mode == config.DashboardStreamed {
		s.dash = f.Stream(d.r.w, d.r.h)
	}
	if want && mode == config.DashboardDrawn {
		s.drawn = f.Drawn(spotDashArea.Dx())
		s.picFx = pageFx(s.drawn, s.weather, s.now)
		d.mu.Lock()
		if path := f.ActivePath(); path != d.dashScrollFor {
			d.dashScroll, d.dashScrollFor = 0, path
		}
		if _, content := d.r.dash(); content > 0 {
			d.dashScroll = min(d.dashScroll, max(content-d.r.h, 0))
		}
		if len(s.drawn.Rooms) < 2 {
			// The list of rooms is drawn only with rooms to go to. Left open with one room, it would
			// still count as open where it is not drawn, and keep the dial and the swipes from working.
			d.rooms.list = false
		}
		s.dashScroll, s.dashAdjust, s.rooms = d.dashScroll, d.dashAdjust, d.rooms
		d.mu.Unlock()
	}

	d.mu.Lock()
	d.dashShowing = want
	was := d.dashFollow
	d.dashFollow = want && !menu
	d.mu.Unlock()
	// The menu sets the touch screen for its own ring and puts it back when it closes, so this is
	// said every frame the dashboard is up and the menu is not, rather than only when it changes.
	switch {
	case want && !menu:
		touch.Get().SetFollow(true)
	case was && !menu:
		touch.Get().SetFollow(false)
	}
}

// dashGestureSpot is a finger on the dashboard face.
func (d *Display) dashGestureSpot(g touch.Gesture) {
	d.mu.Lock()
	d.dashTouched = time.Now()
	d.mu.Unlock()
	f := dashboard.Get()
	streamed := f.ActiveMode() == config.DashboardStreamed

	switch g.Kind {
	case touch.Tap:
		if streamed {
			f.Touch("tap", g.X, g.Y)
		} else {
			d.drawnTap(g.X, g.Y)
		}
	case touch.Hold:
		d.mu.Lock()
		d.dashMoved, d.dashHoldAt, d.dashHoldPt = false, time.Now(), image.Pt(g.X, g.Y)
		d.dashDrag = drawnDrag{startScroll: d.dashScroll}
		d.mu.Unlock()
		if streamed {
			f.Touch("down", g.X, g.Y)
		} else {
			d.drawnHold(g.X, g.Y)
		}
	case touch.Drag:
		// This panel's finger wanders when it is held still, which the touch screen reports as moving;
		// it has to go further than that wander before it counts as moving at all.
		d.mu.Lock()
		if !d.dashMoved && (abs(g.X-d.dashHoldPt.X) > spotStill || abs(g.Y-d.dashHoldPt.Y) > spotStill) {
			d.dashMoved = true
		}
		moved := d.dashMoved
		d.mu.Unlock()
		if !moved {
			return
		}
		if streamed {
			f.Touch("move", g.X, g.Y)
		} else {
			d.drawnMove(g.X, g.Y)
		}
	case touch.Release:
		d.mu.Lock()
		still, long, at := !d.dashMoved, time.Since(d.dashHoldAt) >= spotHold, d.dashHoldPt
		d.mu.Unlock()
		switch {
		case still && long:
			// Held still: the ring menu, the way back to everything else.
			if streamed {
				f.Touch("up", at.X, at.Y)
			} else {
				d.drawnRelease(g.X, g.Y)
			}
			d.mu.Lock()
			d.openMenu(modeMain, itemDashboard)
			d.mu.Unlock()
			d.wake()
		case still:
			// A tap that wandered a little on its way.
			if streamed {
				f.Touch("up", at.X, at.Y)
			} else {
				d.drawnRelease(g.X, g.Y)
				d.drawnTap(at.X, at.Y)
			}
		default:
			if streamed {
				f.Touch("up", g.X, g.Y)
			} else {
				d.drawnRelease(g.X, g.Y)
			}
		}
	}
}

// roomsRad is the circle the rooms page is laid out on: inside the status ring (rimIn), which stays
// drawn over the dashboard to say listening, muted or a timer's time left. Laid out on the whole
// panel, the page's dial ran under the ring and half of it was hidden.
const roomsRad = rimIn - 2

// dashFace draws the dashboard over the round panel.
func (r *roundRenderer) dashFace(s roundScene) {
	if s.dashMode == config.DashboardDrawn && len(s.drawn.Rooms) > 0 {
		r.roomPage(s.drawn, s.rooms, s.dashAdjust, r.w/2, r.h/2, roomsRad, s.now)
		return
	}
	r.setRooms(roomShown{})
	if s.dashMode == config.DashboardDrawn {
		r.dashPage(s.drawn, s.dashScroll, s.dashAdjust, spotDashArea, "", "")
		r.pressTile(r.palette(s.drawn.Theme))
		r.picturesSettle(r.press.on)
		return
	}
	v := s.dash
	drawn := v.Ready && dashboard.Get().DrawStream(r.dst)
	msg := v.Problem
	if msg == "" && !drawn {
		msg = tr("drawer_connecting")
	}
	if msg == "" {
		return
	}
	lines := r.wrapLines(r.label, msg, spotDashArea.Dx()-40)
	y := r.h/2 - len(lines)*16
	if drawn {
		y = r.h - 90
	}
	for _, line := range lines {
		y += 32
		r.text(r.label, line, (r.w-r.width(r.label, line))/2, y, colDim)
	}
}

// roomMenu is the rooms page's pill: the ring menu, as a long press opens it.
func (d *Display) roomMenu() {
	d.locked(func() { d.openMenu(modeMain, itemDashboard) })
	d.wake()
}
