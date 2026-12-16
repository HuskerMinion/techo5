//go:build !dot && !panel

package touch

import "testing"

// The mainline Goodix name is tried on the 2nd gen Show 5 and the Echo Spot, and on no other board.
func TestGoodixFallbackBoards(t *testing.T) {
	for board, want := range map[string]bool{"cronos": true, "rook": true, "athena": false, "biscuit": false} {
		if got := goodixFallback(board); got != want {
			t.Errorf("goodixFallback(%q) = %v, want %v", board, got, want)
		}
	}
}
