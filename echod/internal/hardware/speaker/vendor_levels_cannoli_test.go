//go:build dot && cannoli

package speaker

import "testing"

// builtInLevelsAre checks a board's built-in levels for the cannoli set: from 0 to full, rising every
// step, and step 15 at the level given.
func builtInLevelsAre(t *testing.T, at15 float64) {
	t.Helper()
	level, ok := builtinLevel("cannoli")
	if !ok {
		t.Fatal("no built-in levels")
	}
	if level[0] != 0 || level[15] != at15 || level[VolumeSteps] != 1 {
		t.Errorf("steps 0, 15 and the top at levels %g, %g and %g", level[0], level[15], level[VolumeSteps])
	}
	for s := 1; s <= VolumeSteps; s++ {
		if level[s] <= level[s-1] {
			t.Errorf("step %d at level %g, not above step %d's %g", s, level[s], s-1, level[s-1])
		}
	}
	if _, ok := builtinLevel("dot"); ok {
		t.Error("the Dot's tuning has built-in levels")
	}
}
