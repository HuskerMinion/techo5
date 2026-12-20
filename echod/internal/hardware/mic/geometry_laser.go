//go:build dot && cannoli && laser

package mic

import "github.com/HuskerMinion/techo5/echod/internal/lib/array"

// arrayGeometry is where the Echo 4th gen's six microphones are, in meters in the plane of the top seen
// from above, x toward LED segment 0 and bearings clockwise with the segments (lib/array).
//
// PLACEHOLDER, NOT MEASURED. The sphere's six far-field microphones ring its top; their true positions
// (and which UL8 channel sits where, device_laser.go) are not measured yet. This is a regular hexagon of
// 20 mm radius so the array code has a shape to run with; beamforming directions from it are not to be
// trusted. Measure on one unit with cmd/beamcal (white noise a meter out toward each of the 24 LEDs,
// 96 kHz) and replace these six points, as geometry_brownie.go was measured.
var arrayGeometry = array.Geometry{
	{X: 0.020, Y: 0.000},
	{X: 0.010, Y: 0.01732},
	{X: -0.010, Y: 0.01732},
	{X: -0.020, Y: 0.000},
	{X: -0.010, Y: -0.01732},
	{X: 0.010, Y: -0.01732},
}
