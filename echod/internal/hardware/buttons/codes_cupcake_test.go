//go:build dot

package buttons

import "testing"

// The Echo Input has the action and mute buttons only; the Dots keep their four.
func TestTheEchoInputHasNoVolumeKeys(t *testing.T) {
	in := boardCodes(true, false)
	if len(in) != 2 || in[138] != Action || in[113] != Mute {
		t.Errorf("Echo Input codes %v, want action (138) and mute (113)", in)
	}
	dot := boardCodes(false, false)
	if len(dot) != 4 || dot[114] != VolumeDown || dot[115] != VolumeUp {
		t.Errorf("Dot codes %v, want the four buttons", dot)
	}
}

// The Echo Pop has the mute and the two volume keys, and no action button.
func TestTheEchoPopHasNoActionButton(t *testing.T) {
	pop := boardCodes(false, true)
	if len(pop) != 3 || pop[113] != Mute || pop[114] != VolumeDown || pop[115] != VolumeUp {
		t.Errorf("Echo Pop codes %v, want mute (113), volume down (114) and volume up (115)", pop)
	}
	for _, n := range pop {
		if n == Action {
			t.Error("the Echo Pop's codes name an action button")
		}
	}
}
