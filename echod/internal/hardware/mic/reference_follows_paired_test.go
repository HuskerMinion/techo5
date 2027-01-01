//go:build (!dot && !spot && !panel) || donut || cannoli || lidar

package mic

import "testing"

// A paired capture's reference follows the speaker only while it is the card's own copy of the playback
// (pairedHardRef): with the software reference, or none, an idle canceller is no silent speaker.
func TestPairedReferenceFollowsTheSpeakerOnlyFromTheCard(t *testing.T) {
	was := pairedHardRef.Load()
	defer pairedHardRef.Store(was)

	pairedHardRef.Store(false)
	if boardReferenceFollows() {
		t.Error("no reference from the card, and it counts as following the speaker")
	}
	pairedHardRef.Store(true)
	if got, want := boardReferenceFollows(), pairedFollowsWithCardRef(); got != want {
		t.Errorf("the card's reference: got %v, want %v", got, want)
	}
}
