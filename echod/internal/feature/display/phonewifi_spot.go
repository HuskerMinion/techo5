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
	st := d.phoneWifiView()
	if st == nil {
		return false
	}
	if g.Kind != touch.Tap {
		return true
	}
	// The same pills the sign-in page's answers are (portalPillSpot), and a finger's margin round them.
	on := func(cy int) bool { return g.Y >= cy-30 && g.Y <= cy+30 }
	switch {
	case on(askYesY):
		d.mu.Lock()
		d.phoneWifi = nil
		d.mu.Unlock()
		improv.Close()
		d.wake()
	}
	return true
}

func (r *roundRenderer) phoneWifiFace(st improv.Status) {
	say, note, button := phoneWifiWords(st)
	// The note is one line here; while a network is being joined, or did not, and once joined, it takes the place of what was said, to be read in full.
	if st.Phase == improv.Joining || st.Phase == improv.Failed || st.Phase == improv.Joined {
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
	r.portalNoteSpot(note, y+8, askNoY-36)
	r.portalPillSpot(askYesY, button, btnSecondary)
}
