//go:build spot

package display

import (
	"image"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// On the Spot either place is drawn above the words, in the turn's picture band.
func TestAddonTurnSpot(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnBeside)
	h.has = true
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, 480, 480)))
	now := time.Now()
	s := roundScene{now: now, phase: "listening", eq: eqFor("listening", false, now)}
	r.turnFace(s)
	mid := turnWaveBand.Min.Add(turnWaveBand.Size().Div(2))
	if c := r.dst.RGBAAt(mid.X, mid.Y); c != packRed {
		t.Errorf("the frame in the band: %v", c)
	}
}

// If an add-on's pack is cleared after the frame chose its style, turnFace falls back to the bars
// instead of dereferencing a nil pack.
func TestAddonTurnSpotDroppedPackDoesNotCrash(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	h.has = true
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)

	now := time.Now()
	s := roundScene{now: now, phase: "listening", eq: eqFor("listening", false, now)}
	if s.eq.style != "addon:glow" {
		t.Fatalf("style = %q, want addon:glow", s.eq.style)
	}

	// Clear the decoded pack after eqFor already captured the add-on's style.
	addonTurn.mu.Lock()
	pack := addonTurn.packs["glow"]
	delete(addonTurn.packs, "glow")
	addonTurn.mu.Unlock()

	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, 480, 480)))
	r.turnFace(s)

	// Toggle the pack concurrently while drawing to exercise the former double-lookup race.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			addonTurn.mu.Lock()
			addonTurn.packs["glow"] = pack
			addonTurn.mu.Unlock()
			addonTurn.mu.Lock()
			delete(addonTurn.packs, "glow")
			addonTurn.mu.Unlock()
		}
	}()
	for range 50 {
		r.turnFace(s)
	}
	<-done
}
