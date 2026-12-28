//go:build linux && !dot && !spot && !panel

package btaudio

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Lenovo Smart Clock is fixed off with no switch; a Show 5 keeps the setting.
func TestSecureConnectionsFixedOffOnTheSmartClock(t *testing.T) {
	was := layout.Board
	defer func() { layout.Board = was }()
	for _, c := range []struct {
		board string
		fixed bool
	}{{"sparrow", true}, {"cronos", false}} {
		layout.Board = c.board
		if secureConnFixedOff() != c.fixed || (!layout.OnAndroid() && secureConnHere() == c.fixed) {
			t.Errorf("%s: fixed off %v, offered %v", c.board, secureConnFixedOff(), secureConnHere())
		}
	}
}
