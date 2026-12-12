package addonhost

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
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

// quietCap is the real player's CapRaise, the night volume and quiet hours from the config, with Set
// recorded instead of driving a speaker. The zero player is at step 0.
type quietCap struct {
	*media.Player
	set []int
}

func (p *quietCap) Set(step int) { p.set = append(p.set, step) }

func TestSetLevelIsHeldToTheNightVolume(t *testing.T) {
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
	h := time.Now().Hour()
	for _, c := range []struct {
		quiet string
		want  int
	}{
		{fmt.Sprintf("%d-%d", h, (h+2)%24), 9},                        // in quiet hours: held
		{fmt.Sprintf("%d-%d", (h+2)%24, (h+4)%24), media.VolumeSteps}, // outside them: taken
	} {
		if err := config.Set().Speaker().NightVolume(9); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Speaker().QuietHours(c.quiet); err != nil {
			t.Fatal(err)
		}
		p := &quietCap{Player: &media.Player{}}
		setLevel(p, 100)
		if len(p.set) != 1 || p.set[0] != c.want {
			t.Errorf("quiet hours %s: set %v; want [%d]", c.quiet, p.set, c.want)
		}
	}
}
