//go:build !dot && spot

package display

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The page of an add-on that is talked to stays up under every turn, though a tap opened it and a quiet
// hour went by; longer listening is a sign over it, with no picture; and a tap on the sign ends it.
func TestAPageTalkedToStaysUpSpot(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	firstrun.Finish()
	h := sampleHost(t, cookingPage())
	useHost(t, h)
	img := image.NewRGBA(image.Rect(0, 0, 480, 480))
	d := &Display{poke: make(chan struct{}, 1), on: true, r: newRoundRenderer(img)}

	frame := func(v voice.State, now time.Time) roundScene {
		t.Helper()
		d.changed(v)
		cue, page, heard, reply, over := d.turnScene(v.Phase, v.Heard, v.Reply, "")
		s := roundScene{now: now, phase: page, cue: cue, turnOver: over, heard: heard, reply: reply, longer: longerOf(v, now)}
		d.addonSceneSpot(&s)
		d.r.draw(s)
		return s
	}

	for _, listens := range []bool{false, true} {
		h.listens = listens
		d.openAddon("meals", "Meals")
		d.mu.Lock()
		d.addon.opened, d.viewAt = d.addon.opened.Add(-time.Hour), d.viewAt.Add(-time.Hour)
		d.mu.Unlock()
		s := frame(voice.State{Phase: "listening"}, time.Now())
		if up := s.addonPage != nil; up != listens {
			t.Fatalf("listen.longer %v: page up in a wake word's turn %v", listens, up)
		}
		frame(voice.State{Phase: "idle"}, time.Now())
	}

	// A wake word's turn has its light and words over the page, and no picture, whatever the turn screen.
	for _, style := range []string{"", "wave", "hal"} {
		_ = config.Set().Screen().TurnStyle(style)
		s := frame(voice.State{Phase: "replying", Heard: "next", Reply: "Step 3."}, time.Now())
		if s.addonPage == nil || s.turnOver || s.cue != "replying" || s.reply != "Step 3." {
			t.Errorf("%q, a wake word's turn: page %v, over %v, cue %q, reply %q", style, s.addonPage != nil, s.turnOver, s.cue, s.reply)
		}
		frame(voice.State{Phase: "idle"}, time.Now())
	}

	for _, style := range []string{"", "cue", "captions", "wave"} {
		if err := config.Set().Screen().TurnStyle(style); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		wait := voice.State{Phase: "listening", Longer: "Meals", Until: now.Add(84*time.Second - time.Millisecond)}
		s := frame(wait, now)
		if s.addonPage == nil || s.turnOver || s.cue != "listening" || s.longer.time() != "1:24" {
			t.Fatalf("%q, waiting: page %v, over %v, cue %q, left %q", style, s.addonPage != nil, s.turnOver, s.cue, s.longer.time())
		}
		at := d.r.longerAt
		if at.Empty() || !at.In(img.Rect) {
			t.Fatalf("%q: sign at %v", style, at)
		}
		if style == "" {
			previewLonger(t, img)
		}
		ended := 0
		was := endLonger
		endLonger = func() { ended++ }
		c := at.Min.Add(at.Size().Div(2))
		if !d.longerTap(touch.Gesture{Kind: touch.Tap, X: c.X, Y: c.Y}) || d.longerTap(touch.Gesture{Kind: touch.Tap, X: c.X, Y: 470}) || ended != 1 {
			t.Errorf("%q: a tap on the sign, and one off it, ended it %d times", style, ended)
		}
		d.mu.Lock()
		d.on = false
		d.mu.Unlock()
		if d.longerTap(touch.Gesture{Kind: touch.Tap, X: c.X, Y: c.Y}) || ended != 1 {
			t.Errorf("%q: a tap on a dark screen ended it", style)
		}
		d.mu.Lock()
		d.on = true
		d.mu.Unlock()
		endLonger = was

		wait.Until = time.Time{}
		if s = frame(wait, now); s.longer.up() || !d.r.longerAt.Empty() || s.addonPage == nil {
			t.Errorf("%q, somebody speaking: sign %+v", style, s.longer)
		}
		if s = frame(voice.State{Phase: "replying", Longer: "Meals", Heard: "next", Reply: "Step 3."}, now); s.addonPage == nil || s.phase != "idle" || s.turnOver || (s.reply == "") != (style == "cue") {
			t.Errorf("%q, answering: page %v, phase %q", style, s.addonPage != nil, s.phase)
		}
		frame(voice.State{Phase: "idle", Longer: "Meals", Heard: "next", Reply: "Step 3."}, now)
	}

	// No page up: the clock stays too, whatever the turn screen.
	_ = config.Set().Screen().TurnStyle("")
	d.closeAddon()
	now := time.Now()
	if s := frame(voice.State{Phase: "listening", Longer: "Meals", Until: now.Add(time.Second)}, now); s.phase != "idle" || s.longer.time() != "0:01" {
		t.Errorf("over the clock: phase %q, left %q", s.phase, s.longer.time())
	}
}
