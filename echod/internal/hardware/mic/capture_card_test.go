package mic

import "testing"

// The capture is found by name on the 2nd gen Show 5 on either kernel and on the Echo Spot on 6.18
// only; on the Spot's 4.9 and every other board the board's own device number is used. The Spot's
// flag is passed in, since a test host on a non-4.x kernel would read as mainline.
func TestNamedCaptureCard(t *testing.T) {
	for _, c := range []struct {
		board        string
		spotMainline bool
		want         string
	}{
		{"cronos", false, "mt8163cronos"},
		{"rook", true, "mt8163rook"},
		{"rook", false, ""},
		{"athena", false, ""},
		{"biscuit", false, ""},
	} {
		if got := namedCaptureCard(c.board, c.spotMainline); got != c.want {
			t.Errorf("namedCaptureCard(%q, %v) = %q, want %q", c.board, c.spotMainline, got, c.want)
		}
	}
}
