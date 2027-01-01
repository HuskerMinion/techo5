package sendspin

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// Every step survives the trip to the server and back (#1121: Music Assistant put back the 16 it was told
// for step 5, and the device took it as step 4).
func TestVolumeStepsRoundTrip(t *testing.T) {
	for s := 0; s <= speaker.VolumeSteps; s++ {
		if got := percentToStep(stepToPercent(s)); got != s {
			t.Errorf("step %d went out as %d%% and came back as step %d", s, stepToPercent(s), got)
		}
	}
	for _, c := range []struct{ in, want int }{{-5, 0}, {0, 0}, {100, speaker.VolumeSteps}, {150, speaker.VolumeSteps}} {
		if got := percentToStep(c.in); got != c.want {
			t.Errorf("percentToStep(%d) = %d, want %d", c.in, got, c.want)
		}
	}
}
