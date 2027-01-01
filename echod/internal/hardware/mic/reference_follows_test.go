package mic

import "testing"

// A silent reference is taken for a silent speaker only with a canceller that is switched on: with none,
// or with it off, it never runs whatever plays, so the far end of a call counts as audible as before
// (#948). Switched on, the board decides (boardReferenceFollows).
func TestReferenceFollowsSpeakerNeedsTheCancellerOn(t *testing.T) {
	var none *Source
	if none.ReferenceFollowsSpeaker() {
		t.Error("no microphone source: the reference follows the speaker")
	}
	if (&Source{}).ReferenceFollowsSpeaker() {
		t.Error("no canceller: the reference follows the speaker")
	}
	s := &Source{cancel: newCanceller()}
	if s.ReferenceFollowsSpeaker() {
		t.Error("canceller switched off: the reference follows the speaker")
	}
	s.SetCanceling(true)
	if got, want := s.ReferenceFollowsSpeaker(), boardReferenceFollows(); got != want {
		t.Errorf("canceller switched on: got %v, want the board's %v", got, want)
	}
	s.SetCanceling(false)
	if s.ReferenceFollowsSpeaker() {
		t.Error("canceller switched off again: the reference follows the speaker")
	}
}
