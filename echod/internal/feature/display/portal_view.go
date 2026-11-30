//go:build !dot

package display

import (
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/portal"
)

// The sign-in pages' state, the same on the Show (portal_page.go) and the Spot (portal_spot.go): which
// page is up for a frame, the notice put away for a finding, and whether a hotspot's page keeps the screen.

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

// portalMAC is the device's Wi-Fi address for the pages, or a question mark while it is not known.
func portalMAC(mac string) string {
	if mac == "" {
		return "?"
	}
	return mac
}
