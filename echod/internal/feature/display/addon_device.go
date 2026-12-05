//go:build !dot

package display

import (
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// addonScreen is the screen as stage 4's device state tells the add-ons granted device.state of it: out,
// dimmed for idleness, or on; and whether the night clock is up.
func (d *Display) addonScreen() (state string, night bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case !d.on:
		state = addonapi.ScreenOff
	case d.idleDimmed:
		state = addonapi.ScreenDim
	default:
		state = addonapi.ScreenOn
	}
	return state, d.on && d.nightGlow
}

// tellAddonScreen has the add-on API read the screen from here.
func (d *Display) tellAddonScreen() { addonhost.SetScreenState(d.addonScreen) }
