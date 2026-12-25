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

// While the drawer's list moves, the page under it is kept past underFor, up to underMoving; once the
// list has been still for underStill, a frame past underFor draws it again.
func TestThePageUnderAMovingDrawerIsKeptLonger(t *testing.T) {
	keepPalette(t)
	oldPreview := skinPreview
	t.Cleanup(func() { skinPreview = oldPreview })
	skinPreview = skinFieldNotes
	applyTheme(current())
	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	sceneAt := func(now time.Time, scroll int, value string) scene {
		d := skinCardsPreviewDashboard()
		d.Sections[0].Blocks[1].Tiles[0].Value = value
		return scene{now: now, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: d, showDrawer: true, drawerScroll: scroll}
	}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	r.draw(sceneAt(at, 0, "On · 65%"))
	drawnAt := r.under.at
	// A finger scrolling the list, a step every 100 ms for three seconds, the page changing under it.
	for i := 1; i <= 30; i++ {
		r.draw(sceneAt(at.Add(time.Duration(i)*100*time.Millisecond), i*5, "On · 20%"))
		if !r.under.at.Equal(drawnAt) {
			t.Fatalf("step %d: the page under a moving list was drawn again", i)
		}
	}
	// Still since: a frame past underStill draws it again.
	still := at.Add(3*time.Second + underStill + 50*time.Millisecond)
	r.draw(sceneAt(still, 150, "On · 20%"))
	if !r.under.at.Equal(still) {
		t.Fatal("the page under a list gone still was not drawn again")
	}
	// Moving for longer than underMoving: drawn again at most that often.
	from := still
	for i := 1; i*100 <= int(underMoving/time.Millisecond)+500; i++ {
		r.draw(sceneAt(from.Add(time.Duration(i)*100*time.Millisecond), 150+i, "On · 20%"))
	}
	if r.under.at.Equal(from) {
		t.Fatal("the page under a list moving past underMoving was never drawn again")
	}
}
