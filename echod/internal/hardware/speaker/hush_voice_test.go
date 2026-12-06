package speaker

import "testing"

// A hushed reply goes down by the hush, never under voiceHushLeast unless it was lower, never up (#901).
func TestHushedStep(t *testing.T) {
	for _, c := range []struct{ step, hush, want int }{
		{20, 0, 20}, {20, 10, 10}, {8, 10, 2}, {1, 10, 1}, {0, 10, 0}, {12, 10, 2}, {13, 10, 3},
	} {
		if got := hushedStep(c.step, c.hush); got != c.want {
			t.Errorf("hushedStep(%d, %d) = %d, want %d", c.step, c.hush, got, c.want)
		}
	}
}
