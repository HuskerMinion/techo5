//go:build !dot

package display

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/palette"
)

// frostPack installs a dark pack whose cards are frosted by blur and glow by glow.
func frostPack(t *testing.T, blur, glow float64) {
	t.Helper()
	frostDrop()
	t.Cleanup(frostDrop)
	installTestSkinPack(t, fmt.Sprintf(`{
		"skin": 1, "id": "testfrost", "name": "Frost",
		"colors": {"ground": "#101824", "accent": "#f4c45a", "text": "#f5f7fa", "dim": "#b8c4d4",
			"rules": "#4b6484", "card": "#1f334d"},
		"card": {"blur": %v, "glow": %v}
	}`, blur, glow), nil)
}

var frostBox = image.Rect(40, 40, 240, 120)

// frostTile draws a tile's card in frostBox over stripes 40 pixels wide, as the dashboard does:
// the backdrop, then the cards over it.
func frostTile(t *testing.T) *image.RGBA { return frostTileRound(t, false) }

func frostTileRound(t *testing.T, round bool) *image.RGBA {
	t.Helper()
	p, img := newTestPaint(280, 160, rgb(0x000000))
	p.round = round
	for y := 0; y < 160; y++ {
		for x := 0; x < 280; x++ {
			c := rgb(0x14263a)
			if x/40%2 == 1 {
				c = rgb(0x2a1a10)
			}
			img.SetRGBA(x, y, c)
		}
	}
	pal := dashPal{bg: rgb(0x101824), card: rgb(0x1f334d), text: rgb(0xf5f7fa), sub: rgb(0xb8c4d4),
		accent: rgb(0xf4c45a), active: rgb(0x52e07c), rad: 18}
	p.frostBegin()
	p.drawTileCard(frostBox, dashboard.Tile{Name: "Desk"}, pal, false, pal.text)
	p.frostEnd()
	return img
}

// A frosted tile shows the stripes behind it blurred under its fill, where a plain one is its fill;
// outside the tiles nothing changes.
func TestFrostedTileShowsTheBackdropBlurred(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	frostPack(t, 0, 0)
	plainImg := frostTile(t)
	frostPack(t, 1, 0)
	img := frostTile(t)

	in := frostBox.Inset(frostBox.Dy() / 3)
	// Across the stripes inside the tile: plain is one color; frosted shows them, softly, with no
	// step from one pixel to the next like the stripes' own.
	lo, hi, step := 255, 0, 0
	for x := in.Min.X; x < in.Max.X; x++ {
		if plainImg.RGBAAt(x, in.Min.Y) != plainImg.RGBAAt(in.Min.X, in.Min.Y) {
			t.Fatalf("the plain tile is not one color at x=%d", x)
		}
		v := int(img.RGBAAt(x, in.Min.Y).R)
		lo, hi = min(lo, v), max(hi, v)
		if x > in.Min.X {
			step = max(step, abs(v-int(img.RGBAAt(x-1, in.Min.Y).R)))
		}
	}
	if hi-lo < 3 {
		t.Errorf("the frosted tile shows nothing of the stripes behind it (%d to %d)", lo, hi)
	}
	if step > 3 {
		t.Errorf("the frosted tile steps by %d between pixels: not blurred", step)
	}
	// Away from the tiles (the top left corner), the two are the same.
	if a, b := img.RGBAAt(1, 1), plainImg.RGBAAt(1, 1); a != b {
		t.Errorf("outside the tiles the frost changed %v to %v", b, a)
	}
}

// A glowing tile lights what is just outside it with the accent.
func TestGlowingTileLightsAroundIt(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	frostPack(t, 0.5, 0)
	plainImg := frostTile(t)
	frostPack(t, 0.5, 1)
	img := frostTile(t)
	at := image.Pt(frostBox.Min.X+frostBox.Dx()/2, frostBox.Min.Y-2)
	p, g := plainImg.RGBAAt(at.X, at.Y), img.RGBAAt(at.X, at.Y)
	if int(g.R)+int(g.G) <= int(p.R)+int(p.G) {
		t.Errorf("above the tile: %v with glow, %v without: no warm light", g, p)
	}
}

// The backdrop's blur is kept while it is still or moves a little, for frostRefresh, and made again
// for a change past frostStale or once that is over.
func TestFrostKeptWhileTheBackdropStays(t *testing.T) {
	now := time.Unix(1000, 0)
	frostNow = func() time.Time { return now }
	t.Cleanup(func() { frostNow = time.Now; frostDrop() })
	frostDrop()
	img := image.NewRGBA(image.Rect(0, 0, 200, 120))
	fillCanvas(img, rgb(0x203040))
	first := frostFor(img, 12)
	if len(first) != len(img.Pix) {
		t.Fatalf("the blur is %d bytes, the canvas %d", len(first), len(img.Pix))
	}
	same := func(a, b []uint8) bool { return &a[0] == &b[0] }

	img.SetRGBA(10, 10, rgb(0xffffff)) // a raindrop
	if !same(frostFor(img, 12), first) {
		t.Error("a small change blurred the backdrop again")
	}
	now = now.Add(frostRefresh)
	again := frostFor(img, 12)
	if same(again, first) {
		t.Error("the blur was kept past frostRefresh")
	}
	fillCanvas(img, rgb(0x806040)) // another photo
	if same(frostFor(img, 12), again) {
		t.Error("another backdrop kept the old blur")
	}
}

// A still backdrop's blur, measured: the cost of a frosted skin when the backdrop changes.
func BenchmarkBlurUnderShow8(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	for i := range img.Pix {
		img.Pix[i] = uint8(i * 7)
	}
	b.ResetTimer()
	for range b.N {
		blurUnder(img, img.Rect, 28*4/3)
	}
}

// A skin whose cards glow and are not frosted still glows, on the Spot's round screen too.
func TestGlowWithoutFrost(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	for _, round := range []bool{false, true} {
		frostPack(t, 0, 0)
		plain := frostTileRound(t, round)
		frostPack(t, 0, 1)
		lit := frostTileRound(t, round)
		at := image.Pt(frostBox.Min.X+frostBox.Dx()/2, frostBox.Min.Y-2)
		p, g := plain.RGBAAt(at.X, at.Y), lit.RGBAAt(at.X, at.Y)
		if int(g.R)+int(g.G) <= int(p.R)+int(p.G) {
			t.Errorf("round %v: above the tile %v with glow, %v without", round, g, p)
		}
	}
}

// A frosted card scrolled half off the top keeps its shape: the part on the screen is frosted to its
// top row, corners and all, as its corners are off the screen.
func TestFrostedCardHalfOffTheScreen(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	frostPack(t, 1, 0)
	p, img := newTestPaint(280, 160, rgb(0x000000))
	for y := 0; y < 160; y++ {
		for x := 0; x < 280; x++ {
			c := rgb(0x14263a)
			if x/40%2 == 1 {
				c = rgb(0x2a1a10)
			}
			img.SetRGBA(x, y, c)
		}
	}
	b := image.Rect(40, -60, 240, 60)
	p.frostBegin()
	blur := p.frostPix
	p.frost(b, 18)
	p.frostEnd()
	// Two pixels in from the card's left edge on the top row: inside the card, so frosted.
	o := img.PixOffset(42, 0)
	if got, want := img.Pix[o:o+3], blur[o:o+3]; got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("the top row by the card's edge is %v, the frost %v", got, want)
	}
}

// A light pack's frosted card over a dark picture the validator never saw (a photo, the weather art)
// is filled no thinner than keeps its words at 4.5:1; over its own color the fill stays as see-through
// as card.blur makes it.
func TestFrostKeepsTheWordsReadable(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	frostDrop()
	t.Cleanup(frostDrop)
	pack := installTestSkinPack(t, `{
		"skin": 1, "id": "testlightfrost", "name": "Light frost",
		"colors": {"ground": "#f6f1e3", "accent": "#1f4fa8", "text": "#1d2430", "dim": "#4a5260",
			"rules": "#d9d1c4", "card": "#fffaf0"},
		"card": {"blur": 1}
	}`, nil)
	card := rgb(pack.Colors.Card)
	base := 1 - frostAlpha
	for _, tc := range []struct {
		name  string
		under color.RGBA
		more  bool
	}{
		{"a dark photo", rgb(0x05070a), true},
		{"its own card color", card, false},
	} {
		p, _ := newTestPaint(280, 160, tc.under)
		a := p.frostReadable(frostBox, 18, card, card, pack, base)
		if tc.more != (a > base) {
			t.Errorf("over %s the fill is %.2f (from %.2f)", tc.name, a, base)
		}
		m := lerp(tc.under, card, a)
		mix := uint32(m.R)<<16 | uint32(m.G)<<8 | uint32(m.B)
		for _, w := range []uint32{pack.Colors.Text, pack.Colors.Dim, pack.Colors.Accent} {
			if c := palette.Contrast(w, mix); c < frostReadMin {
				t.Errorf("over %s, %06x reads at %.2f:1", tc.name, w, c)
			}
		}
	}
}

// relLum works out luminance as palette.Contrast does, and a card's fill over a blur is measured once
// for as long as the blur is kept: a frame drawn again over it reads the fill kept.
func TestFrostFillKeptWithItsBlur(t *testing.T) {
	for _, pair := range [][2]uint32{{0x1d2430, 0xfffaf0}, {0x05070a, 0xf6f1e3}, {0x7f7f7f, 0x808080}, {0xff0000, 0x00ff00}} {
		a, b := relLum(rgb(pair[0])), relLum(rgb(pair[1]))
		got := (max(a, b) + 0.05) / (min(a, b) + 0.05)
		if want := palette.Contrast(pair[0], pair[1]); math.Abs(got-want) > 1e-9 {
			t.Errorf("%06x on %06x: %.6f, palette says %.6f", pair[0], pair[1], got, want)
		}
	}
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	pack := installTestSkinPack(t, `{
		"skin": 1, "id": "testkeptfrost", "name": "Kept frost",
		"colors": {"ground": "#f6f1e3", "accent": "#1f4fa8", "text": "#1d2430", "dim": "#4a5260",
			"rules": "#d9d1c4", "card": "#fffaf0"},
		"card": {"blur": 1}
	}`, nil)
	card := rgb(pack.Colors.Card)
	base := 1 - frostAlpha
	p, img := newTestPaint(280, 160, rgb(0x05070a))
	p.frostKept = &frostKept{}
	dark := p.frostReadable(frostBox, 18, card, card, pack, base)
	if dark <= base {
		t.Fatalf("over a dark blur the fill stayed at %.2f", dark)
	}
	fillCanvas(img, card) // as if measured again, the card's own color would need no more
	if got := p.frostReadable(frostBox, 18, card, card, pack, base); got != dark {
		t.Errorf("the same blur measured again: %.2f, kept %.2f", got, dark)
	}
	p.frostKept = &frostKept{} // a new blur
	if got := p.frostReadable(frostBox, 18, card, card, pack, base); got != base {
		t.Errorf("a new blur kept the old fill: %.2f", got)
	}
}

// A frosted card with a large corner radius ignores dark pixels outside its rounded corners so a
// dark backdrop, shadow or glow outside the card does not push its fill toward opaque. If every
// grid point falls outside the rounded corners, the center samples are kept so the fill still
// thickens over a dark backdrop.
func TestFrostReadableIgnoresDarkOutsideRoundedCorners(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	frostDrop()
	t.Cleanup(frostDrop)
	pack := installTestSkinPack(t, `{
		"skin": 1, "id": "testroundfrost", "name": "Round frost",
		"colors": {"ground": "#f6f1e3", "accent": "#1f4fa8", "text": "#1d2430", "dim": "#4a5260",
			"rules": "#d9d1c4", "card": "#fffaf0"},
		"card": {"blur": 1, "radius": 40}
	}`, nil)
	card := rgb(pack.Colors.Card)
	dark := rgb(0x05070a)
	base := 1 - frostAlpha
	const rad = 40.0

	p, img := newTestPaint(280, 160, card)
	x0, y0, x1, y1 := rectF(frostBox)
	for y := frostBox.Min.Y; y < frostBox.Max.Y; y++ {
		for x := frostBox.Min.X; x < frostBox.Max.X; x++ {
			if rrDist(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad) > 0 {
				img.SetRGBA(x, y, dark)
			}
		}
	}

	// A square card samples the dark corners and thickens; the rounded card skips them and keeps
	// its see-through fill.
	if got := p.frostReadable(frostBox, 0, card, card, pack, base); got <= base {
		t.Fatalf("square card over dark corners kept %.2f (from %.2f), want thicker", got, base)
	}
	if got := p.frostReadable(frostBox, rad, card, card, pack, base); got != base {
		t.Errorf("rounded card over dark corners thickened to %.2f, want %.2f", got, base)
	}

	// A card scrolled so only a corner sliver outside its rounded arc intersects the screen still
	// keeps the center samples instead of measuring zero points.
	pDark, _ := newTestPaint(280, 160, dark)
	sliver := image.Rect(-70, -70, 10, 10)
	if got := pDark.frostReadable(sliver, rad, card, card, pack, base); got <= base {
		t.Errorf("card sliver with all grid points outside the arc kept %.2f, want thicker", got)
	}
}
