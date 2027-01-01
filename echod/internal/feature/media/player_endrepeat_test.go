package media

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
)

// A held volume button goes quiet at the end of the range: its repeats there are let go by, while a
// press there, and a repeat that can still move, act as before.
func TestEndRepeat(t *testing.T) {
	ev := func(n buttons.Name, k buttons.Kind) buttons.Event { return buttons.Event{Name: n, Kind: k} }
	for _, c := range []struct {
		e    buttons.Event
		step int
		want bool
	}{
		{ev(buttons.VolumeUp, buttons.Repeat), VolumeSteps, true},
		{ev(buttons.VolumeUp, buttons.Repeat), VolumeSteps - 1, false},
		{ev(buttons.VolumeUp, buttons.Tap), VolumeSteps, false},
		{ev(buttons.VolumeDown, buttons.Repeat), 0, true},
		{ev(buttons.VolumeDown, buttons.Repeat), 1, false},
		{ev(buttons.VolumeDown, buttons.Tap), 0, false},
		{ev(buttons.VolumeDown, buttons.Repeat), VolumeSteps, false},
		{ev(buttons.VolumeUp, buttons.Repeat), 0, false},
	} {
		if got := endRepeat(c.e, c.step); got != c.want {
			t.Errorf("endRepeat(%v, %d) = %v, want %v", c.e, c.step, got, c.want)
		}
	}
}
