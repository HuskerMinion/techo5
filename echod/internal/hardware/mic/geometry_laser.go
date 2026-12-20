//go:build dot && cannoli && laser

package mic

import "github.com/HuskerMinion/techo5/echod/internal/lib/array"

// arrayGeometry is where the Echo 4th gen's six microphones are, in meters in the plane of the top seen
// from above, x toward LED segment 0 and bearings clockwise with the segments (lib/array).
//
// MEASURED 2026-12-20 by a rotation sweep (not cmd/beamcal): pink noise 80 Hz-16 kHz from a single
// (right-channel-only) laptop speaker a short distance out, level with the ring, while the unit was
// turned steadily through full revolutions; captured raw on UL8 (arecord -c 8 -r 96000). Each mic's
// loudness modulates once per revolution and the FUNDAMENTAL PHASE of that modulation is its azimuth,
// which is immune to per-mic sensitivity (GCC-PHAT TDOA is not usable here: the sphere body shadows the
// far mics and the correlator locks onto reflections). Confirmed four ways (fast spin, slow spin,
// discrete known-angle levels, DRE/AGC ruled out). Radius 65 mm and the plane (z=0) are from Fire OS
// (/vendor/etc/audio-algorithms/AFE.cfg, "Name":"Laser","Num Mics":6).
//
// The array is NOT a regular hexagon: the six mics sit in TWO ARCS OF THREE ~180 deg apart, grouped by
// ADC (codec A = mic0..2 on one arc, codec B = mic3..5 on the opposite arc), each arc ~40-50 deg wide
// with ~137 deg gaps between them; the ring order follows the UL8 slot order. The RELATIVE shape below
// is good to ~10 deg (hand rotation was uneven; a mechanical turntable would tighten it). The ABSOLUTE
// rotation offset (tie to LED segment 0) and the chirality are PROVISIONAL until the LED ring is mapped
// -- so localized bearings may be rotated and/or mirrored from true until then, but inter-mic distances
// (hence beam sharpness and relative separation) are correct. CenterMic (device_laser.go) = mic0.
var arrayGeometry = array.Geometry{
	{X: 0.0650, Y: 0.0000},  // mic0  codec A  az   0 deg  (UL8 slot 0)
	{X: 0.0609, Y: 0.0227},  // mic1  codec A  az  20 deg  (UL8 slot 1)
	{X: 0.0522, Y: 0.0387},  // mic2  codec A  az  37 deg  (UL8 slot 2)
	{X: -0.0647, Y: 0.0061}, // mic3  codec B  az 175 deg  (UL8 slot 3)
	{X: -0.0600, Y: -0.0249}, // mic4  codec B  az 203 deg  (UL8 slot 4)
	{X: -0.0473, Y: -0.0446}, // mic5  codec B  az 223 deg  (UL8 slot 5)
}
