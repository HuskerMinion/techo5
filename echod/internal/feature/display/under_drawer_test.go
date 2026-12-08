//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// Under the drawer the page is kept as it was drawn and put back for up to underFor, byte for byte what
// drawing it gives while it has not changed; what changed on it shows once underFor has gone by; with
// the drawer away the page is drawn as ever and nothing is kept.
func TestThePageUnderTheDrawerIsKeptForASecond(t *testing.T) {
	// The palette and the preview skin are put back as they were, not worked out again from the
	// config: the tests after these draw the goldens from the state these found.
	keepPalette(t)
	oldPreview := skinPreview
	t.Cleanup(func() { skinPreview = oldPreview })
	skinPreview = skinFieldNotes
	applyTheme(current())
	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	sceneAt := func(now time.Time, drawer bool, value string) scene {
		d := skinCardsPreviewDashboard()
		d.Sections[0].Blocks[1].Tiles[0].Value = value
		return scene{now: now, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: d, showDrawer: drawer}
	}
	draw := func(r *renderer, s scene) []byte {
		r.draw(s)
		return append([]byte(nil), r.dst.Pix...)
	}
	fresh := func(s scene) []byte {
		return draw(newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh))), s)
	}

	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	first := draw(r, sceneAt(at, true, "On · 65%"))
	if !bytes.Equal(first, fresh(sceneAt(at, true, "On · 65%"))) {
		t.Fatal("the first frame under the drawer is not the page drawn")
	}
	if got := draw(r, sceneAt(at.Add(300*time.Millisecond), true, "On · 65%")); !bytes.Equal(got, first) {
		t.Fatal("the page kept under the drawer, unchanged, is not the page drawn")
	}
	if got := draw(r, sceneAt(at.Add(600*time.Millisecond), true, "On · 20%")); !bytes.Equal(got, first) {
		t.Error("a change under the drawer was drawn within underFor rather than kept")
	}
	later := at.Add(underFor + 100*time.Millisecond)
	if got := draw(r, sceneAt(later, true, "On · 20%")); !bytes.Equal(got, fresh(sceneAt(later, true, "On · 20%"))) {
		t.Error("past underFor the page under the drawer was not drawn again")
	}
	if got := draw(r, sceneAt(later, false, "On · 20%")); !bytes.Equal(got, fresh(sceneAt(later, false, "On · 20%"))) || r.under.pix != nil {
		t.Error("with the drawer away the page was not drawn as ever, or something stayed kept")
	}
}
