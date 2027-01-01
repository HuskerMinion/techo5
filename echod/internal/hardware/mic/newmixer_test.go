package mic

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// A mixing this board does not have runs the board's default, and is said to be the default: the
// select never names one mixing while another runs.
func TestAMixingThisBoardLacksRunsAndIsNamedTheDefault(t *testing.T) {
	got, name := NewMixer("not-a-mixing")
	if name != config.DefaultMixing {
		t.Fatalf("fell back to %q, want the default %q", name, config.DefaultMixing)
	}
	want, _ := NewMixer(config.DefaultMixing)
	if gt, wt := typeName(got), typeName(want); gt != wt {
		t.Fatalf("the fallback runs %s, but %q is %s", gt, name, wt)
	}
}

func typeName(m Mixer) string {
	switch m.(type) {
	case Center:
		return "Center"
	case Average:
		return "Average"
	}
	return "other"
}
