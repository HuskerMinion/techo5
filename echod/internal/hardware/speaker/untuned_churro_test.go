//go:build dot && cannoli && churro

package speaker

// untunedCurves is empty: the Echo Pop has no tuning (DriverTuning is off) for a curve to be matched to.
var untunedCurves = map[string][VolumeSteps + 1]float64{}
