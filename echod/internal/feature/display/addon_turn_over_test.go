//go:build !dot && !spot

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

// An add-on page opened during a voice turn stays visible under a Classic turn with captions over it
// and keeps its taps; a page that was already open before the turn began waits behind the turn as
// before.
func TestAddonPageOpenedMidTurnClassicShow(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	firstrun.Finish()
	t.Cleanup(func() { _ = config.Set().Screen().TurnStyle("") })

	h := sampleHost(t, cookingPage())
	useHost(t, h)

	img := image.NewRGBA(image.Rect(0, 0, 960, 480))
	d := &Display{poke: make(chan struct{}, 1), on: true, r: newRenderer(img)}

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
	s := scene{now: now, phase: page, cue: cue, turnOver: turnOver, heard: heard, reply: reply}
	d.addonScene(&s, now)
	if s.addonPage != nil {
		t.Fatal("a page opened before the turn was drawn during a Classic turn")
	}
	d.r.draw(s)
	if d.addonPageShowing() {
		t.Fatal("a page opened before the turn still claims touches during a Classic turn")
	}

	// A page opened during the current turn is drawn under the Classic turn, with captions over it,
	// and taps on the page reach the add-on.
	addonSink{d}.bringUp("meals", false) // screen.open, in answer to the turn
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
	s = scene{now: now, phase: page, cue: cue, turnOver: turnOver, heard: heard, reply: reply}
	d.addonScene(&s, now)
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
		t.Fatal("captions were not drawn over the mid-turn page")
	}
	if chipPt == (image.Point{}) {
		t.Fatal("could not find the shopping chip on the laid-out page")
	}

	// A tap on the page routes to the add-on during the turn.
	d.gesture(touch.Gesture{Kind: touch.Tap, X: chipPt.X, Y: chipPt.Y})
	if !h.said("touch meals page shopping") {
		t.Fatalf("tap on mid-turn page did not reach the add-on: calls=%v", h.calls)
	}

	// While the finished turn lingers over the page, answerUp is false and a tap on the captions
	// clears them rather than taking over the whole page.
	d.changed(voice.State{Phase: "idle", Heard: "find pasta", Reply: "Here are three recipes."})
	if d.answerUp(time.Now()) {
		t.Fatal("answerUp is true while a mid-turn add-on page owns the screen")
	}
	capMid := captionsBox.Min.Add(captionsBox.Max).Div(2)
	d.gesture(touch.Gesture{Kind: touch.Tap, X: capMid.X, Y: capMid.Y})
	d.mu.Lock()
	cleared := d.quiet
	d.mu.Unlock()
	if !cleared {
		t.Fatal("a tap on the captions over the mid-turn page did not clear them")
	}

	// A follow-up turn ("which one?") after the page came up keeps drawing over it: it was put up in
	// answer to somebody and is still up.
	d.changed(voice.State{Phase: "listening"})
	d.mu.Lock()
	d.turnBegan = d.addon.opened.Add(time.Second)
	d.mu.Unlock()
	if !d.addonPageInTurn() {
		t.Fatal("a page put up by voice went behind the follow-up turn")
	}

	// The forecast over the page (a weather question answered meanwhile): the turn takes the screen,
	// as the page is not what the frame draws.
	d.mu.Lock()
	d.weatherUntil = time.Now().Add(time.Minute)
	d.mu.Unlock()
	if d.addonPageInTurn() {
		t.Fatal("a turn was laid over a page the forecast covers")
	}
	d.mu.Lock()
	d.weatherUntil = time.Time{}
	d.mu.Unlock()

	// A turn begun well after the last one ended, from a quiet screen, is a new request: the page
	// waits behind it again, so a tap stops or answers that turn instead of reaching the page.
	d.changed(voice.State{Phase: "idle"})
	d.mu.Lock()
	d.viewAt = time.Now().Add(-voicedFollowUp - time.Second)
	d.mu.Unlock()
	d.changed(voice.State{Phase: "listening"})
	d.mu.Lock()
	d.turnBegan = d.addon.opened.Add(time.Second)
	d.mu.Unlock()
	if d.addonPageInTurn() {
		t.Fatal("a page put up by voice stayed over a new turn begun later")
	}

	// A page opened by hand waits behind the next turn, even with the last answer's words still up
	// (Answer time set to until tapped, so they never time out).
	if err := config.Set().Screen().AnswerSeconds(-1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = config.Set().Screen().AnswerSeconds(0) })
	d.closeAddon()
	d.changed(voice.State{Phase: "idle", Heard: "find pasta", Reply: "Here are three recipes."})
	d.openAddon("meals", "Meals") // the drawer's tile
	d.changed(voice.State{Phase: "listening"})
	d.mu.Lock()
	d.turnBegan = d.addon.opened.Add(time.Second)
	d.mu.Unlock()
	if d.addonPageInTurn() {
		t.Fatal("a page opened by hand counts as put up during the next turn")
	}

	// And one its add-on puts up after the answer was tapped away is not in answer to it either.
	d.closeAddon()
	d.changed(voice.State{Phase: "idle", Heard: "find pasta", Reply: "Here are three recipes."})
	d.mu.Lock()
	d.quiet = true
	d.mu.Unlock()
	addonSink{d}.bringUp("meals", false)
	d.changed(voice.State{Phase: "listening"})
	d.mu.Lock()
	d.turnBegan = d.addon.opened.Add(time.Second)
	d.mu.Unlock()
	if d.addonPageInTurn() {
		t.Fatal("a page put up after the answer was put away counts as put up during the next turn")
	}
}

// A built-in picture turn screen (Face) draws over a page opened mid-turn and keeps its animation
// pace on the Show.
func TestAddonPageOpenedMidTurnFaceShow(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	firstrun.Finish()
	t.Cleanup(func() { _ = config.Set().Screen().TurnStyle("") })
	if err := config.Set().Screen().TurnStyle("face"); err != nil {
		t.Fatal(err)
	}

	h := sampleHost(t, cookingPage())
	useHost(t, h)

	img := image.NewRGBA(image.Rect(0, 0, 960, 480))
	d := &Display{poke: make(chan struct{}, 1), on: true, r: newRenderer(img)}
	d.changed(voice.State{Phase: "listening"})
	d.openAddon("meals", "Meals")
	d.mu.Lock()
	d.addon.opened = d.turnBegan.Add(time.Second)
	d.mu.Unlock()

	now := time.Now()
	cue, page, heard, reply, turnOver := d.turnScene("replying", "find pasta", "Here are three recipes.", "")
	if cue != "replying" || page != "idle" || !turnOver {
		t.Fatalf("face mid-turn: turnScene = cue %q page %q turnOver %v", cue, page, turnOver)
	}
	s := scene{now: now, phase: page, cue: cue, turnOver: turnOver, heard: heard, reply: reply}
	d.addonScene(&s, now)
	if s.addonPage == nil {
		t.Fatal("mid-turn page missing under Face turn")
	}
	d.r.draw(s)
	if !d.addonPageShowing() {
		t.Fatal("mid-turn page not showing under Face turn")
	}
	if every, ok := d.r.packOverEvery(s); !ok || every != waveFrame {
		t.Errorf("packOverEvery under Face mid-turn = (%v, %v), want (%v, true)", every, ok, waveFrame)
	}
}
