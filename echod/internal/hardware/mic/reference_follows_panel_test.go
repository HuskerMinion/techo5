//go:build panel

package mic

import "testing"

// A panel's reference is silent until the app feeds it, so an idle canceller there is no silent speaker.
func TestPanelReferenceDoesNotFollowTheSpeaker(t *testing.T) {
	if boardReferenceFollows() {
		t.Error("the panel's reference counts as following its speaker")
	}
	s := &Source{cancel: newCanceller()}
	s.SetCanceling(true)
	if s.ReferenceFollowsSpeaker() {
		t.Error("the panel's reference counts as following its speaker with the canceller on")
	}
}
