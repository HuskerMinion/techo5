package media

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	esphome "github.com/ygelfand/go-esphome-device"
)

// SetUnsaved is on the speaker and leaves the saved level alone until SaveVolume.
func TestSetUnsavedIsSavedBySaveVolume(t *testing.T) {
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
	heard := -1
	was := speakerVolume
	speakerVolume = func(step int) { heard = step }
	t.Cleanup(func() { speakerVolume = was })
	saved := config.Get().Speaker.Volume

	step := saved/2 + 1
	p := &Player{mp: &esphome.MediaPlayer{}}
	p.SetUnsaved(step)
	if heard != step || p.Volume() != step {
		t.Errorf("speaker %d, player %d; want %d", heard, p.Volume(), step)
	}
	if got := config.Get().Speaker.Volume; got != saved {
		t.Errorf("saved %d before SaveVolume, want %d still", got, saved)
	}
	p.SaveVolume()
	if got := config.Get().Speaker.Volume; got != step {
		t.Errorf("saved %d, want %d", got, step)
	}
}
