package led

import (
	"testing"
	"time"
)

func TestLooks(t *testing.T) {
	red, blue := Color{R: 255}, Color{B: 255}
	ring := func(c Color) []Color {
		out := make([]Color, Segments)
		for i := range out {
			out[i] = c
		}
		return out
	}
	SetLook("glow", map[string]LookPhase{
		"listening": {Frames: [][]Color{ring(red), ring(blue)}, FPS: 2},
		"replying":  {Frames: [][]Color{ring(blue), ring(red)}, FPS: 2, Once: true},
	})
	t.Cleanup(func() { DropLook("glow") })

	name := LookFor(LookPrefix+"glow", "listening")
	f, err := effect(name, Color{}, Room{})
	if err != nil {
		t.Fatal(err)
	}
	if f(0)[0] != red || f(600 * time.Millisecond)[0] != blue || f(1100 * time.Millisecond)[0] != red {
		t.Error("listening does not loop at two a second")
	}
	f, _ = effect(LookFor(LookPrefix+"glow", "replying"), Color{}, Room{})
	if f(5 * time.Second)[0] != red {
		t.Error("replying, played once, does not hold its last frame")
	}
	f, _ = effect(LookFor(LookPrefix+"glow", "thinking"), Color{}, Room{})
	if f(0)[0] != red {
		t.Error("thinking does not borrow listening")
	}
	if LookFor("Comet", "thinking") != "Comet" || LookFor(name, "thinking") != name {
		t.Error("LookFor changes a name it should not")
	}

	DropLook("glow")
	if _, err := effect(name, Color{G: 9}, Room{}); err != nil {
		t.Errorf("a look whose add-on is gone does not fall back to Pulse: %v", err)
	}
}
