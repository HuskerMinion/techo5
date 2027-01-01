package dlna

import (
	"fmt"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// In quiet hours a controller's raise stops at the night volume, or where the device already is if that
// is higher, and GetVolume tells the controller so. A lower level is taken, and so is any level outside
// the hours or without a night volume.
func TestSetVolumeStopsAtTheNightVolume(t *testing.T) {
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
	p := media.Get()
	was := p.Volume()
	t.Cleanup(func() { p.Set(was) })

	const night = 9
	h := time.Now().Hour()
	inside := fmt.Sprintf("%d-%d", h, (h+2)%24)
	outside := fmt.Sprintf("%d-%d", (h+2)%24, (h+4)%24)
	for name, c := range map[string]struct {
		hours             string
		limit, from, want int
		ask               string
	}{
		"a raise in quiet hours":       {inside, night, 5, night, "100"},
		"a raise from above it":        {inside, night, 15, 15, "100"},
		"a lower level in quiet hours": {inside, night, 15, 3, "10"},
		"a raise outside quiet hours":  {outside, night, 5, media.VolumeSteps, "100"},
		"a lower level outside them":   {outside, night, 15, 3, "10"},
		"a raise with no night volume": {inside, 0, 5, media.VolumeSteps, "100"},
		"a raise that stays below it":  {inside, night, 3, 6, "20"},
	} {
		if err := config.Set().Speaker().QuietHours(c.hours); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Speaker().NightVolume(c.limit); err != nil {
			t.Fatal(err)
		}
		p.Set(c.from)
		if _, err := renderingControl("SetVolume", map[string]string{"DesiredVolume": c.ask}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := p.Volume(); got != c.want {
			t.Errorf("%s: %s %% from step %d went to step %d, want %d", name, c.ask, c.from, got, c.want)
		}
		out, err := renderingControl("GetVolume", nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want := strconv.Itoa(c.want * 100 / config.VolumeSteps); len(out) != 1 || out[0].v != want {
			t.Errorf("%s: GetVolume says %v, want %s", name, out, want)
		}
	}
}

// A level that leaves the device where it is does nothing: a slider pushed on at the night volume would
// otherwise light the ring and write the settings to flash with each move.
func TestSetVolumeLeavesTheLevelItIsAt(t *testing.T) {
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
	p := media.Get()
	was := p.Volume()
	t.Cleanup(func() { p.Set(was) })

	h := time.Now().Hour()
	if err := config.Set().Speaker().QuietHours(fmt.Sprintf("%d-%d", h, (h+2)%24)); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Speaker().NightVolume(9); err != nil {
		t.Fatal(err)
	}
	p.Set(5)
	var moves []int
	t.Cleanup(p.OnVolume.Listen(func(step int) { moves = append(moves, step) }))
	for _, ask := range []string{"80", "90", "100", "30"} {
		if _, err := renderingControl("SetVolume", map[string]string{"DesiredVolume": ask}); err != nil {
			t.Fatal(err)
		}
	}
	if len(moves) != 1 || moves[0] != 9 {
		t.Errorf("four levels from 30 %% up moved the volume to %v, want once to 9", moves)
	}
}
