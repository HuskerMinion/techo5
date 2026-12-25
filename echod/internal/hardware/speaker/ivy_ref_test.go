//go:build !dot && !spot && !panel

package speaker

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Smart Display 7's microphones take the software echo reference (mic/ivy.go), so the speaker has to
// send it: with the board missing from the list the canceller ran against silence, and speech in a phone's
// Bluetooth audio went to speech-to-text with nothing taken off it.
func TestIvySendsTheEchoReference(t *testing.T) {
	was := layout.Board
	defer func() { layout.Board = was }()
	layout.Board = "ivy"
	if !softRefHere() {
		t.Fatal("the speaker does not feed the software echo reference on the Smart Display 7")
	}
}
