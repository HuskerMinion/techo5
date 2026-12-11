//go:build spot

package mic

import "testing"

// The Spot's loopback is in the microphones' frame, ahead of the codec: silent is a silent speaker.
func TestSpotReferenceFollowsTheSpeaker(t *testing.T) {
	if !boardReferenceFollows() {
		t.Error("the Spot's loopback does not count as following its speaker")
	}
}
