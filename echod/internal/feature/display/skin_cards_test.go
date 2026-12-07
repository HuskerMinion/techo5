//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// installTestSkinPack parses manifest with files, registers the pack under its id in skins,
// skinPacks, and skinLooks, points skinPreview at it, and applies its five base colors to the
// package palette. Everything it changes is restored when the test finishes.
func installTestSkinPack(t *testing.T, manifest string, files map[string][]byte) *skinpack.Pack {
	t.Helper()
	pack, warnings, err := skinpack.Parse([]byte(manifest), files, skinpack.Options{KnownFont: skinKnownFont})
	if err != nil {
		t.Fatalf("parse test skin pack: %v", err)
	}
	if len(warnings) > 0 {
		t.Fatalf("unexpected warnings in test skin pack: %v", warnings)
	}

	origSkins := append([]skinChoice(nil), skins...)
	origPack, hadPack := skinPacks[pack.ID]
	origLook, hadLook := skinLooks[pack.ID]
	origPreview := skinPreview
	origWalnut, origAmber, origCream, origDim, origEmber := walnut, amber, cream, dim, ember
	t.Cleanup(func() {
		skins = origSkins
		if hadPack {
			skinPacks[pack.ID] = origPack
		} else {
			delete(skinPacks, pack.ID)
		}
		if hadLook {
			skinLooks[pack.ID] = origLook
		} else {
			delete(skinLooks, pack.ID)
		}
		skinPreview = origPreview
		walnut, amber, cream, dim, ember = origWalnut, origAmber, origCream, origDim, origEmber
	})

	choice := skinChoice{label: pack.Name, value: pack.ID, font: pack.Font}
	found := false
	for i, sc := range skins {
		if sc.value == pack.ID {
			skins[i] = choice
			found = true
			break
		}
	}
	if !found {
		skins = append(skins, choice)
	}
	skinPacks[pack.ID] = pack
	th := preset(pack.Name, pack.Colors.Ground, pack.Colors.Accent, pack.Colors.Text, pack.Colors.Dim, pack.Colors.Rules)
	skinLooks[pack.ID] = skinLook{theme: &th}
	skinPreview = pack.ID
	walnut, amber, cream, dim, ember = th.colors[roleGround], th.colors[roleAccent], th.colors[roleText], th.colors[roleDim], th.colors[roleRules]
	return pack
}

// newTestPaint returns a canvas filled with bg and a paint targeting it at 1:1 Show 5 scale.
func newTestPaint(w, h int, bg color.RGBA) (*paint, *image.RGBA) {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillCanvas(img, bg)
	return &paint{dst: img, w: w, h: h}, img
}

// makeCheckerPNG encodes a 4x4 PNG alternating between a and b on a 1-pixel checkerboard.
func makeCheckerPNG(t *testing.T, a, b color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			if (x+y)%2 == 0 {
				img.SetRGBA(x, y, a)
			} else {
				img.SetRGBA(x, y, b)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode checker png: %v", err)
	}
	return buf.Bytes()
}

// makeSolidPNG encodes a w-by-h PNG filled with a single opaque color c.
func makeSolidPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fillCanvas(img, c)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode solid png: %v", err)
	}
	return buf.Bytes()
}

// With no skin, or with a built-in skin whose pack sets no card fields, card() draws byte-for-byte
// identically to roundFill().
func TestCardNoPackMatchesRoundFill(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	old := skinPreview
	t.Cleanup(func() { skinPreview = old })

	bg := rgb(0x101824)
	fill := rgb(0x223044)
	box := image.Rect(20, 20, 220, 120)

	for _, sk := range []string{skinNone, skinPrairie} {
		skinPreview = sk
		pGot, got := newTestPaint(260, 160, bg)
		pGot.card(box, 18, fill)

		pWant, want := newTestPaint(260, 160, bg)
		pWant.roundFill(box, 18, fill, fill)

		if !bytes.Equal(got.Pix, want.Pix) {
			t.Errorf("skin %q: card() differs from roundFill()", sk)
		}
	}
}

// surface(3) returns the pack's colors.card when CardSet is true, while other surface levels keep
// their step from walnut and packs without colors.card leave surface(3) unchanged.
func TestCardSurface3UsesPackCardColor(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	old := skinPreview
	t.Cleanup(func() { skinPreview = old })

	t.Run("with colors.card", func(t *testing.T) {
		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testcardcol",
			"name": "Card Color",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#4b6484",
				"card": "#1f334d"
			}
		}`, nil)
		if got, want := surface(3), rgb(0x1f334d); got != want {
			t.Errorf("surface(3) = %v, want %v", got, want)
		}
		if got, want := surface(2), shift(walnut, 12); got != want {
			t.Errorf("surface(2) = %v, want %v", got, want)
		}
		if got, want := surface(4), shift(walnut, 24); got != want {
			t.Errorf("surface(4) = %v, want %v", got, want)
		}
	})

	t.Run("without colors.card", func(t *testing.T) {
		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testnocardcol",
			"name": "No Card Color",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#4b6484"
			}
		}`, nil)
		if got, want := surface(3), shift(walnut, 18); got != want {
			t.Errorf("surface(3) = %v, want %v", got, want)
		}
	})
}

// Each card look attribute (radius, gradient, outline, shadow) changes the pixels it controls.
func TestCardRadiusGradientOutlineShadow(t *testing.T) {
	box := image.Rect(40, 40, 200, 120)

	t.Run("radius", func(t *testing.T) {
		bg := rgb(0x101824)
		fill := rgb(0x243850)

		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testradzero",
			"name": "Square",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#4b6484"
			},
			"card": { "radius": 0 }
		}`, nil)
		pSq, imgSq := newTestPaint(260, 180, bg)
		pSq.card(box, 18, fill)
		if got := imgSq.RGBAAt(41, 41); got != fill {
			t.Errorf("radius 0 corner pixel = %v, want %v", got, fill)
		}

		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testradbig",
			"name": "Round",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#4b6484"
			},
			"card": { "radius": 24 }
		}`, nil)
		pRd, imgRd := newTestPaint(260, 180, bg)
		pRd.card(box, 0, fill)
		if got := imgRd.RGBAAt(41, 41); got != bg {
			t.Errorf("radius 24 corner pixel = %v, want background %v", got, bg)
		}
	})

	t.Run("gradient", func(t *testing.T) {
		bg := rgb(0x101824)
		topCol := rgb(0x284060)
		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testgrad",
			"name": "Gradient",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#4b6484",
				"card": "#284060"
			},
			"card": {
				"radius": 6,
				"fill": "gradient",
				"gradient": "#0a1018"
			}
		}`, nil)
		p, img := newTestPaint(260, 180, bg)
		p.card(box, 18, topCol)
		topPx := img.RGBAAt(120, 41)
		botPx := img.RGBAAt(120, 119)
		if topPx == botPx {
			t.Errorf("gradient top %v equals bottom %v", topPx, botPx)
		}
		if botPx.B >= topPx.B {
			t.Errorf("gradient bottom %v is not darker than top %v", botPx, topPx)
		}
	})

	t.Run("outline", func(t *testing.T) {
		bg := rgb(0x101824)
		fill := rgb(0x1c2a3e)
		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testout",
			"name": "Outline",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#6699cc",
				"card": "#1c2a3e"
			},
			"card": {
				"radius": 0,
				"outline": 2
			}
		}`, nil)
		p, img := newTestPaint(260, 180, bg)
		p.card(box, 18, fill)
		if got, want := img.RGBAAt(40, 80), rgb(0x6699cc); got != want {
			t.Errorf("outline edge pixel = %v, want rules color %v", got, want)
		}
		if got := img.RGBAAt(120, 80); got != fill {
			t.Errorf("outline interior pixel = %v, want %v", got, fill)
		}
	})

	t.Run("shadow", func(t *testing.T) {
		bg := rgb(0xf4f0e8)
		fill := rgb(0xfffaf0)
		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testshad",
			"name": "Shadow",
			"colors": {
				"ground": "#f4f0e8",
				"accent": "#1e56b5",
				"text": "#1d2430",
				"dim": "#4a5260",
				"rules": "#b0a898",
				"card": "#fffaf0"
			},
			"card": {
				"radius": 6,
				"shadow": 0.8
			}
		}`, nil)
		p, img := newTestPaint(260, 180, bg)
		p.card(box, 18, fill)
		below := img.RGBAAt(120, 122)
		if below.R >= bg.R || below.G >= bg.G || below.B >= bg.B {
			t.Errorf("shadow pixel below card = %v, want darker than background %v", below, bg)
		}
		if far := img.RGBAAt(10, 10); far != bg {
			t.Errorf("pixel away from card = %v, want unchanged background %v", far, bg)
		}
	})
}

// A card texture is tiled from the card's top-left corner at its own pixel size and clipped to
// the rounded rectangle.
func TestCardTexture(t *testing.T) {
	bg := rgb(0x101824)
	c0 := rgb(0x142030)
	c1 := rgb(0x283c54)
	texBytes := makeCheckerPNG(t, c0, c1)

	installTestSkinPack(t, `{
		"skin": 1,
		"id": "testtex",
		"name": "Texture",
		"colors": {
			"ground": "#101824",
			"accent": "#f4c45a",
			"text": "#f5f7fa",
			"dim": "#b8c4d4",
			"rules": "#4b6484",
			"card": "#1c2a3e"
		},
		"card": {
			"radius": 18,
			"fill": "texture",
			"texture": "check.png"
		}
	}`, map[string][]byte{"check.png": texBytes})

	box := image.Rect(40, 40, 200, 120)
	p, img := newTestPaint(260, 180, bg)
	p.card(box, 18, rgb(0x1c2a3e))

	if got := img.RGBAAt(60, 60); got != c0 {
		t.Errorf("texture even pixel = %v, want %v", got, c0)
	}
	if got := img.RGBAAt(61, 60); got != c1 {
		t.Errorf("texture odd pixel = %v, want %v", got, c1)
	}
	if got := img.RGBAAt(64, 60); got != c0 {
		t.Errorf("texture tiled pixel = %v, want %v", got, c0)
	}
	if got := img.RGBAAt(41, 41); got != bg {
		t.Errorf("outside rounded corner pixel = %v, want background %v", got, bg)
	}
}

// The drawn dashboard takes Home Assistant's theme when no skin is on, and switches to the skin's
// palette (including colors.on when set) when a skin is active.
func TestDrawnDashboardPaletteWithSkin(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	old := skinPreview
	t.Cleanup(func() { skinPreview = old })

	ha := dashboard.Theme{
		Set:        true,
		Background: rgb(0x112233),
		Card:       rgb(0x223344),
		Text:       rgb(0xeeeeee),
		Sub:        rgb(0x999999),
		Accent:     rgb(0x3366ff),
		Active:     rgb(0xff6600),
		Radius:     12,
	}

	p, _ := newTestPaint(200, 100, rgb(0x000000))
	skinPreview = skinNone
	gotNoSkin := p.palette(ha)
	if gotNoSkin.bg != ha.Background || gotNoSkin.card != ha.Card || gotNoSkin.active != ha.Active || gotNoSkin.rad != 12 {
		t.Errorf("palette with no skin = %+v, want HA theme %+v", gotNoSkin, ha)
	}

	installTestSkinPack(t, `{
		"skin": 1,
		"id": "testpalon",
		"name": "Skin On",
		"colors": {
			"ground": "#101824",
			"accent": "#f4c45a",
			"text": "#f5f7fa",
			"dim": "#b8c4d4",
			"rules": "#4b6484",
			"card": "#1f334d",
			"on": "#52e07c"
		}
	}`, nil)
	gotSkin := p.palette(ha)
	if gotSkin.bg != rgb(0x101824) || gotSkin.card != rgb(0x1f334d) || gotSkin.active != rgb(0x52e07c) {
		t.Errorf("palette with skin (card+on set) = %+v, want skin colors", gotSkin)
	}

	installTestSkinPack(t, `{
		"skin": 1,
		"id": "testpaldef",
		"name": "Skin Default On",
		"colors": {
			"ground": "#101824",
			"accent": "#f4c45a",
			"text": "#f5f7fa",
			"dim": "#b8c4d4",
			"rules": "#4b6484"
		}
	}`, nil)
	gotDefaultOn := p.palette(ha)
	if gotDefaultOn.bg != rgb(0x101824) || gotDefaultOn.active != rgb(0xf4c45a) {
		t.Errorf("palette with skin (default on) = %+v, want bg=#101824 active=#f4c45a", gotDefaultOn)
	}
}

// Each tile on style (fill, outline, glow, brightness) draws its indicator as specified, and
// readability backs off any fill tint that would drop the tile's name below 4.5:1 contrast.
func TestTileOnStylesAndReadability(t *testing.T) {
	box := image.Rect(40, 40, 240, 120)
	bg := rgb(0x101824)
	cardCol := rgb(0x1c2a3e)
	onCol := rgb(0x52e07c)

	makePack := func(t *testing.T, id, style string) dashPal {
		t.Helper()
		installTestSkinPack(t, `{
			"skin": 1,
			"id": "`+id+`",
			"name": "Style `+style+`",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#4b6484",
				"card": "#1c2a3e",
				"on": "#52e07c"
			},
			"card": { "radius": 0 },
			"on": { "style": "`+style+`" }
		}`, nil)
		return dashPal{bg: bg, card: cardCol, text: rgb(0xf5f7fa), sub: rgb(0xb8c4d4), accent: rgb(0xf4c45a), active: onCol, rad: 18}
	}

	litTile := dashboard.Tile{Name: "Desk", On: true}

	t.Run("fill", func(t *testing.T) {
		pal := makePack(t, "testonfill", "fill")
		p, img := newTestPaint(280, 160, bg)
		nameInk, _ := tileInks(litTile, pal)
		p.drawTileCard(box, litTile, pal, false, nameInk)
		if got, want := img.RGBAAt(140, 80), lerp(cardCol, onCol, tileOnTint); got != want {
			t.Errorf("fill interior = %v, want %v", got, want)
		}
		if got := img.RGBAAt(36, 80); got != bg {
			t.Errorf("fill outside = %v, want bg %v", got, bg)
		}
	})

	t.Run("outline", func(t *testing.T) {
		pal := makePack(t, "testonout", "outline")
		p, img := newTestPaint(280, 160, bg)
		nameInk, _ := tileInks(litTile, pal)
		p.drawTileCard(box, litTile, pal, false, nameInk)
		if got := img.RGBAAt(140, 80); got != cardCol {
			t.Errorf("outline interior = %v, want pal.card %v", got, cardCol)
		}
		if got := img.RGBAAt(40, 80); got != onCol {
			t.Errorf("outline border = %v, want on color %v", got, onCol)
		}
		if got := img.RGBAAt(36, 80); got != bg {
			t.Errorf("outline outside = %v, want bg %v", got, bg)
		}
	})

	t.Run("glow", func(t *testing.T) {
		pal := makePack(t, "testonglow", "glow")
		p, img := newTestPaint(280, 160, bg)
		nameInk, _ := tileInks(litTile, pal)
		p.drawTileCard(box, litTile, pal, false, nameInk)
		if got, want := img.RGBAAt(140, 80), lerp(cardCol, onCol, tileOnTint); got != want {
			t.Errorf("glow interior = %v, want %v", got, want)
		}
		if outer := img.RGBAAt(38, 80); outer == bg || outer.G <= bg.G {
			t.Errorf("glow pixel outside card = %v, want tinted toward %v over %v", outer, onCol, bg)
		}
		if far := img.RGBAAt(20, 80); far != bg {
			t.Errorf("far pixel = %v, want unchanged bg %v", far, bg)
		}
	})

	t.Run("brightness with level", func(t *testing.T) {
		pal := makePack(t, "testonbright", "brightness")
		p, img := newTestPaint(280, 160, bg)
		light := dashboard.Tile{
			Name:   "Lamp",
			On:     true,
			Adjust: &dashboard.Adjust{Entity: "light.lamp", Kind: "brightness", Value: 50, Min: 0, Max: 100},
		}
		nameInk, _ := tileInks(light, pal)
		p.drawTileCard(box, light, pal, false, nameInk)
		if got, want := img.RGBAAt(90, 80), lerp(cardCol, onCol, 0.35); got != want {
			t.Errorf("brightness lit half = %v, want %v", got, want)
		}
		if got := img.RGBAAt(190, 80); got != cardCol {
			t.Errorf("brightness unlit half = %v, want pal.card %v", got, cardCol)
		}
	})

	t.Run("brightness without level falls back to fill", func(t *testing.T) {
		pal := makePack(t, "testonbrightfall", "brightness")
		p, img := newTestPaint(280, 160, bg)
		nameInk, _ := tileInks(litTile, pal)
		p.drawTileCard(box, litTile, pal, false, nameInk)
		want := lerp(cardCol, onCol, tileOnTint)
		if got := img.RGBAAt(90, 80); got != want {
			t.Errorf("fallback left = %v, want %v", got, want)
		}
		if got := img.RGBAAt(190, 80); got != want {
			t.Errorf("fallback right = %v, want %v", got, want)
		}
	})

	t.Run("readability steps tint back to 4.5:1", func(t *testing.T) {
		base := rgb(0x48505a)
		bright := rgb(0xffffff)
		ink := rgb(0xffffff)
		raw := lerp(base, bright, 0.35)
		if colorContrast(ink, raw) >= 4.5 {
			t.Fatalf("test setup error: raw contrast = %.2f, want < 4.5", colorContrast(ink, raw))
		}
		got := readableOnTint(base, bright, ink, 0.35)
		if got == raw {
			t.Errorf("readableOnTint did not step tint back from %v", raw)
		}
		if c := colorContrast(ink, got); c < 4.5 {
			t.Errorf("readableOnTint contrast = %.2f, want >= 4.5", c)
		}

		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testread",
			"name": "Readable",
			"colors": {
				"ground": "#101824",
				"accent": "#ffe082",
				"text": "#ffffff",
				"dim": "#dce4ee",
				"rules": "#4b6484",
				"card": "#48505a",
				"on": "#ffffff"
			},
			"card": { "radius": 0 },
			"on": { "style": "brightness" }
		}`, nil)
		pal := dashPal{bg: bg, card: base, text: ink, sub: rgb(0xdce4ee), accent: rgb(0xffe082), active: bright, rad: 0}
		light := dashboard.Tile{
			Name:   "Bright",
			On:     true,
			Adjust: &dashboard.Adjust{Entity: "light.bright", Kind: "brightness", Value: 60, Min: 0, Max: 100},
		}
		p, img := newTestPaint(280, 160, bg)
		p.drawTileCard(box, light, pal, false, ink)
		px := img.RGBAAt(80, 80)
		if c := colorContrast(ink, px); c < 4.5 {
			t.Errorf("drawn brightness fill %v contrast against %v = %.2f, want >= 4.5", px, ink, c)
		}
	})
}

// With no skin, or with a built-in skin whose pack sets no card fields, cardTwo() draws
// byte-for-byte identically to roundFill().
func TestCardTwoNoPackMatchesRoundFill(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	old := skinPreview
	t.Cleanup(func() { skinPreview = old })

	bg := rgb(0x101824)
	top := rgb(0x283a52)
	bot := rgb(0x1a2636)
	box := image.Rect(20, 20, 220, 120)

	for _, sk := range []string{skinNone, skinPrairie} {
		skinPreview = sk
		pGot, got := newTestPaint(260, 160, bg)
		pGot.cardTwo(box, 18, top, bot)

		pWant, want := newTestPaint(260, 160, bg)
		pWant.roundFill(box, 18, top, bot)

		if !bytes.Equal(got.Pix, want.Pix) {
			t.Errorf("skin %q: cardTwo() differs from roundFill()", sk)
		}
	}
}

// cardTwo applies a pack's radius, outline, gradient, and solid flat-fill overrides to two-color
// cards.
func TestCardTwoRadiusOutlineGradientAndSolid(t *testing.T) {
	box := image.Rect(40, 40, 200, 120)
	bg := rgb(0x101824)
	top := rgb(0x284060)
	bot := rgb(0x385878)

	t.Run("radius and outline", func(t *testing.T) {
		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testtwoout",
			"name": "Two Outline",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#6699cc",
				"card": "#284060"
			},
			"card": {
				"radius": 0,
				"outline": 2
			}
		}`, nil)
		p, img := newTestPaint(260, 180, bg)
		p.cardTwo(box, 18, top, bot)
		if got, want := img.RGBAAt(40, 80), rgb(0x6699cc); got != want {
			t.Errorf("cardTwo outline edge = %v, want rules color %v", got, want)
		}
		if got := img.RGBAAt(42, 42); got == bg {
			t.Errorf("cardTwo radius 0 corner = %v, want filled", got)
		}
	})

	t.Run("gradient uses pack gradient color", func(t *testing.T) {
		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testtwograd",
			"name": "Two Gradient",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#4b6484",
				"card": "#284060"
			},
			"card": {
				"radius": 6,
				"fill": "gradient",
				"gradient": "#0a1018"
			}
		}`, nil)
		p, img := newTestPaint(260, 180, bg)
		p.cardTwo(box, 18, top, bot)
		topPx := img.RGBAAt(120, 41)
		botPx := img.RGBAAt(120, 119)
		if botPx.B >= topPx.B {
			t.Errorf("cardTwo gradient bottom %v is not darker than top %v", botPx, topPx)
		}
		if botPx.B >= bot.B {
			t.Errorf("cardTwo gradient bottom %v did not replace caller bottom %v", botPx, bot)
		}
	})

	t.Run("solid flattens two-color card to top", func(t *testing.T) {
		installTestSkinPack(t, `{
			"skin": 1,
			"id": "testtwosolid",
			"name": "Two Solid",
			"colors": {
				"ground": "#101824",
				"accent": "#f4c45a",
				"text": "#f5f7fa",
				"dim": "#b8c4d4",
				"rules": "#4b6484",
				"card": "#284060"
			},
			"card": {
				"fill": "solid"
			}
		}`, nil)
		p, img := newTestPaint(260, 180, bg)
		p.cardTwo(box, 18, top, bot)
		topPx := img.RGBAAt(120, 41)
		botPx := img.RGBAAt(120, 119)
		if topPx != top || botPx != top {
			t.Errorf("cardTwo solid pixels top=%v bot=%v, want both %v", topPx, botPx, top)
		}
	})
}

// A skin pack with background.kind "image" draws its scaled image behind the drawn dashboard on
// rectangular screens while leaving the round Spot screen's plain background unchanged.
func TestDashBackgroundImage(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	bgImgCol := rgb(0x14263a)
	bgPNG := makeSolidPNG(t, 16, 16, bgImgCol)

	installTestSkinPack(t, `{
		"skin": 1,
		"id": "testdashbgimg",
		"name": "Dash Image",
		"colors": {
			"ground": "#101824",
			"accent": "#f4c45a",
			"text": "#f5f7fa",
			"dim": "#b8c4d4",
			"rules": "#4b6484",
			"card": "#1f334d"
		},
		"background": {
			"kind": "image",
			"image": "bg.png"
		}
	}`, map[string][]byte{"bg.png": bgPNG})

	drawn := dashboard.Drawn{
		Sections: []dashboard.Section{
			{Blocks: []dashboard.Block{{Tiles: []dashboard.Tile{{Name: "Desk", On: false}}}}},
		},
	}

	p, img := newTestPaint(320, 200, rgb(0x000000))
	p.dashPage(drawn, 0, dashAdjusting{}, img.Rect, "", "")
	if got := img.RGBAAt(4, 4); got != bgImgCol {
		t.Errorf("dashPage image background pixel = %v, want %v", got, bgImgCol)
	}

	pSpot, imgSpot := newTestPaint(320, 200, rgb(0x000000))
	pSpot.round = true
	pSpot.dashPage(drawn, 0, dashAdjusting{}, imgSpot.Rect, "", "")
	if got, want := imgSpot.RGBAAt(4, 4), rgb(0x101824); got != want {
		t.Errorf("Spot dashPage background pixel = %v, want plain ground %v", got, want)
	}
}

// loadSkinPackFromFS reads pack files from skinpacks/<id>/ keyed by base name and passes them
// through skinpack.Parse, while packs without a directory load with nil files.
func TestLoadSkinPackFiles(t *testing.T) {
	texPNG := makeSolidPNG(t, 8, 8, rgb(0x1c2a3e))
	manifest := `{
		"skin": 1,
		"id": "sample",
		"name": "Sample",
		"colors": {
			"ground": "#101824",
			"accent": "#f4c45a",
			"text": "#f5f7fa",
			"dim": "#b8c4d4",
			"rules": "#4b6484",
			"card": "#1c2a3e"
		},
		"card": {
			"radius": 4,
			"fill": "texture",
			"texture": "grain.png"
		}
	}`
	plainManifest := `{
		"skin": 1,
		"id": "plain",
		"name": "Plain",
		"colors": {
			"ground": "#101824",
			"accent": "#f4c45a",
			"text": "#f5f7fa",
			"dim": "#b8c4d4",
			"rules": "#4b6484"
		}
	}`

	fsys := fstest.MapFS{
		"skinpacks/sample.json":      &fstest.MapFile{Data: []byte(manifest)},
		"skinpacks/sample/grain.png": &fstest.MapFile{Data: texPNG},
		"skinpacks/plain.json":       &fstest.MapFile{Data: []byte(plainManifest)},
	}
	opt := skinpack.Options{KnownFont: skinKnownFont}

	pack, warnings, err := loadSkinPackFromFS(fsys, "sample", opt)
	if err != nil {
		t.Fatalf("loadSkinPackFromFS(sample): %v", err)
	}
	if len(warnings) > 0 {
		t.Errorf("loadSkinPackFromFS(sample) warnings = %v", warnings)
	}
	if !bytes.Equal(pack.Files["grain.png"], texPNG) {
		t.Errorf("pack.Files[grain.png] len = %d, want %d", len(pack.Files["grain.png"]), len(texPNG))
	}

	plain, warnings, err := loadSkinPackFromFS(fsys, "plain", opt)
	if err != nil {
		t.Fatalf("loadSkinPackFromFS(plain): %v", err)
	}
	if len(warnings) > 0 {
		t.Errorf("loadSkinPackFromFS(plain) warnings = %v", warnings)
	}
	if len(plain.Files) != 0 {
		t.Errorf("plain pack has unexpected files: %v", plain.Files)
	}
}

// TestSeeThroughBackgroundSitsOnTheGround: a background picture's clear parts show the pack's ground,
// as the readability check measured them, not black.
func TestSeeThroughBackgroundSitsOnTheGround(t *testing.T) {
	clear := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	var buf bytes.Buffer
	if err := png.Encode(&buf, clear); err != nil {
		t.Fatal(err)
	}
	p := installTestSkinPack(t, `{"skin":1,"id":"seethrough","name":"See through","colors":{"ground":"#efe8d8","accent":"#1d4f91","text":"#1f2328","dim":"#4f5661","rules":"#cfc5b0"},"background":{"kind":"image","image":"clear.png"}}`,
		map[string][]byte{"clear.png": buf.Bytes()})
	img := skinBgImage(p, 64, 32)
	if img == nil {
		t.Fatal("no background image")
	}
	if got, want := img.RGBAAt(10, 10), rgb(0xefe8d8); got != want {
		t.Errorf("a clear part of the picture is %v, want the ground %v", got, want)
	}
}
