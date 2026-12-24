//go:build spot

package display

import (
	"log/slog"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// clockTapsHere are the Tap on the clock choices the Spot offers: Assist, Dashboard and Nothing. The
// deck is the Show's; a Deck shared from a Show reads here as Assist, and a tap starts a turn.
var clockTapsHere = clockTaps[:3]

// clockTapSel is the Tap on the clock setting in Home Assistant.
func (d *Display) clockTapSel() *esphome.Select { return d.clockTap }

// clockTapTaken is a tap on the idle clock face as Tap on the clock says: true when it put the
// dashboard up or did nothing, false for the voice turn a tap has always started here (Assist, the
// default). With no dashboard set up, a tap meant for one starts a turn, as on the Show.
func (d *Display) clockTapTaken() bool {
	switch config.Get().Screen.ClockTap {
	case "nothing":
		return true
	case "dashboard":
		return d.openDashboardSpot()
	}
	return false
}

// clockTapped is a tap on the clock itself, or beside the blocks of an add-on's home face: a voice turn,
// unless Tap on the clock says the dashboard or nothing. A turn under way (idle false) still takes the
// tap either way, as the way to stop or answer it, and the ring menu stays a hold away.
func (d *Display) clockTapped(idle bool) {
	// The network wanting a sign-in, its notice put away: the clock brings it back (portal_spot.go).
	if idle && portalNoticeAgain() {
		d.wake()
		return
	}
	if idle && d.clockTapTaken() {
		return
	}
	tapStartsTurn()
}

// faceTapped is a tap beside the blocks of an add-on's home face.
func (d *Display) faceTapped(touch.Gesture) {
	d.mu.Lock()
	idle := d.pageIdleLocked()
	d.mu.Unlock()
	d.clockTapped(idle)
}

// openDashboardSpot puts the dashboard up, if there is one to put up: the menu's Dashboard item from
// the clock.
func (d *Display) openDashboardSpot() bool {
	if dashboard.Get().Mode() == config.DashboardOff {
		return false
	}
	d.mu.Lock()
	up := d.dashShowing
	d.mu.Unlock()
	if !up {
		d.toggleDashboard()
	}
	slog.Info("screen: dashboard by a tap on the clock")
	return true
}
