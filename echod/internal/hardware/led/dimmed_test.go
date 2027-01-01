package led

import (
	"testing"
	"time"
)

// An effect in colors of its own follows how bright the light was set, as one in the light's color does
// through its base.
func TestAnEffectWithItsOwnColorsIsTurnedDown(t *testing.T) {
	peak := func(name string, brightness float64) (m uint8) {
		t.Helper()
		f, err := effect(name, Color{R: 13, G: 13, B: 13}, Room{Brightness: func() float64 { return brightness }})
		if err != nil {
			t.Fatal(err)
		}
		for at := time.Duration(0); at < 10*time.Second; at += FrameInterval {
			for _, c := range f(at) {
				m = max(m, c.R, c.G, c.B)
			}
		}
		return m
	}
	for _, name := range EffectNames() {
		if len(byName[name].Palette) == 0 {
			continue
		}
		full, low := peak(name, 1), peak(name, 0.05)
		if want := float64(full) * 0.05; float64(low) > want+1 || low == 0 {
			t.Errorf("%s at 5%% peaks at %d, and at %d in full", name, low, full)
		}
	}

	bare, err := effect(EffectRainbow, Color{}, Room{})
	if err != nil {
		t.Fatal(err)
	}
	full, err := effect(EffectRainbow, Color{}, Room{Brightness: func() float64 { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range bare(time.Second) {
		if got := full(time.Second)[i]; got != c {
			t.Fatalf("segment %d is %v at full brightness, want %v", i, got, c)
		}
	}
}
