//go:build !dot && !spot

package display

import (
	"image/color"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/palette"
)

// The home clock's frosted panels, over the weather art or a photo the pack never carried, are filled
// no thinner than keeps the words at 4.5:1, as the dashboard's tiles are.
func TestHomePanelFrostKeepsTheWordsReadable(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	frostDrop()
	t.Cleanup(frostDrop)
	pack := installTestSkinPack(t, `{
		"skin": 1, "id": "testpanelfrost", "name": "Panel frost",
		"colors": {"ground": "#f6f1e3", "accent": "#1f4fa8", "text": "#1d2430", "dim": "#4a5260",
			"rules": "#d9d1c4", "card": "#fffaf0"},
		"card": {"blur": 1}
	}`, nil)
	r := testRenderer()
	fillCanvas(r.dst, rgb(0x05070a))
	panel := color.RGBA{0xff, 0xfa, 0xf0, 0xff}
	got := r.frostFill(frostBox, 0, panel, pack)
	base := 1 - frostAlpha
	if a := float64(got.A) / 255; a <= base+0.01 {
		t.Fatalf("over a dark picture the panel stayed at %.2f", a)
	}
	// What the screen shows: the panel, premultiplied, over the dark picture.
	k := 1 - float64(got.A)/255
	mix := func(fill uint8, under uint8) uint32 { return uint32(float64(fill) + float64(under)*k + 0.5) }
	under := rgb(0x05070a)
	shown := mix(got.R, under.R)<<16 | mix(got.G, under.G)<<8 | mix(got.B, under.B)
	for _, w := range []uint32{pack.Colors.Text, pack.Colors.Dim, pack.Colors.Accent} {
		if c := palette.Contrast(w, shown); c < frostReadMin-0.05 {
			t.Errorf("%06x reads at %.2f:1 on the panel", w, c)
		}
	}
}
