//go:build dot && lidar

package speaker

// untunedCurves is empty: the Echo Plus has no tuning read from it yet for a curve to be matched to.
var untunedCurves = map[string][VolumeSteps + 1]float64{}
