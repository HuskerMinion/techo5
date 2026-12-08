//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"testing"
)

func hasColorInRect(img *image.RGBA, b image.Rectangle, want color.RGBA, tol int) bool {
	b = b.Intersect(img.Bounds())
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if absDiff(c.R, want.R) <= tol && absDiff(c.G, want.G) <= tol && absDiff(c.B, want.B) <= tol {
				return true
			}
		}
	}
	return false
}

// Show header pill draws the amber listening mark while an add-on receives room audio, widens to
// hold both mark and text when combined with a lost link, and hides the mark while muted or idle.
func TestShowHeaderAddonListeningMark(t *testing.T) {
	dst := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	r := newRenderer(dst)

	// Idle: no pill.
	if w := r.headerPillWidth(scene{}); w != 0 {
		t.Fatalf("idle headerPillWidth = %d, want 0", w)
	}

	// Listening alone: compact pill with amber mark centered at the top.
	listening := scene{addonListening: true}
	wListening := r.headerPillWidth(listening)
	if wListening <= 0 {
		t.Fatalf("listening headerPillWidth = %d, want > 0", wListening)
	}
	fillCanvas(dst, walnut)
	r.header(listening)
	pillArea := image.Rect((showWide-wListening)/2, r.s(4), (showWide+wListening)/2, r.s(4)+r.s(28))
	if !hasColorInRect(dst, pillArea, colAddonListening, 16) {
		t.Errorf("listening mark amber pixel not drawn in pill rect %v", pillArea)
	}
	if !r.marked {
		t.Error("listening pill did not set r.marked")
	}

	// Combined with link-down text: pill widens to fit both mark and text without overlap.
	linkOnly := scene{linkDown: linkNoHome}
	both := scene{linkDown: linkNoHome, addonListening: true}
	if r.headerPillWidth(both) <= r.headerPillWidth(linkOnly) {
		t.Errorf("pill with linkDown + listening (%d) did not widen beyond linkDown alone (%d)",
			r.headerPillWidth(both), r.headerPillWidth(linkOnly))
	}

	// Muted: listening mark is never shown even if addonListening were set.
	muted := scene{muted: true, addonListening: true}
	if muted.addonMicShown() {
		t.Error("addonMicShown() was true while muted")
	}
	fillCanvas(dst, walnut)
	r.header(muted)
	if hasColorInRect(dst, image.Rect(0, 0, showWide, headerH), colAddonListening, 10) {
		t.Error("amber listening mark was drawn while muted")
	}
}
