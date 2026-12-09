//go:build dot && cannoli && brownie

package speaker

import "testing"

// Without the unit's file the Echo Dot 4th gen chooses its volume EQ by its own row's levels, not the
// Echo Dot 5th gen's: step 15 is level 61, the bucket up to 70.
func TestTheDot4HasBuiltInLevels(t *testing.T) { builtInLevelsAre(t, 0.61) }
