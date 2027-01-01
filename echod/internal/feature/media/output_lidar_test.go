//go:build dot && lidar

package media

import (
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// Nothing tells the Echo Plus 2nd gen that a plug is in, so Automatic would be the speaker by another name: it
// is not offered, and a device that has it saved shows the speaker.
func TestTheEchoPlus2HasNoAutomaticOutput(t *testing.T) {
	want := []string{outputSpeaker, outputHeadphone, outputLineIn}
	if got := OutputChoices(); !slices.Equal(got, want) {
		t.Errorf("choices %v, want %v", got, want)
	}
	p := Get()
	if got := p.Output(); got != outputSpeaker {
		t.Errorf("at first the output is %q", got)
	}
	p.applyOutputMode(config.OutputModeAuto)
	if got := p.Output(); got != outputSpeaker {
		t.Errorf("automatic, saved, is shown as %q", got)
	}
	if !p.EQAvailable() {
		t.Error("Speaker EQ is not offered, though the board has a tuning")
	}
}
