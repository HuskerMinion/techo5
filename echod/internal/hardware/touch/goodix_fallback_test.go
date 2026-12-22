//go:build !dot && !panel

package touch

import "testing"

// The mainline Goodix name is tried on the 2nd gen Show 5, on the 1st gen Show 5 and the Echo Spot only
// on 6.18, and on no other board.
func TestGoodixFallbackBoards(t *testing.T) {
	for _, c := range []struct {
		board        string
		spotMainline bool
		want         bool
		checkers     bool
	}{
		{"cronos", false, true, false},
		{"cronos", false, true, true},
		{"checkers", false, false, false}, // a 1st gen Show 5 on 4.9 keeps exactly the vendor name
		{"checkers", false, true, true},
		{"rook", true, true, false},
		{"rook", false, false, false}, // a Spot on 4.9 keeps exactly the vendor name
		{"athena", false, false, false},
		{"biscuit", false, false, false},
	} {
		if got := goodixFallback(c.board, c.checkers, c.spotMainline); got != c.want {
			t.Errorf("goodixFallback(%q, %v, %v) = %v, want %v", c.board, c.checkers, c.spotMainline, got, c.want)
		}
	}
}
