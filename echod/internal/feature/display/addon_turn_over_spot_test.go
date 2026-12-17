//go:build spot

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

// An add-on page opened during a voice turn stays visible under a Classic turn on the Spot with rim
// and captions over it and keeps its taps; a page already open before the turn waits behind it.
func TestAddonPageOpenedMidTurnClassicSpot(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	firstrun.Finish()
	t.Cleanup(func() { _ = config.Set().Screen().TurnStyle("") })

	h := sampleHost(t, cookingPage())
	useHost(t, h)

	img := image.NewRGBA(image.Rect(0, 0, side, side))
	d := &Display{poke: make(chan struct{}, 1), on: true, r: newRoundRenderer(img)}

	// A page opened before the turn started waits behind a Classic turn.
	d.openAddon("meals", "Meals")
	d.changed(voice.State{Phase: "listening"})
	d.changed(voice.State{Phase: "replying", Heard: "find pasta", Reply: "Here are three recipes."})
	d.mu.Lock()
	d.addon.opened = d.turnBegan.Add(-time.Second)
	d.mu.Unlock()

	if d.addonPageInTurn() {
		t.Fatal("a page opened before the turn started counts as opened during the turn")
	}
	now := time.Now()
	cue, page, heard, reply, turnOver := d.turnScene("replying", "find pasta", "Here are three recipes.", "")
	if cue != "" || page != "replying" || turnOver {
		t.Fatalf("before-turn page: turnScene = cue %q page %q turnOver %v, want classic turn", cue, page, turnOver)
	}
	s := roundScene{now: now, phase: page, cue: cue, turnOver: turnOver, heard: heard, reply: reply}
	d.addonSceneSpot(&s)
	if s.addonPage != nil {
		t.Fatal("a page opened before the turn was drawn during a Classic turn")
	}
	d.r.draw(s)
	if d.addonPageShowing() {
		t.Fatal("a page opened before the turn still claims touches during a Classic turn")
	}

	// A page opened during the current turn is drawn under the Classic turn, with captions over it,
	// and taps on the page reach the add-on.
	d.openAddon("meals", "Meals")
	d.mu.Lock()
	d.addon.opened = d.turnBegan.Add(time.Second)
	idle := d.pageIdleLocked()
	d.mu.Unlock()

	if !d.addonPageInTurn() {
		t.Fatal("a page opened during the turn does not count as opened during the turn")
	}
	if !idle {
		t.Fatal("pageIdleLocked is false while an add-on page opened during the turn is up")
	}

	cue, page, heard, reply, turnOver = d.turnScene("replying", "find pasta", "Here are three recipes.", "")
	if cue != "replying" || page != "idle" || heard != "find pasta" || reply != "Here are three recipes." || !turnOver {
		t.Fatalf("mid-turn page: turnScene = cue %q page %q heard %q reply %q turnOver %v", cue, page, heard, reply, turnOver)
	}
	s = roundScene{now: now, phase: page, cue: cue, turnOver: turnOver, heard: heard, reply: reply}
	d.addonSceneSpot(&s)
	if s.addonPage == nil || s.addonPage.id != "meals" {
		t.Fatal("a page opened mid-turn was not put in the scene under a Classic turn")
	}
	d.r.draw(s)
	if !d.addonPageShowing() {
		t.Fatal("a page opened mid-turn was not recorded as showing")
	}
	d.r.zmu.Lock()
	captionsBox := d.r.captionsAt
	var chipPt image.Point
	if d.r.addon.pageAt.lay != nil {
		for _, b := range d.r.addon.pageAt.lay.boxes {
			if b.tap == "shopping" {
				chipPt = b.r.Min.Add(b.r.Max).Div(2)
				break
			}
		}
	}
	d.r.zmu.Unlock()
	if captionsBox.Empty() {
		t.Fatal("captions were not drawn over the mid-turn page on the Spot")
	}
	if chipPt == (image.Point{}) {
		t.Fatal("could not find the shopping chip on the laid-out Spot page")
	}

	// A tap on the page routes to the add-on during the turn.
	d.gesture(touch.Gesture{Kind: touch.Tap, X: chipPt.X, Y: chipPt.Y})
	if !h.said("touch meals page shopping") {
		t.Fatalf("tap on mid-turn Spot page did not reach the add-on: calls=%v", h.calls)
	}

	// A tap on the captions clears them.
	capMid := captionsBox.Min.Add(captionsBox.Max).Div(2)
	d.gesture(touch.Gesture{Kind: touch.Tap, X: capMid.X, Y: capMid.Y})
	d.mu.Lock()
	cleared := d.quiet
	d.mu.Unlock()
	if !cleared {
		t.Fatal("a tap on the captions over the mid-turn Spot page did not clear them")
	}
}

// A built-in picture turn screen (Face) draws over a page opened mid-turn and keeps its animation
// pace on the Spot.
func TestAddonPageOpenedMidTurnFaceSpot(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	firstrun.Finish()
	t.Cleanup(func() { _ = config.Set().Screen().TurnStyle("") })
	if err := config.Set().Screen().TurnStyle("face"); err != nil {
		t.Fatal(err)
	}

	h := sampleHost(t, cookingPage())
	useHost(t, h)

	img := image.NewRGBA(image.Rect(0, 0, side, side))
	d := &Display{poke: make(chan struct{}, 1), on: true, r: newRoundRenderer(img)}
	d.changed(voice.State{Phase: "listening"})
	d.openAddon("meals", "Meals")
	d.mu.Lock()
	d.addon.opened = d.turnBegan.Add(time.Second)
	d.mu.Unlock()

	now := time.Now()
	cue, page, heard, reply, turnOver := d.turnScene("replying", "find pasta", "Here are three recipes.", "")
	if cue != "replying" || page != "idle" || !turnOver {
		t.Fatalf("face mid-turn Spot: turnScene = cue %q page %q turnOver %v", cue, page, turnOver)
	}
	s := roundScene{now: now, phase: page, cue: cue, turnOver: turnOver, heard: heard, reply: reply}
	d.addonSceneSpot(&s)
	if s.addonPage == nil {
		t.Fatal("mid-turn page missing under Face turn on the Spot")
	}
	d.r.draw(s)
	if !d.addonPageShowing() {
		t.Fatal("mid-turn page not showing under Face turn on the Spot")
	}
	if every, ok := d.r.packOverEvery(s); !ok || every != waveFrame {
		t.Errorf("packOverEvery under Face mid-turn Spot = (%v, %v), want (%v, true)", every, ok, waveFrame)
	}
}
