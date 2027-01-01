//go:build !dot && !spot && !panel

package speaker

import "testing"

// The Smart Display's curve is quieter only at the bottom: it rises every step and joins the common
// curve at step 10.
func TestAmberSpeakerCurve(t *testing.T) {
	c := amberSpeakerCurve
	if c[0] > mute || c[1] != -60 {
		t.Errorf("bottom = %v, %v", c[0], c[1])
	}
	for i := 2; i <= VolumeSteps; i++ {
		if c[i] <= c[i-1] {
			t.Errorf("step %d = %v, not above step %d = %v", i, c[i], i-1, c[i-1])
		}
	}
	common := volumeCurves[OutputHeadphone]
	for i := 10; i <= VolumeSteps; i++ {
		if c[i] != common[i] {
			t.Errorf("step %d = %v, common curve %v", i, c[i], common[i])
		}
	}
}

// The Smart Display 8 starts with the ThinkSmart View's route and not its amplifier's volume, which is
// the TAS5782M's control: the TAS5825M's volume is Lenovo's table's.
func TestTheSmartDisplayWritesNoAmplifierVolume(t *testing.T) {
	if len(amberInit) != len(thinkSmartRoutes) {
		t.Fatalf("init = %+v", amberInit)
	}
	for _, k := range amberInit {
		if k.name == "Speaker Amp Master Playback Volume" {
			t.Errorf("init writes %+v", k)
		}
	}
}

// What the board's path adds after the card's ring counts in the latency a synchronized stream leads
// by, as it does in the echo reference's stamp: on the Smart Display 8, 56 ms.
func TestTheBoardsOwnDelayIsInLateBy(t *testing.T) {
	var p Player
	if got := p.LateBy(); got != OutputExtra+boardOutputLate {
		t.Errorf("LateBy = %v, want %v", got, OutputExtra+boardOutputLate)
	}
}
