//go:build dot && cannoli && laser

package speaker

// untunedCurves are the curves a tuning's firstCurves were matched to with no tuning in the way, as on
// the Echo Dot 4th gen (untuned_brownie_test.go): the Echo 4th gen (laser) shares that board's curve
// (paths_laser.go, brownieCurve) until its own is measured.
var untunedCurves = map[string][VolumeSteps + 1]float64{"cannoli": brownieCurve}
