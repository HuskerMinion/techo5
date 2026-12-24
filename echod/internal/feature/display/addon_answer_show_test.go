//go:build !dot && !spot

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

// An answer's page has the screen to itself during the turn: the cue's light over it, no picture and no
// words, whatever Turn screen says. A failed request is still said, and a new request takes the screen.
func TestAddonAnswerPageShow(t *testing.T) {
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

			img := image.NewRGBA(image.Rect(0, 0, 960, 480))
			d := &Display{poke: make(chan struct{}, 1), on: true, r: newRenderer(img)}
			d.changed(voice.State{Phase: "listening"})
			addonSink{d}.OpenAnswer("meals")

			now := time.Now()
			frame := func(phase, failed string) scene {
				cue, page, heard, reply, turnOver := d.turnScene(phase, "lights on", "Done.", failed)
				s := scene{now: now, since: now, phase: page, cue: cue, turnOver: turnOver, heard: heard, reply: reply, failed: failed}
				d.addonScene(&s, now)
				d.r.draw(s)
				return s
			}
			pixels := func(top int) []color.RGBA {
				var out []color.RGBA
				for y := top; y < img.Bounds().Dy(); y++ {
					for x := 0; x < img.Bounds().Dx(); x++ {
						out = append(out, img.RGBAAt(x, y))
					}
				}
				return out
			}
			below := d.r.s(cueBand + 36 + 20) // under the band and its microphone

			frame("idle", "")
			quiet := pixels(below)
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
				if light, _ := cueOver(s); !light || !cueLit(s.cue) {
					t.Errorf("%s: no cue light", phase)
				}
				if img.RGBAAt(5, 2) == (color.RGBA{}) {
					t.Errorf("%s: nothing drawn where the light goes", phase)
				}
				if every, ok := d.r.packOverEvery(s); ok {
					t.Errorf("%s: asks for frames every %v with no picture drawn", phase, every)
				}
				got := pixels(below)
				for i := range got {
					if got[i] != quiet[i] {
						t.Errorf("%s: pixel %d,%d differs from the page without a conversation", phase, i%960, below+i/960)
						break
					}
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

			// While the finished turn lingers there is nothing of it over the page.
			if s := frame("lingering", ""); s.cue != "" || s.phase != "idle" || s.addonPage == nil {
				t.Fatalf("lingering: cue %q phase %q page %v", s.cue, s.phase, s.addonPage != nil)
			}

			// A failed request says so.
			if s := frame("lingering", voice.FailedTimeout); s.cue != "lingering" || s.addonPage == nil {
				t.Fatalf("failed: cue %q page %v", s.cue, s.addonPage != nil)
			}
			d.r.zmu.Lock()
			captions := d.r.captionsAt
			d.r.zmu.Unlock()
			if captions.Empty() {
				t.Error("the failed request's line is not drawn")
			}

			// Another answer in the same turn keeps the page.
			addonSink{d}.OpenAnswer("meals")
			if !d.addonPageInTurn() {
				t.Fatal("a second answer in the turn lost the page")
			}

			// A request straight after takes the screen; opened again for its answer, the page is back.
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

			// Opened again by an ordinary screen.open, it is an ordinary page, captions and all.
			addonSink{d}.Open("meals")
			if s := frame("replying", ""); !s.turnOver || s.reply != "Done." {
				t.Fatalf("ordinary open after an answer: turnOver %v reply %q", s.turnOver, s.reply)
			}
		})
	}
}
