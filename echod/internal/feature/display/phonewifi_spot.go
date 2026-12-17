//go:build spot

package display

import (
	"github.com/HuskerMinion/techo5/echod/internal/feature/improv"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// openPhoneWifi puts the page up over whatever asked for it and starts the offer.
func (d *Display) openPhoneWifi() {
	improv.Open()
	st := improv.Now()
	d.mu.Lock()
	d.phoneWifi = &st
	d.mu.Unlock()
	d.wake()
}

// phoneWifiChanged follows the offer: the page goes when the offer ends by itself.
func (d *Display) phoneWifiChanged() {
	st := improv.Now()
	d.mu.Lock()
	up := d.phoneWifi != nil
	if up {
		d.phoneWifi = &st
		if st.Phase == improv.Off {
			d.phoneWifi = nil
		}
	}
	d.mu.Unlock()
	if up {
		d.wake()
	}
}

func (d *Display) phoneWifiView() *improv.Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.phoneWifi
}

// phoneWifiGesture is a finger on the page, which takes every finger while it is up. It reports whether
// the page was up.
func (d *Display) phoneWifiGesture(g touch.Gesture) bool {
	if d.phoneWifiView() == nil {
		return false
	}
	// The same pill the sign-in page's answers are (portalPillSpot), and a finger's margin round it.
	if g.Kind != touch.Tap || g.Y < askYesY-40 || g.Y > askYesY+40 {
		return true
	}
	d.mu.Lock()
	d.phoneWifi = nil
	d.mu.Unlock()
	improv.Close()
	d.wake()
	return true
}

func (r *roundRenderer) phoneWifiFace(st improv.Status) {
	say, note, button := phoneWifiWords(st)
	// The note is one line here; while a network is being joined, or did not, it takes the place of
	// how to send one, to be read in full.
	if st.Phase == improv.Joining || st.Phase == improv.Failed {
		say, note = note, ""
	}
	// Identify: a ring round the rim, blinking.
	if st.Lit {
		const width = 14
		outer, inner := center*center, (center-width)*(center-width)
		for y := range side {
			for x := range side {
				if d := (x-center)*(x-center) + (y-center)*(y-center); d <= outer && d >= inner {
					r.dst.Set(x, y, amber)
				}
			}
		}
	}
	y := r.portalWordsSpot(tr("ui_improv_title"), say, 118)
	r.portalNoteSpot(note, y+8, askYesY-36)
	r.portalPillSpot(askYesY, button, btnSecondary)
}
