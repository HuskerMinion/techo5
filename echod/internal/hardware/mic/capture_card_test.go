package mic

import "testing"

// The capture is found by name on the 2nd gen Show 5 on either kernel, and on the 1st gen Show 5
// and the Echo Spot on 6.18 only; on their 4.9 and every other board the board's own device number is
// used. The kernel flags are passed in, since a test host on a non-4.x kernel would read as mainline.
func TestNamedCaptureCard(t *testing.T) {
	for _, c := range []struct {
		board        string
		spotMainline bool
		want         string
		checkers     bool
	}{
		{"cronos", false, "mt8163cronos", false},
		{"cronos", false, "mt8163cronos", true},
		{"checkers", false, "", false},
		{"checkers", false, "mt8163checkers", true},
		{"rook", true, "mt8163rook", false},
		{"rook", false, "", false},
		{"athena", false, "", false},
		{"biscuit", false, "", false},
	} {
		if got := namedCaptureCard(c.board, c.checkers, c.spotMainline); got != c.want {
			t.Errorf("namedCaptureCard(%q, %v, %v) = %q, want %q", c.board, c.checkers, c.spotMainline, got, c.want)
		}
	}
}
