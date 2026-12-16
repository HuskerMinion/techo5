//go:build !dot && !panel

package touch

import "testing"

// The mainline Goodix name is tried on the 2nd gen Show 5, on the Echo Spot only on 6.18, and on no other board.
func TestGoodixFallbackBoards(t *testing.T) {
	for _, c := range []struct {
		board        string
		spotMainline bool
		want         bool
	}{
		{"cronos", false, true},
		{"rook", true, true},
		{"rook", false, false}, // a Spot on 4.9 keeps exactly the vendor name
		{"athena", false, false},
		{"biscuit", false, false},
	} {
		if got := goodixFallback(c.board, c.spotMainline); got != c.want {
			t.Errorf("goodixFallback(%q, %v) = %v, want %v", c.board, c.spotMainline, got, c.want)
		}
	}
}
