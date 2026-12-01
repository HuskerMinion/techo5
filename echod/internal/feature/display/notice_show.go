//go:build !dot && !spot

package display

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
)

// A notification from Home Assistant and the night. By day it lights a dark panel, once, and is drawn
// as soon as it is up. At night it leaves the screen as it is (dark, or the red night clock) and waits
// for the first touch, which is also what wakes the night screen; from then it is drawn as by day.
// What the touch released is kept here, in the Display's own state, so it holds from one frame to the
// next.

// noticeLights lights a dark panel for a notification by day, once per notification: a screen turned
// off while one is up (from Home Assistant, or by an empty room) stays off, as a video's does. At night
// it does not, and the notification is not counted as having lit it. It reports whether the panel is
// on. The frame loop's alone, like videoLit.
func (d *Display) noticeLights(on, night bool) bool {
	n, up := notify.Get().Showing()
	night = night && !n.Critical // a critical one lights the panel at night too
	if !up || night || n.ID == d.notifyLit {
		return on
	}
	d.notifyLit = n.ID
	if !on {
		d.apply(true, d.ceilingOrDefault(), false)
		if n.Critical {
			// Under d.mu: as on the Spot, where it runs on notify's listener.
			d.mu.Lock()
			d.critWoke = n.ID // dark again once it is gone (followCriticalLight)
			d.mu.Unlock()
		}
	}
	return true
}

// noticeID is the id of the notification a touch may be waiting on: the card's, or the picture's caption.
func noticeID() string {
	id := ""
	holding := addonHoldingNow()
	// A picture's is its view's, below: one waiting for a camera somebody is watching to end is not on
	// the screen yet, and a touch on that camera is not for it. While an add-on holds the screen, camera
	// views and ordinary notifications are suppressed, so only a keptOverHeld card can wait for a touch.
	if n, up := notify.Get().Showing(); up && n.Kind == notify.Text && (!holding || keptOverHeld(n)) {
		id = n.ID
	}
	if v, up := home.Get().Camera(); up && !holding && v.Caption != nil && v.Caption.ID != "" {
		id = v.Caption.ID
		if v.OverPlain {
			id = "" // over a camera that was up anyway: not held back (gateCamera), so not waiting for a touch
		}
	}
	return id
}

// gateNotice holds back a notification's card at night until a touch has released it. Released, it
// takes the night screen as an announcement or a reminder does: the red clock gives way to it.
func (d *Display) gateNotice(s *scene, night bool) {
	if !s.showNotification {
		return
	}
	// A critical notification is not held: it rings, and is drawn as by day (notify/buttons.go).
	night = night && !s.notification.Critical
	if len(s.notification.Buttons) > 0 {
		// The night clock's card has no room for buttons: a card with them is held and drawn as by day.
		s.nightInfo = false
	}
	if night && s.nightInfo {
		// Night clock shows Next up and notifications: not held, and not given the day's page. It is
		// drawn on the red clock in the night's palette (render_night_info.go), and tapped away there.
		d.noticeOut(s.notification.ID, false)
		return
	}
	if !d.noticeOut(s.notification.ID, night) {
		s.notification, s.showNotification = notify.Notification{}, false
		return
	}
	s.redClock = false
}

// noticeNight is whether it is night, for the notification's hold.
func noticeNight(now time.Time) bool { return nightNow(now) }
