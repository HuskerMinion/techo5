package speaker

import "testing"

// testTonePeak is the peak cap tone() renders with, set by withTonePeakCap: the cap's own math
// (toneCapped). Which cap a sound takes on a board is Player.toneCapAt's, tested apart.
var testTonePeak float64

// halfTone is the cap the math tests hold tones to: half the feedback tones' level.
const halfTone = toneLevel / 2

func withTonePeakCap(t *testing.T, limit float64) {
	t.Helper()
	was := testTonePeak
	testTonePeak = limit
	t.Cleanup(func() { testTonePeak = was })
}

// withToneCeilingStep selects a board whose tone ceiling is a feedback tone's level at step (0: none).
func withToneCeilingStep(t *testing.T, step int) {
	t.Helper()
	was := toneCeilingStep
	toneCeilingStep = func() int { return step }
	t.Cleanup(func() { toneCeilingStep = was })
}

func tone(n Note, level float64) []int16 { return toneCapped(n, level, testTonePeak) }
