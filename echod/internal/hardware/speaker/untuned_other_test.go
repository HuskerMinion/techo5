//go:build !dot || donut || iris || octave

package speaker

// untunedCurves are the curves a tuning's firstCurves were matched to with no tuning in the way: none
// on these boards, whose curves were matched to the tuning with the volume behind it, or are the unit's
// own (the Echo Dot 3's, paths_donut.go).
var untunedCurves = map[string][VolumeSteps + 1]float64{}
