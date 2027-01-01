package speaker

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDoorChimeRenders(t *testing.T) {
	pcm := renderDoorChime(Rate)
	secs := float64(len(pcm)) / Rate
	if secs < 3 || secs > 6 {
		t.Errorf("chime lasts %.1f s", secs)
	}
	most := 0
	for _, s := range pcm {
		most = max(most, abs(int(s)))
	}
	if most < 30000 || most > 32767 {
		t.Errorf("peak %d, want near full scale and unclipped", most)
	}
	// It dies away: the last tenth is far quieter than the first strike.
	tail := 0
	for _, s := range pcm[len(pcm)*9/10:] {
		tail = max(tail, abs(int(s)))
	}
	if tail > most/4 {
		t.Errorf("tail peak %d of %d: the bars do not ring out", tail, most)
	}
	n := toneDoorbell()
	if len(n) != 1 || n[0].Clip == nil || n[0].Ms < 3000 || n[0].Clip.Ms() != n[0].Ms {
		t.Errorf("toneDoorbell = %+v", n)
	}
}

// A press plays the owner's recording where there is one the device can play, and the chime where there
// is none, where it cannot be played, and again once it is gone.
func TestDoorbellSound(t *testing.T) {
	dir := ownSounds(t)
	stock := toneDoorbell()[0]
	isStock := func(when string) {
		t.Helper()
		if n := DoorbellSound(); len(n) != 1 || n[0].Clip != stock.Clip {
			t.Errorf("%s: a press plays %+v, want the chime", when, n)
		}
	}
	isStock("with no recording")

	path := filepath.Join(dir, "doorbell.wav")
	writeWAV(t, path, Rate, 1, 5000) // longer than the quick sounds may be
	if n := DoorbellSound(); len(n) != 1 || n[0].Clip != ClipDoorbell || n[0].Ms != 5000 {
		t.Errorf("a press plays %+v, want the owner's recording", n)
	}

	writeWAV(t, path, 22050, 1, 300)
	isStock("with a recording at another rate")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	isStock("with the recording gone")
}

// Play on the setup page tries the chime while there is no recording, not the clip's own silence, and
// the recording once there is one.
func TestDoorbellPreview(t *testing.T) {
	dir := ownSounds(t)
	if n := previewNotes(ClipDoorbell); len(n) != 1 || n[0].Clip != toneDoorbell()[0].Clip {
		t.Errorf("with no recording Play tries %+v, want the chime", n)
	}
	writeWAV(t, filepath.Join(dir, "doorbell.wav"), Rate, 1, 300)
	if n := previewNotes(ClipDoorbell); len(n) != 1 || n[0].Clip != ClipDoorbell || n[0].Ms != 300 {
		t.Errorf("with a recording Play tries %+v, want the recording", n)
	}
}
