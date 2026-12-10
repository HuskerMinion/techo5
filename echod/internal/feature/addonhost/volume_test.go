package addonhost

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

type fakePlayer struct {
	limit    int // CapRaise holds a raise to this step; 0 for no limit
	set      []int
	muteCall []bool
}

func (f *fakePlayer) Set(step int) { f.set = append(f.set, step) }
func (f *fakePlayer) Mute(m bool)  { f.muteCall = append(f.muteCall, m) }
func (f *fakePlayer) CapRaise(to int) int {
	if f.limit > 0 {
		return min(to, f.limit)
	}
	return to
}

func TestSetLevelGoesThroughCapRaise(t *testing.T) {
	for _, c := range []struct{ percent, limit, want int }{
		{0, 0, 0},
		{100, 0, media.VolumeSteps},
		{50, 0, media.VolumeSteps / 2},
		{100, 9, 9}, // quiet hours: a raise is held to the night volume
		{10, 9, 3},  // a lower level is taken
	} {
		f := &fakePlayer{limit: c.limit}
		setLevel(f, c.percent)
		if len(f.set) != 1 || f.set[0] != c.want {
			t.Errorf("percent %d, limit %d: set %v; want [%d]", c.percent, c.limit, f.set, c.want)
		}
		if len(f.muteCall) != 0 {
			t.Errorf("percent %d: a level touched the mute: %v", c.percent, f.muteCall)
		}
	}
}
