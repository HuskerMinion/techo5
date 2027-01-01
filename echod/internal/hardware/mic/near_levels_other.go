//go:build !dot || donut || cannoli || lidar || iris || octave

package mic

// boardNear is the near-voice levels of every board but the Echo Dot 2 (near_levels_dot.go): the generic ones, which the Echo Shows, the Spot and the Echo Dot 3rd gen were
// measured with (nearMinMS, nearMinFloorMS, nearOverRef), and which the Echo Dot 4th and 5th gen, the
// Echo Input, the ThinkSmart and the Panel keep for want of a measurement that says otherwise. They
// were never tied to the analog gain, and stay as they are at every gain.
func boardNear(gainDB int) nearLevels { return genericNear }
