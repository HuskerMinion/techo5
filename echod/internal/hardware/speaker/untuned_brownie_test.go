//go:build dot && cannoli && brownie && !laser

package speaker

// untunedCurves are the curves a tuning's firstCurves were matched to with no tuning in the way: the
// Echo Dot 4th gen's is Fire OS's own for the board, tuned or not.
var untunedCurves = map[string][VolumeSteps + 1]float64{"cannoli": brownieCurve}
