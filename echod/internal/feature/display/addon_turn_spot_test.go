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
