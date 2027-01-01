//go:build dot && cannoli && brownie && !laser

package mic

import "github.com/HuskerMinion/techo5/echod/internal/lib/array"

// arrayGeometry is where the Echo Dot 4th gen's four microphones are, in meters in the plane of the top
// seen from above, x toward LED segment 0 and bearings clockwise with the segments (lib/array).
//
// Fire OS has no codebook giving the shape (its /vendor/etc/audio-algorithms holds Tap_AEC_mic1..4.cfg
// alone), so all of it was measured on one unit (2026-12-05, cmd/beamcal): white noise from a phone a
// meter out toward each of the twelve LEDs, recorded at 96 kHz, one round. The free fit came out as a
// quadrilateral of 15.4, 12.5, 14.7 and 12.6 mm sides with 19.0 and 20.2 mm across; this is the
// rectangle laid on it, 12.2 by 14.9 mm, which explains the arrival differences as well (10.6 µs rms
// against the free fit's 10.5). Leaving any one LED out moves no microphone of the free fit by more
// than 0.4 mm. With the free fit all twelve takes localize within 20 degrees, 8.6 on average.
var arrayGeometry = array.Geometry{
	{X: -0.00064, Y: 0.00961},
	{X: -0.00929, Y: -0.00252},
	{X: 0.00064, Y: -0.00961},
	{X: 0.00929, Y: 0.00252},
}
