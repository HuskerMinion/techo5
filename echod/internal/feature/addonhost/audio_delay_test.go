package addonhost

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// delay_ms counts what the path adds after the ring, not the buffers alone.
func TestAudioDelayCountsWhatFollowsTheRing(t *testing.T) {
	buffers := panelRingFrames*time.Second/speaker.Rate + speaker.OutputLatency
	late := speaker.Get().LateBy()
	if got := audioDelay(); late < speaker.OutputExtra || got != buffers+late {
		t.Fatalf("%v, want %v + %v", got, buffers, late)
	}
}
