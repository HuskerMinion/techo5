//go:build dot && cannoli && brownie

package speaker

// untunedCurves is empty: the Echo Dot 4th gen plays untuned (DriverTuning off, paths_brownie.go), so
// no tuning's firstCurves were matched to a curve here.
var untunedCurves = map[string][VolumeSteps + 1]float64{}
