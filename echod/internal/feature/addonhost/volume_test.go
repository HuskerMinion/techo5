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
	step     int
	muted    bool
	set      []int
	muteCall []bool
	saved    chan int // told the step of each save
}

func (f *fakePlayer) SetUnsaved(step int) { f.set, f.step = append(f.set, step), step }
func (f *fakePlayer) SaveVolume()         { f.saved <- f.step }
func (f *fakePlayer) Mute(m bool)         { f.muteCall, f.muted = append(f.muteCall, m), m }
func (f *fakePlayer) Volume() int         { return f.step }
func (f *fakePlayer) Muted() bool         { return f.muted }
func (f *fakePlayer) CapRaise(to int) int {
	if f.limit > 0 {
		return min(to, f.limit)
	}
	return to
}

// sinkFor is the sink on p, saving after the given time.
func sinkFor(p player, after time.Duration) *speakerVolume {
	return &speakerVolume{player: func() player { return p }, after: after}
}

func TestSetLevelGoesThroughCapRaise(t *testing.T) {
	for _, c := range []struct{ percent, limit, want int }{
		{0, 0, 0},
		{100, 0, media.VolumeSteps},
		{50, 0, media.VolumeSteps / 2},
		{100, 9, 9}, // quiet hours: a raise is held to the night volume
		{10, 9, 3},  // a lower level is taken
	} {
		f := &fakePlayer{limit: c.limit, step: 5} // a step none of the cases ask for
		s := sinkFor(f, time.Hour)
		s.SetLevel(c.percent)
		if len(f.set) != 1 || f.set[0] != c.want {
			t.Errorf("percent %d, limit %d: set %v; want [%d]", c.percent, c.limit, f.set, c.want)
		}
		if len(f.muteCall) != 0 {
			t.Errorf("percent %d: a level touched the mute: %v", c.percent, f.muteCall)
		}
	}
}

// What the player already has is not set again: no save to flash, no ring, no overlay.
func TestSetLevelAndMutedSkipWhatIsAlreadyThere(t *testing.T) {
	f := &fakePlayer{step: media.VolumeSteps / 2}
	s := sinkFor(f, time.Hour)
	s.SetLevel(50)
	s.SetLevel(51) // the same step, rounded down
	s.SetMuted(false)
	if len(f.set) != 0 || len(f.muteCall) != 0 || s.pending != nil {
		t.Errorf("nothing changes: set %v, mute %v", f.set, f.muteCall)
	}
	// In quiet hours a raise held to where the device already is changes nothing either.
	f.limit = f.step
	s.SetLevel(100)
	if len(f.set) != 0 {
		t.Errorf("a raise held to the current step: set %v", f.set)
	}
	s.SetMuted(true)
	s.SetMuted(true)
	if len(f.muteCall) != 1 || !f.muteCall[0] {
		t.Errorf("mute calls %v, want [true]", f.muteCall)
	}
}

// quietCap is the real player's CapRaise, the night volume and quiet hours from the config, with Set
// recorded instead of driving a speaker. The zero player is at step 0.
type quietCap struct {
	*media.Player
	set []int
}

func (p *quietCap) SetUnsaved(step int) { p.set = append(p.set, step) }
func (p *quietCap) SaveVolume()         {}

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
		sinkFor(p, time.Hour).SetLevel(100)
		if len(p.set) != 1 || p.set[0] != c.want {
			t.Errorf("quiet hours %s: set %v; want [%d]", c.quiet, p.set, c.want)
		}
	}
}

// A burst of levels is on the speaker at once and saved once, after the last.
func TestBurstOfLevelsIsSavedOnce(t *testing.T) {
	f := &fakePlayer{saved: make(chan int, 10)}
	s := sinkFor(f, 100*time.Millisecond)
	for percent := 10; percent <= 100; percent += 10 {
		s.SetLevel(percent)
	}
	if len(f.set) != 10 {
		t.Errorf("set %v; want every level", f.set)
	}
	select {
	case step := <-f.saved:
		if step != media.VolumeSteps {
			t.Errorf("saved step %d, want the last, %d", step, media.VolumeSteps)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never saved")
	}
	select {
	case <-f.saved:
		t.Error("saved twice")
	case <-time.After(300 * time.Millisecond):
	}
}

// Save, at a disconnect, stores what waits at once, and only then.
func TestSaveStoresWhatWaits(t *testing.T) {
	f := &fakePlayer{saved: make(chan int, 10)}
	s := sinkFor(f, time.Hour)
	s.Save() // nothing waits
	s.SetLevel(50)
	s.Save()
	s.Save()
	if len(f.saved) != 1 {
		t.Errorf("%d saves, want 1", len(f.saved))
	}
}

// A button pressed while a save waits is not undone by it: the save stores the level the player is at.
func TestSaveKeepsALevelSetMeanwhile(t *testing.T) {
	f := &fakePlayer{saved: make(chan int, 10)}
	s := sinkFor(f, time.Hour)
	s.SetLevel(50)
	f.step = 3 // the device's own button
	s.Save()
	if got := <-f.saved; got != 3 {
		t.Errorf("saved step %d, want the button's 3", got)
	}
}
