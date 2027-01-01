//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// An installed add-on's look is a choice by its name; chosen, the turn is Classic until its pack is
// decoded, then the pack's frames are drawn, by time, and the choice stays when the pack goes.
func TestAddonTurnStyle(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	h.has = true
	opts := turnStyleOptions()
	if !slices.Contains(opts, "Glow") {
		t.Fatalf("the add-on's look is not a choice: %v", opts)
	}
	i := slices.Index(opts, "Glow")
	setTurnStyle(nil, i)
	if v := turnStyleValue(); v != "" {
		t.Errorf("before its pack is decoded the look reads %q, not Classic", v)
	}
	if equalizerOn() {
		t.Error("a look with no pack draws a picture")
	}

	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)
	if v := turnStyleValue(); v != "addon:glow" {
		t.Fatalf("with its pack the look reads %q", v)
	}

	start := time.Date(2026, 12, 3, 20, 0, 0, 0, time.Local)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	at := func(d time.Duration, phase, failed string) color.RGBA {
		now := start.Add(d)
		s := scene{now: now, phase: phase, failed: failed, eq: eqFor("listening", false, now)}
		s.eq.phase = phase
		r.draw(s)
		top, bot, _, _, _ := r.eqLayout(s, 58)
		return r.dst.RGBAAt(r.w/2, (top+bot)/2)
	}
	if c := at(0, "listening", ""); c != packRed {
		t.Errorf("listening's first frame: %v", c)
	}
	if c := at(600*time.Millisecond, "listening", ""); c != packGreen {
		t.Errorf("listening's second frame, at two a second: %v", c)
	}
	if c := at(2*time.Second, "lingering", "no answer"); c != packGreen {
		t.Errorf("failed: %v", c)
	}

	// The add-on stops: its pack goes, the turn is Classic, and the choice stays.
	h.mu.Lock()
	h.has = false
	h.mu.Unlock()
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", false)
	if turnStyleValue() != "" || currentTurnStyle().label != "Glow" {
		t.Errorf("with the add-on stopped: value %q, choice %q", turnStyleValue(), currentTurnStyle().label)
	}
}

// Beside the words, the frames are on the left.
func TestAddonTurnBeside(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnBeside)
	h.has = true
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	now := time.Now()
	s := scene{now: now, phase: "listening", eq: eqFor("listening", false, now)}
	r.draw(s)
	if c := r.dst.RGBAAt(r.w*21/100, r.h/2); c != packRed {
		t.Errorf("the frame beside the words: %v", c)
	}
	if c := r.dst.RGBAAt(r.w*80/100, r.h/2); c == packRed {
		t.Error("the frame reaches the words' side")
	}
}

// A look whose name a built-in one has is told apart.
func TestAddonTurnSameName(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	h.styles = []addonhost.TurnStyle{{ID: "orb2", Name: "Orb"}}
	if !slices.Contains(turnStyleOptions(), "Orb (add-on)") {
		t.Errorf("choices: %v", turnStyleOptions())
	}
}

// A frame that does not decode leaves the whole pack out.
func TestAddonTurnBadFrame(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	h.has = true
	h.frames.Frames["green"] = serve.TurnFrameBytes{Data: []byte("not a picture"), Key: "x"}
	decodeTurnPack("glow")
	time.Sleep(50 * time.Millisecond)
	if addonTurnReady("addon:glow") {
		t.Error("a pack with a broken frame is drawn")
	}
}

// An add-on with a look installed after the select was made (as at start, before the add-ons are
// loaded) is offered from then on, and Home Assistant is asked to read the options again.
func TestAddonTurnStylesComeLater(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	h.styles = nil
	asked := 0
	turnReconnect = func() { asked++ }
	sel := turnStyleSelect(func() {})
	opts := component.NewOptions(sel)
	addonTurn.mu.Lock()
	addonTurn.opts = opts
	addonTurn.mu.Unlock()
	t.Cleanup(func() { addonTurn.mu.Lock(); addonTurn.opts = nil; addonTurn.mu.Unlock() })
	if slices.Contains(opts.Get(), "Glow") {
		t.Fatal("offered before it is installed")
	}
	h.mu.Lock()
	h.styles = []addonhost.TurnStyle{{ID: "glow", Name: "Glow"}}
	h.mu.Unlock()
	addonTurn.mu.Lock()
	addonTurn.stylesAt = time.Time{}
	addonTurn.mu.Unlock()
	addonTurnStyles()
	if !slices.Contains(opts.Get(), "Glow") || asked != 1 {
		t.Errorf("options %v, reconnects asked %d", opts.Get(), asked)
	}
	addonTurn.mu.Lock()
	addonTurn.stylesAt = time.Time{}
	addonTurn.mu.Unlock()
	addonTurnStyles()
	if asked != 1 {
		t.Error("asked again with nothing changed")
	}
}
