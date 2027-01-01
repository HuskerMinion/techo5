package media

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// Home Assistant gets Bass and Treble only from a board where they do something (#1339).
func TestToneEntitiesOnlyWhereTheyWork(t *testing.T) {
	was := speaker.ToneAvailable
	t.Cleanup(func() { speaker.ToneAvailable = was })
	p := Get()
	for _, there := range []bool{true, false} {
		speaker.ToneAvailable = func() bool { return there }
		bass, treble := false, false
		for _, e := range p.Entities() {
			bass = bass || e == p.bass
			treble = treble || e == p.treble
		}
		if bass != there || treble != there {
			t.Errorf("tone works %v: bass listed %v, treble listed %v", there, bass, treble)
		}
	}
}
