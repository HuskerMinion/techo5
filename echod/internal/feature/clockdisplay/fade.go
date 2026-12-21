package clockdisplay

import (
	"math"
	"time"
)

const (
	// fadeTime is how long the readout takes to go from one level to the next. It is luxEvery, so with
	// adaptive brightness on, the change one reading of the room asks for has been made by the next, and
	// a room growing darker dims the readout smoothly rather than a step a reading.
	fadeTime = luxEvery

	// fadeTick is how often the readout is written while it fades.
	fadeTick = 40 * time.Millisecond
)

// fade takes the readout from one level to the next over fadeTime, evenly in how bright it looks, so the
// room's light, quiet hours or the brightness set change it gradually rather than in a jump.
type fade struct {
	on       bool      // a level has been shown, so a change fades from it
	target   byte      // the level faded to
	from, to float64   // how bright the readout looks at the start and the end
	at       time.Time // when the fade started
}

// looks is how bright the readout looks at a level, from 0 to 1.
func looks(v byte) float64 { return math.Pow(float64(v)/255, 1/adaptiveGamma) }

// level is the level to write at now on the way to target, and whether the fade is still going. jump
// skips the fade, for a readout showing something ringing.
func (f *fade) level(target byte, now time.Time, jump bool) (byte, bool) {
	if jump || !f.on || now.Before(f.at) {
		*f = fade{on: true, target: target, from: looks(target), to: looks(target), at: now}
		return target, false
	}
	if target != f.target {
		*f = fade{on: true, target: target, from: f.looksAt(now), to: looks(target), at: now}
	}
	gone := now.Sub(f.at)
	if gone >= fadeTime || f.from == f.to {
		return f.target, false
	}
	return byte(math.Round(255 * math.Pow(f.looksAt(now), adaptiveGamma))), true
}

// looksAt is how bright the readout looks at now, partway through the fade.
func (f *fade) looksAt(now time.Time) float64 {
	share := min(float64(now.Sub(f.at))/float64(fadeTime), 1)
	return f.from + (f.to-f.from)*share
}
