//go:build dot && !donut && !cannoli && !lidar && !iris

package mic

import (
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/echoref"
)

// The Echo 2nd gen's (radar) loopback, ch7 and ch8, is not only what the speaker plays: it carries the
// room as well, the microphones about 20 dB down, all the time, nothing playing included. Measured on a
// unit 2026-12-06 (techo5#901): during a reply at volume 10 the echo at the microphones was about 17 dB
// over the loopback, close to the room's own leak into it, so the filter that removed the echo removed
// whoever was talking with it. Replayed offline it took 16.6 dB off the reply and 8 dB off the quiet room
// between its words, and a "stop" said at a normal voice over the reply scored 0.11 against a 0.6
// cutoff. Shouted, as the issue's reporter had to, it got through.
//
// So the Echo 2nd gen takes the software reference made from what the speaker sent (lib/echoref), as
// the Echo Shows whose loopback folds do (softref_cronos.go): it has no room in it to learn. The Echo
// Dot 2nd gen (biscuit) shares this build and keeps its loopback, not measured to need this.

// withSoftRef is c, with the software reference in place of its loopback on the Echo 2nd gen.
func withSoftRef(c capture) capture {
	d, ok := c.(delayedCapture)
	if !layout.Radar() || !ok || Refs != 2 {
		return c
	}
	echoref.Use(true)
	echoref.Rejoin()
	return &softRefCapture{delayedCapture: d, clock: echoref.NewClock(Rate)}
}
