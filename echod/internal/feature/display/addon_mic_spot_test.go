//go:build spot

package display

import (
	"image"
	"image/color"
	"testing"
	"time"
)

func spotHasColor(img *image.RGBA, b image.Rectangle, want color.RGBA, tol int) bool {
	b = b.Intersect(img.Bounds())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if spotAbsDiff(c.R, want.R) <= tol && spotAbsDiff(c.G, want.G) <= tol && spotAbsDiff(c.B, want.B) <= tol {
				return true
			}
		}
	}
	return false
}

func spotAbsDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// Spot draws the compact listening mark pill near the top rim while an add-on receives room audio,
// and never draws it while idle or muted.
func TestSpotAddonListeningMark(t *testing.T) {
	dst := image.NewRGBA(image.Rect(0, 0, side, side))
	r := newRoundRenderer(dst)
	pillArea := image.Rect(center-16, 26, center+16, 50)
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.Local)

	r.draw(roundScene{now: at, phase: "idle"})
	if spotHasColor(dst, pillArea, colAddonListening, 16) {
		t.Error("idle Spot face drew listening mark")
	}

	r.draw(roundScene{now: at, phase: "idle", addonListening: true})
	if !spotHasColor(dst, pillArea, colAddonListening, 16) {
		t.Error("listening Spot face did not draw amber listening mark in top pill")
	}

	r.draw(roundScene{now: at, phase: "idle", muted: true, addonListening: true})
	if spotHasColor(dst, pillArea, colAddonListening, 16) {
		t.Error("muted Spot face drew listening mark")
	}

	// Red night clock: draw a dim listening mark in nightRed while room audio flows, never bright
	// amber, and nothing while muted.
	r.draw(roundScene{now: at, phase: "idle", redClock: true, addonListening: true})
	if !spotHasColor(dst, pillArea, nightRed, 16) {
		t.Error("Spot red night clock did not draw dim nightRed listening mark")
	}
	if spotHasColor(dst, pillArea, colAddonListening, 16) {
		t.Error("Spot red night clock drew bright amber listening mark instead of dim nightRed")
	}
	r.draw(roundScene{now: at, phase: "idle", redClock: true, muted: true, addonListening: true})
	if spotHasColor(dst, pillArea, nightRed, 16) {
		t.Error("muted Spot red night clock drew listening mark")
	}
}
