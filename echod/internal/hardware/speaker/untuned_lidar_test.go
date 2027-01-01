//go:build dot && lidar

package speaker

// untunedCurves is empty: the Echo Plus has no firstCurves, which are what an untuned curve is held against.
var untunedCurves = map[string][VolumeSteps + 1]float64{}
