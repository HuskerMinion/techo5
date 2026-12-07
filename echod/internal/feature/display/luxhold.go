//go:build !dot

package display

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/ambient"
)

// roomLux reads the ambient light sensor's latest value; a variable so tests can drive relight with
// a controlled room brightness.
var roomLux = func() (float64, bool) {
	lux, _, ok := ambient.Get().Current()
	return lux, ok
}

// dimHold is how long the room has to stay darker before auto-brightness follows it down. A hand
// reaching for the screen shades the light sensor beside it, and a panel that dimmed under every reach
// was noticed each time (D926). A brighter room is followed at once.
const dimHold = 3 * time.Second

// luxHold is the room's light as auto-brightness goes by it: a brighter reading is taken at once, a
// darker one only after it has lasted dimHold.
type luxHold struct {
	shown      float64
	lowerSince time.Time // when the readings first went under shown; zero while they are not
	have       bool
}

// lux takes a reading and gives the light to go by.
func (h *luxHold) lux(read float64, now time.Time) float64 {
	switch {
	case !h.have || read >= h.shown:
		h.shown, h.lowerSince, h.have = read, time.Time{}, true
	case h.lowerSince.IsZero():
		h.lowerSince = now
	case now.Sub(h.lowerSince) >= dimHold:
		h.shown, h.lowerSince = read, time.Time{}
	}
	return h.shown
}

// waiting is whether a darker reading is being held, so the settle ticker keeps relighting until it is
// taken: the sensor sends nothing more while the room stays as it is.
func (h *luxHold) waiting() bool { return !h.lowerSince.IsZero() }
