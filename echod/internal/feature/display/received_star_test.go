//go:build !dot

package display

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// Only a received track loses the star, and not while Music Assistant says it is the one playing it.
func TestStarless(t *testing.T) {
	for _, c := range []struct{ received, maKnows, want bool }{
		{false, false, false},
		{false, true, false},
		{true, false, true},
		{true, true, false},
	} {
		if got := starless(home.Radio{Received: c.received}, c.maKnows); got != c.want {
			t.Errorf("received %v, Music Assistant knows %v: starless %v", c.received, c.maKnows, got)
		}
	}
}
