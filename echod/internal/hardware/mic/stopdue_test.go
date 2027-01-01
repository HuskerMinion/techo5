package mic

import (
	"testing"
	"time"
)

// Android's audio service is stopped for the capture device once an hour at most, however often the
// start is tried.
func TestAndroidsAudioIsStoppedOnceAnHour(t *testing.T) {
	s, at, stops := New(), time.Unix(1000, 0), 0
	for range 240 { // two hours of tries
		if s.stopDue(at) {
			stops++
		}
		at = at.Add(30 * time.Second)
	}
	if stops != 2 {
		t.Fatalf("stopped %d times in two hours, want 2", stops)
	}
}
