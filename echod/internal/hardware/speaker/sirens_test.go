package speaker

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The sirens are offered in a fixed order, critical first, and each is a sound of its own: the name
// is what an automation types, so it must not change.
func TestTheSirensOnOffer(t *testing.T) {
	want := []string{"critical", "fire", "co", "burglary", "water"}
	got := SirenSounds()
	if len(got) != len(want) {
		t.Fatalf("sirens %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sirens %v, want %v", got, want)
		}
	}
	if _, ok := SirenSound("critical"); ok {
		t.Error("critical is the notification's own tone, not a siren sound here")
	}
	if _, ok := SirenSound("nonsense"); ok {
		t.Error("an unknown siren was taken")
	}
}

// Each siren's round, with the bell's breath after a round longer than RingEvery (2 s, 0.7 s), keeps
// the rhythm of its kind of alarm.
func TestTheSirenPatterns(t *testing.T) {
	const every, breath = 2 * time.Second, 700 * time.Millisecond
	gap := func(notes []Note) time.Duration {
		if l := Length(notes); l > every {
			return l + breath
		}
		return every
	}
	beeps := func(notes []Note) int {
		n := 0
		for _, x := range notes {
			if x.Clip != nil {
				n++
			}
		}
		return n
	}
	for _, c := range []struct {
		name  string
		beeps int
		cycle time.Duration // from one round's start to the next
	}{
		{"fire", 3, 4 * time.Second},       // T3: 3 x (0.5 on, 0.5 off) less the last off, then 1.5 off
		{"co", 4, 5700 * time.Millisecond}, // T4: 4 x (0.1 on, 0.1 off) less the last off, then 5 off
		{"burglary", 8, 2 * time.Second},   // continuous: eight 250 ms sweeps, no gap
		{"water", 3, 2 * time.Second},
	} {
		notes, ok := SirenSound(c.name)
		if !ok {
			t.Fatalf("no siren %q", c.name)
		}
		if got := beeps(notes); got != c.beeps {
			t.Errorf("%s: %d beeps, want %d", c.name, got, c.beeps)
		}
		if got := gap(notes); got != c.cycle {
			t.Errorf("%s: a round every %v, want %v", c.name, got, c.cycle)
		}
		for _, n := range notes {
			if n.Clip != nil && n.Clip.peak == 0 {
				t.Errorf("%s: a silent beep", c.name)
			}
		}
	}
}

// An owner's recording named for a siren rings in its place, and taking it away brings the one made
// in code back.
func TestASirenCanBeTheOwnersRecording(t *testing.T) {
	dir := t.TempDir()
	was := SoundsDir
	SoundsDir = dir
	t.Cleanup(func() { SoundsDir = was })
	path := filepath.Join(dir, "siren_fire.wav")
	writeWAV(t, path, Rate, 1, 500)
	notes, _ := SirenSound("fire")
	if len(notes) != 1 || notes[0].Clip != ClipSirenFire {
		t.Fatalf("with a recording, fire rings %v", notes)
	}
	os.Remove(path)
	if notes, _ := SirenSound("fire"); len(notes) != 6 {
		t.Errorf("without one, fire rings %d notes, want the 6 made here", len(notes))
	}
}
