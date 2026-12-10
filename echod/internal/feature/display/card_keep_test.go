//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// A drawn dashboard's cards copied back from what was kept are the very pixels drawing them gives, in
// every built-in skin whose cards have a look of their own and in a pack with every card field: on the
// first frame, again unchanged (kept the second time, copied back the third), and after a slide moved a
// tile's level and turned a tile off.
func TestKeptCardsAreTheCardsDrawn(t *testing.T) {
	// The palette and the preview skin are put back as they were, not worked out again from the
	// config: the tests after these draw the goldens from the state these found.
	keepPalette(t)
	oldPreview := skinPreview
	t.Cleanup(func() { skinPreview = oldPreview })
	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	sceneOf := func(d dashboard.Drawn, adj dashAdjusting) scene {
		return scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: d, dashAdjust: adj}
	}
	moved := skinCardsPreviewDashboard()
	tiles := moved.Sections[0].Blocks[1].Tiles
	tiles[1].On, tiles[1].Value = false, "Off"
	frames := []scene{
		sceneOf(skinCardsPreviewDashboard(), dashAdjusting{}),
		sceneOf(skinCardsPreviewDashboard(), dashAdjusting{}),
		sceneOf(skinCardsPreviewDashboard(), dashAdjusting{}),
		sceneOf(skinCardsPreviewDashboard(), dashAdjusting{entity: "light.floor_lamp", value: 30}),
		sceneOf(moved, dashAdjusting{}),
	}
	for i := 0; i < 3; i++ {
		d := sceneOf(moved, dashAdjusting{})
		d.showDrawer = true
		frames = append(frames, d)
	}

	check := func(t *testing.T) {
		applyTheme(current())
		// Frosted and glowing cards on the dashboard are drawn each time (card_keep.go), so a pack with
		// them keeps none to copy back.
		p := skinPack()
		keeps := p == nil || (p.Card.Blur == 0 && p.Card.Glow == 0)
		kept := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		for i, s := range frames {
			fresh := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
			fresh.kept.off = true
			fresh.draw(s)
			kept.draw(s)
			if !bytes.Equal(fresh.dst.Pix, kept.dst.Pix) {
				t.Fatalf("frame %d: the kept cards differ from the cards drawn", i)
			}
			if i == 2 && keeps && kept.kept.hits == 0 {
				t.Error("the same page again drew every card rather than copying them back")
			}
		}
		if p != nil && cardHasLook(p.Card) && keeps && len(kept.kept.cards) == 0 {
			t.Error("no card was kept")
		}
	}

	for _, id := range builtinSkinOrder {
		p := builtinSkins.packs[id]
		if p == nil || !cardHasLook(p.Card) {
			continue
		}
		t.Run(id, func(t *testing.T) {
			skinPreview = id
			check(t)
		})
	}
	t.Run("every card field", func(t *testing.T) {
		skinPreview = ""
		installTestSkinPack(t, `{
			"skin": 1, "id": "keptcards", "name": "Kept cards",
			"colors": {"ground": "#101824", "accent": "#f4c45a", "text": "#f5f7fa", "dim": "#b8c4d4",
				"rules": "#4f6d94", "card": "#1e2e44", "on": "#52e07c"},
			"card": {"radius": 6, "outline": 1.5, "fill": "gradient", "gradient": "#131f30", "shadow": 0.8},
			"on": {"style": "outline"}
		}`, nil)
		check(t)
	})
}

// A page that moves every frame (scrolling) keeps nothing, so it costs no more than drawing; another
// pack lets go of every card kept with the one before, and that pack with them.
func TestScrollingKeepsNothingAndAnotherPackLetsGo(t *testing.T) {
	// The palette and the preview skin are put back as they were, not worked out again from the
	// config: the tests after these draw the goldens from the state these found.
	keepPalette(t)
	oldPreview := skinPreview
	t.Cleanup(func() { skinPreview = oldPreview })
	skinPreview = skinFieldNotes
	applyTheme(current())
	s := scene{now: time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local), phase: "idle", showDash: true,
		dashMode: config.DashboardDrawn, drawn: skinCardsPreviewDashboard()}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	for i := 0; i < 5; i++ {
		s.dashScroll = i * 7
		r.draw(s)
	}
	if n := len(r.kept.cards); n != 0 {
		t.Errorf("scrolling kept %d cards", n)
	}
	s.dashScroll = 0
	r.draw(s)
	r.draw(s)
	if len(r.kept.cards) == 0 {
		t.Fatal("a still page kept nothing")
	}
	installTestSkinPack(t, `{
		"skin": 1, "id": "keptother", "name": "Kept other",
		"colors": {"ground": "#101824", "accent": "#f4c45a", "text": "#f5f7fa", "dim": "#b8c4d4",
			"rules": "#4f6d94", "card": "#1e2e44", "on": "#52e07c"},
		"card": {"radius": 6, "outline": 1, "fill": "solid", "shadow": 0.5}
	}`, nil)
	applyTheme(current())
	r.draw(s)
	if len(r.kept.cards) != 0 || r.kept.pack != skinPack() {
		t.Errorf("another pack kept %d cards of the one before", len(r.kept.cards))
	}
}

// The kept cards stay within their budget, letting go of the ones used longest ago.
func TestKeptCardsStayWithinTheirBudget(t *testing.T) {
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	big := make([]byte, cardKeepBudget/4)
	for i := 0; i < 6; i++ {
		r.kept.ticks++
		r.keepCard(cardKey{sNum: i}, &cardKept{before: big, after: big, used: r.kept.ticks})
		if r.kept.bytes > cardKeepBudget {
			t.Fatalf("after %d cards: %d bytes kept, over the budget", i+1, r.kept.bytes)
		}
	}
	if _, has := r.kept.cards[cardKey{sNum: 5}]; !has {
		t.Error("the card kept last was let go")
	}
	if _, has := r.kept.cards[cardKey{sNum: 0}]; has {
		t.Error("the card used longest ago was kept over newer ones")
	}
}

// BenchmarkDashboardFrame is a frame of the drawn dashboard in Field notes, the cards drawn each time
// and copied back.
func BenchmarkDashboardFrame(b *testing.B) {
	oldPreview := skinPreview
	w, a, c, d, e := walnut, amber, cream, dim, ember
	defer func() { skinPreview, walnut, amber, cream, dim, ember = oldPreview, w, a, c, d, e }()
	skinPreview = skinFieldNotes
	applyTheme(current())
	s := scene{now: time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local), phase: "idle", showDash: true,
		dashMode: config.DashboardDrawn, drawn: skinCardsPreviewDashboard()}
	b.Run("drawer/drawn", func(b *testing.B) { benchDrawer(b, true) })
	b.Run("drawer/kept", func(b *testing.B) { benchDrawer(b, false) })
	b.Run("drawer scrolling cameras", benchDrawerScroll)
	for _, scroll := range []bool{false, true} {
		for _, off := range []bool{true, false} {
			name := "slide/kept"
			if scroll {
				name = "scroll/kept"
			}
			if off {
				name = name[:len(name)-4] + "drawn"
			}
			b.Run(name, func(b *testing.B) {
				r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
				r.kept.off = off
				r.draw(s)
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if scroll {
						s.dashScroll = i % 40
					} else {
						s.dashAdjust = dashAdjusting{entity: "light.floor_lamp", value: float64(i % 100)}
					}
					r.draw(s)
				}
				s.dashScroll, s.dashAdjust = 0, dashAdjusting{}
			})
		}
	}
}

// benchDrawer is a frame of the drawer over the drawn dashboard in Field notes, the cards drawn each
// time (off) or copied back.
func benchDrawer(b *testing.B, off bool) {
	s := scene{now: time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local), phase: "idle", showDash: true,
		dashMode: config.DashboardDrawn, drawn: skinCardsPreviewDashboard(), showDrawer: true}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	r.kept.off = off
	r.draw(s)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.draw(s)
	}
}

// benchDrawerScroll is a frame of the drawer's Cameras tab, twelve of them, scrolling a little each
// frame over the drawn dashboard in Field notes.
func benchDrawerScroll(b *testing.B) {
	var cams []config.Camera
	for i := 0; i < 12; i++ {
		cams = append(cams, config.Camera{Entity: "camera.c" + string(rune('a'+i)), Name: "Camera " + string(rune('A'+i))})
	}
	s := scene{now: time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local), phase: "idle", showDash: true,
		dashMode: config.DashboardDrawn, drawn: skinCardsPreviewDashboard(), showDrawer: true,
		drawerTab: drawerCameras, cameras: cams}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	r.draw(s)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.drawerScroll = (i * 9) % 300
		r.draw(s)
	}
}
