//go:build spot

package display

import (
	"image"
	"image/color"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// An answer's page has the face to itself during the turn: the cue's rim around it, no picture and no
// words, whatever Turn screen says. A failed request is still said, and a new request takes the face.
func TestAddonAnswerPageSpot(t *testing.T) {
	for _, style := range []string{"", "orb", "face"} {
		t.Run("style "+style, func(t *testing.T) {
			useConfig(t, filepath.Join(t.TempDir(), "state.json"))
			firstrun.Finish()
			t.Cleanup(func() { _ = config.Set().Screen().TurnStyle("") })
			if err := config.Set().Screen().TurnStyle(style); err != nil {
				t.Fatal(err)
			}
			h := sampleHost(t, answerPage())
			useHost(t, h)

			img := image.NewRGBA(image.Rect(0, 0, side, side))
			d := &Display{poke: make(chan struct{}, 1), on: true, r: newRoundRenderer(img)}
			d.changed(voice.State{Phase: "listening"})
			addonSink{d}.OpenAnswer("meals")

			now := time.Now()
			frame := func(phase, failed string) roundScene {
				cue, page, heard, reply, turnOver := d.turnScene(phase, "lights on", "Done.", failed)
				s := roundScene{now: now, phase: page, cue: cue, turnOver: turnOver, heard: heard, reply: reply, failed: failed}
				d.addonSceneSpot(&s)
				d.r.draw(s)
				return s
			}
			// Everything well inside the rim.
			inside := func() []color.RGBA {
				var out []color.RGBA
				lim := rimIn - 8
				for y := 0; y < side; y++ {
					for x := 0; x < side; x++ {
						if dx, dy := x-center, y-center; dx*dx+dy*dy < lim*lim {
							out = append(out, img.RGBAAt(x, y))
						}
					}
				}
				return out
			}
			differs := func(a, b []color.RGBA) int {
				n := 0
				for i := range a {
					if a[i] != b[i] {
						n++
					}
				}
				return n
			}
			rimAt := func() color.RGBA { return img.RGBAAt(center, center-(rimIn+rimOut)/2) }

			frame("idle", "")
			quiet, quietRim := inside(), rimAt()
			for _, phase := range []string{"listening", "thinking", "replying"} {
				s := frame(phase, "")
				if s.addonPage == nil || !d.addonPageShowing() {
					t.Fatalf("%s: the answer's page is not in the frame", phase)
				}
				if s.cue != phase || s.heard != "" || s.reply != "" || s.turnOver {
					t.Fatalf("%s: cue %q heard %q reply %q turnOver %v", phase, s.cue, s.heard, s.reply, s.turnOver)
				}
				d.r.zmu.Lock()
				captions := d.r.captionsAt
				d.r.zmu.Unlock()
				if !captions.Empty() {
					t.Errorf("%s: captions drawn at %v", phase, captions)
				}
				if !cueFace(s) || !cueLit(s.cue) || rimAt() == quietRim {
					t.Errorf("%s: no lit rim", phase)
				}
				if every, ok := d.r.packOverEvery(s); ok {
					t.Errorf("%s: asks for frames every %v with no picture drawn", phase, every)
				}
				if n := differs(inside(), quiet); n != 0 {
					t.Errorf("%s: %d pixels inside the rim differ from the page without a conversation", phase, n)
				}
			}

			d.r.zmu.Lock()
			var chip image.Point
			if d.r.addon.pageAt.lay != nil {
				for _, b := range d.r.addon.pageAt.lay.boxes {
					if b.tap == "shopping" {
						chip = b.r.Min.Add(b.r.Max).Div(2)
						break
					}
				}
			}
			d.r.zmu.Unlock()
			d.changed(voice.State{Phase: "replying", Heard: "lights on", Reply: "Done."})
			d.gesture(touch.Gesture{Kind: touch.Tap, X: chip.X, Y: chip.Y})
			if !h.said("touch meals page shopping") {
				t.Fatalf("a tap did not reach the add-on: calls=%v", h.calls)
			}

			if s := frame("lingering", ""); s.cue != "" || s.phase != "idle" || s.addonPage == nil {
				t.Fatalf("lingering: cue %q phase %q page %v", s.cue, s.phase, s.addonPage != nil)
			}
			if s := frame("lingering", voice.FailedTimeout); s.cue != "lingering" || s.addonPage == nil {
				t.Fatalf("failed: cue %q page %v", s.cue, s.addonPage != nil)
			}
			d.r.zmu.Lock()
			captions := d.r.captionsAt
			d.r.zmu.Unlock()
			if captions.Empty() {
				t.Error("the failed request's line is not drawn")
			}

			addonSink{d}.OpenAnswer("meals")
			if !d.addonPageInTurn() {
				t.Fatal("a second answer in the turn lost the page")
			}
			d.changed(voice.State{Phase: "listening"})
			if d.addonPageInTurn() {
				t.Fatal("the answer's page stayed over a new request")
			}
			if s := frame("listening", ""); s.addonPage != nil || s.phase != "listening" {
				t.Fatalf("new request: phase %q page %v", s.phase, s.addonPage != nil)
			}
			addonSink{d}.OpenAnswer("meals")
			if !d.addonPageInTurn() {
				t.Fatal("the new request's answer did not bring the page up")
			}
			addonSink{d}.Open("meals")
			if s := frame("replying", ""); !s.turnOver || s.reply != "Done." {
				t.Fatalf("ordinary open after an answer: turnOver %v reply %q", s.turnOver, s.reply)
			}
		})
	}
}
