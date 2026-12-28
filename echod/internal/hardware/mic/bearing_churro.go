//go:build churro

package mic

// bearings is false on the Echo Pop: its microphones were never measured, and they are not the Dot 2's
// ring of seven, so the beams would name a direction that means nothing (techo5-dot#219). Facing then
// never knows: Toward Talker glows evenly and Room Compass is a meter.
const bearings = false
