//go:build !dot

package display

import "testing"

// followSteps stands in for the followed player's volume: each step asked for is kept, and the level
// it reports is level, or none when the page has no followed player that takes one.
func followSteps(t *testing.T, level float64, ok bool) *[]int {
	t.Helper()
	asked := []int{}
	was := followVolumeStep
	followVolumeStep = func(step int) (float64, bool) {
		asked = append(asked, step)
		return level, ok
	}
	t.Cleanup(func() { followVolumeStep = was })
	return &asked
}
