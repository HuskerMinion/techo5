//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"testing"
	"time"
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
	// headerPillAt matches headerPillWidth even when only the listening mark is shown, so plain
	// add-on face bar chips stop clear of the listening pill.
	if got := r.headerPillAt(listening); got != pillArea {
		t.Errorf("headerPillAt(listening) = %v, want %v", got, pillArea)
	}

	// Combined with link-down text: pill widens to fit both mark and text without overlap.
	linkOnly := scene{linkDown: linkNoHome}
	both := scene{linkDown: linkNoHome, addonListening: true}
	if r.headerPillWidth(both) <= r.headerPillWidth(linkOnly) {
		t.Errorf("pill with linkDown + listening (%d) did not widen beyond linkDown alone (%d)",
			r.headerPillWidth(both), r.headerPillWidth(linkOnly))
	}
	if r.headerPillAt(both).Dx() != r.headerPillWidth(both) {
		t.Errorf("headerPillAt(both).Dx() = %d, want %d", r.headerPillAt(both).Dx(), r.headerPillWidth(both))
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

	// Settings sheet open: keep the compact listening mark visible while room audio flows, without
	// drawing the text strip.
	sheetListening := scene{showSheet: true, addonListening: true, linkDown: linkNoHome}
	fillCanvas(dst, walnut)
	r.header(sheetListening)
	if !hasColorInRect(dst, pillArea, colAddonListening, 16) {
		t.Error("listening mark amber pixel not drawn over open settings sheet")
	}

	// Red night clock: draw a dim listening mark in nightRed while room audio flows, and never
	// draw bright amber or draw anything while muted.
	at := time.Date(2026, 12, 8, 2, 15, 0, 0, time.Local)
	nightTop := image.Rect(showWide/2-r.s(18), 0, showWide/2+r.s(18), r.s(36))
	r.redClockPage(scene{now: at, redClock: true, addonListening: true})
	if !hasColorInRect(dst, nightTop, nightRed, 16) {
		t.Error("red night clock did not draw dim nightRed listening mark")
	}
	if hasColorInRect(dst, nightTop, colAddonListening, 16) {
		t.Error("red night clock drew bright amber listening mark instead of dim nightRed")
	}
	r.redClockPage(scene{now: at, redClock: true, muted: true, addonListening: true})
	if hasColorInRect(dst, nightTop, nightRed, 16) {
		t.Error("muted red night clock drew listening mark")
	}
}
