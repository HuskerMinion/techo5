package mic

import "testing"

// The capture is found by name on the 2nd gen Show 5 on either kernel, and on the 1st gen Show 5,
// the 1st gen Show 8 and the Echo Spot on 6.18 only; on their 4.9 and every other board the board's own device number is
// used. The kernel flags are passed in, since a test host on a non-4.x kernel would read as mainline.
func TestNamedCaptureCard(t *testing.T) {
	for _, c := range []struct {
		board        string
		spotMainline bool
		want         string
		checkers     bool
		crown        bool
	}{
		{"cronos", false, "mt8163cronos", false, false},
		{"cronos", false, "mt8163cronos", true, true},
		{"checkers", false, "", false, true},
		{"checkers", false, "mt8163checkers", true, false},
		{"rook", true, "mt8163rook", false, false},
		{"rook", false, "", false, true},
		{"crown", false, "mt8163crown", false, true},
		{"crown", true, "", true, false},
		{"athena", false, "", false, true},
		{"biscuit", false, "", false, false},
	} {
		if got := namedCaptureCard(c.board, c.checkers, c.spotMainline, c.crown); got != c.want {
			t.Errorf("namedCaptureCard(%q, %v, %v, %v) = %q, want %q", c.board, c.checkers, c.spotMainline, c.crown, got, c.want)
		}
	}
}
