package mic

import "testing"

// A canceller nobody gave a board's levels to measures a voice against the generic ones, as every
// canceller did before any board had its own (#948): the numbers are pinned here so a change to them
// shows.
func TestACancellerWithoutBoardLevelsKeepsTheGenericOnes(t *testing.T) {
	want := nearLevels{
		minMS:      1.6e-6 * 32768 * 32768, // -58 dBFS
		minFloorMS: 4e-7 * 32768 * 32768,   // -64 dBFS
		overRef:    1000,                   // +30 dB
	}
	if genericNear != want {
		t.Errorf("generic levels: got %+v, want %+v", genericNear, want)
	}
	if got := (&canceller{}).levels(); got != want {
		t.Errorf("a canceller with no levels set: got %+v, want %+v", got, want)
	}
	if got := newCanceller().levels(); got != want {
		t.Errorf("newCanceller: got %+v, want %+v", got, want)
	}
	if want.echoOverRef != 0 || want.ownSpeaker {
		t.Errorf("generic levels carry a board's echo bar: %+v", want)
	}
}
