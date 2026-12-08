//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// previewRadioBackground draws a plain classic-radio-like cabinet background in memory (walnut wood
// bezel, dark brushed dial panel, subtle amber tuning scale ticks and needle, and recessed lower
// control deck) and encodes it as a PNG. Used by tests and golden previews so no binary asset is
// checked in.
func previewRadioBackground(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	wood := color.RGBA{0x2b, 0x1e, 0x16, 0xff}
	woodEdge := color.RGBA{0x3d, 0x2b, 0x1f, 0xff}
	dial := color.RGBA{0x16, 0x13, 0x11, 0xff}
	deck := color.RGBA{0x1d, 0x17, 0x13, 0xff}
	tick := color.RGBA{0x6a, 0x4b, 0x28, 0xff}
	needle := color.RGBA{0xd9, 0x8a, 0x2b, 0xff}
	grille := color.RGBA{0x12, 0x0f, 0x0d, 0xff}

	draw.Draw(img, img.Bounds(), image.NewUniform(wood), image.Point{}, draw.Src)
	padX, padY := w/24, h/18
	panel := image.Rect(padX, padY, w-padX, h-padY)
	draw.Draw(img, panel.Inset(-2), image.NewUniform(woodEdge), image.Point{}, draw.Src)
	draw.Draw(img, panel, image.NewUniform(dial), image.Point{}, draw.Src)

	// Subtle horizontal tuning scale across the middle band of the cabinet.
	bandY := h * 52 / 100
	scaleL, scaleR := w*16/100, w*84/100
	draw.Draw(img, image.Rect(scaleL, bandY, scaleR, bandY+2), image.NewUniform(tick), image.Point{}, draw.Src)
	for i := 0; i <= 16; i++ {
		x := scaleL + (scaleR-scaleL)*i/16
		th := 6
		if i%4 == 0 {
			th = 11
		}
		draw.Draw(img, image.Rect(x, bandY-th, x+2, bandY+th), image.NewUniform(tick), image.Point{}, draw.Src)
	}
	nx := scaleL + (scaleR-scaleL)*62/100
	draw.Draw(img, image.Rect(nx-1, bandY-14, nx+2, bandY+14), image.NewUniform(needle), image.Point{}, draw.Src)

	// Recessed lower control deck with quiet speaker-grille ribs.
	deckTop := h * 62 / 100
	draw.Draw(img, image.Rect(panel.Min.X, deckTop, panel.Max.X, panel.Max.Y), image.NewUniform(deck), image.Point{}, draw.Src)
	for y := deckTop + 6; y < panel.Max.Y-4; y += 8 {
		draw.Draw(img, image.Rect(panel.Min.X+8, y, panel.Max.X-8, y+2), image.NewUniform(grille), image.Point{}, draw.Src)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// previewRadioCanvas returns a classic-radio-like canvas block, its programmatically-drawn PNG
// background, and the sceneImages lookup for Show (round=false) or Spot (round=true) previews and
// tests.
func previewRadioCanvas(round bool) (addonapi.Block, []byte, sceneImages) {
	var bg []byte
	var root addonapi.Block
	if round {
		bg = previewRadioBackground(480, 480)
		title := addonapi.Title("KXYZ 101.1")
		title.Bold = true
		title.Align = "center"
		track := addonapi.Text("Take It Easy")
		track.Align = "center"
		root = addonapi.Canvas("radio_bg", "saira",
			addonapi.CanvasSlot("station", 0.20, 0.20, 0.60, 0.12, title, "#f4e3c1"),
			addonapi.CanvasSlot("track", 0.16, 0.34, 0.68, 0.10, track, "#d4c3a3"),
			addonapi.CanvasSlot("dial", 0.15, 0.48, 0.70, 0.08, addonapi.Progress(0.62)),
			addonapi.CanvasSlot("prev", 0.18, 0.62, 0.18, 0.14, addonapi.Button("prev", "", "mdi:skip-previous")),
			addonapi.CanvasSlot("play", 0.40, 0.62, 0.20, 0.14, addonapi.Button("play", "", "mdi:play")),
			addonapi.CanvasSlot("next", 0.64, 0.62, 0.18, 0.14, addonapi.Button("next", "", "mdi:skip-next")),
		)
	} else {
		bg = previewRadioBackground(960, 480)
		title := addonapi.Title("KXYZ 101.1 FM")
		title.Bold = true
		title.Align = "center"
		track := addonapi.Text("Take It Easy · Eagles")
		track.Align = "center"
		root = addonapi.Canvas("radio_bg", "saira",
			addonapi.CanvasSlot("station", 0.08, 0.16, 0.84, 0.14, title, "#f4e3c1"),
			addonapi.CanvasSlot("track", 0.12, 0.31, 0.76, 0.10, track, "#d4c3a3"),
			addonapi.CanvasSlot("dial", 0.14, 0.48, 0.72, 0.08, addonapi.Progress(0.62)),
			addonapi.CanvasSlot("prev", 0.16, 0.68, 0.18, 0.16, addonapi.Button("prev", "Prev", "mdi:skip-previous")),
			addonapi.CanvasSlot("play", 0.40, 0.68, 0.20, 0.16, addonapi.Button("play", "Play", "mdi:play")),
			addonapi.CanvasSlot("next", 0.66, 0.68, 0.18, 0.16, addonapi.Button("next", "Next", "mdi:skip-next")),
		)
	}
	imgs := func(b *addonapi.Block) ([]byte, string, bool) {
		if b != nil && b.Name == "radio_bg" {
			return bg, "preview/radio_bg", true
		}
		return nil, "", false
	}
	return root, bg, imgs
}

// solidTestPNG encodes a solid w by h PNG of color c for canvas tests.
func solidTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// addonapi.LookFonts stays in lockstep with the device's shipped skin fonts (SkinFontKnown) so
// ValidLook and the display agree on every font a canvas may ask for.
func TestLookFontsMatchSkinFontKnown(t *testing.T) {
	for _, f := range addonapi.LookFonts {
		if !SkinFontKnown(f) {
			t.Errorf("addonapi.LookFonts lists %q, which SkinFontKnown rejects", f)
		}
	}
	for _, fam := range fonts.Families() {
		if strings.HasPrefix(fam.Value, "own:") {
			continue
		}
		if !addonapi.ValidLookFont(fam.Value) {
			t.Errorf("built-in font %q is missing from addonapi.LookFonts", fam.Value)
		}
	}
	for _, sf := range []string{fonts.Antonio, fonts.C64} {
		if !addonapi.ValidLookFont(sf) {
			t.Errorf("skin font %q is missing from addonapi.LookFonts", sf)
		}
	}
}

// A canvas scene draws its background cover across the whole screen and renders its slots cleanly
// on Show 5, Show 8 and Spot.
func TestCanvasDrawnShowAndSpot(t *testing.T) {
	at := time.Date(2026, 6, 1, 10, 9, 0, 0, time.Local)

	showCanvas, showBg, showImgs := previewRadioCanvas(false)
	showJSON, err := addonapi.Marshal(showCanvas)
	if err != nil {
		t.Fatal(err)
	}
	if err := addonapi.ValidLook(showJSON, map[string][]byte{"radio_bg.png": showBg}, addonapi.LookOptions{Width: 960, Height: 480, Face: true, ShowTime: true}); err != nil {
		t.Fatalf("Show preview canvas failed ValidLook: %v", err)
	}
	for _, screen := range []string{"show5", "show8"} {
		img, err := RenderAddonFace(screen, "Radio", true, at, showCanvas, showImgs, nil)
		if err != nil {
			t.Fatalf("RenderAddonFace(%s): %v", screen, err)
		}
		want := AddonScreens[screen]
		if img.Bounds().Dx() != want.X || img.Bounds().Dy() != want.Y {
			t.Fatalf("%s size = %v, want %v", screen, img.Bounds().Size(), want)
		}
		// Outer corner pixel must be painted by the walnut wood bezel background (#2b1e16), proving
		// the canvas drew its cover background edge-to-edge rather than inside inset margins.
		corner := img.RGBAAt(2, 2)
		if corner.R < 0x20 || corner.R > 0x35 || corner.G < 0x15 || corner.G > 0x28 {
			t.Errorf("%s top-left pixel = %v, expected walnut background bezel", screen, corner)
		}
	}

	spotCanvas, spotBg, spotImgs := previewRadioCanvas(true)
	spotJSON, err := addonapi.Marshal(spotCanvas)
	if err != nil {
		t.Fatal(err)
	}
	if err := addonapi.ValidLook(spotJSON, map[string][]byte{"radio_bg.png": spotBg}, addonapi.LookOptions{Round: true, Face: true, ShowTime: true}); err != nil {
		t.Fatalf("Spot preview canvas failed ValidLook: %v", err)
	}
	img, err := RenderAddonFace("spot", "Radio", true, at, spotCanvas, spotImgs, nil)
	if err != nil {
		t.Fatalf("RenderAddonFace(spot): %v", err)
	}
	if img.Bounds().Dx() != 480 || img.Bounds().Dy() != 480 {
		t.Fatalf("spot size = %v, want 480x480", img.Bounds().Size())
	}
	// Inside the circle, near the top-left of the dial panel, background must be drawn.
	px := img.RGBAAt(240, 240)
	if px == (color.RGBA{}) {
		t.Error("spot center pixel is empty")
	}
}

// A text slot whose contrast against the decoded background pixels under its box falls below 4.5:1
// gets the theme's soft dark rounded backing and theme text color; a high-contrast text slot draws
// directly on the background with no backing.
func TestCanvasReadabilityFallback(t *testing.T) {
	light := color.RGBA{0xf0, 0xec, 0xe4, 0xff}
	bg := solidTestPNG(t, 480, 240, light)
	imgs := func(b *addonapi.Block) ([]byte, string, bool) {
		if b != nil && b.Name == "light_bg" {
			return bg, "test/light_bg", true
		}
		return nil, "", false
	}
	low := addonapi.Title("Low")
	low.Align = "start"
	high := addonapi.Title("High")
	high.Align = "start"
	root := addonapi.Canvas("light_bg", "",
		// #dcd8d0 on #f0ece4 reads at ~1.2:1 -> triggers soft dark backing fallback.
		addonapi.CanvasSlot("low", 0.10, 0.25, 0.35, 0.18, low, "#dcd8d0"),
		// #181410 on #f0ece4 reads at ~15.5:1 -> drawn directly with no backing.
		addonapi.CanvasSlot("high", 0.55, 0.25, 0.35, 0.18, high, "#181410"),
	)
	img, err := RenderAddonFace("show5", "Radio", false, time.Time{}, root, imgs, nil)
	if err != nil {
		t.Fatalf("RenderAddonFace: %v", err)
	}

	// Sample the right side of each slot box (away from the left-aligned short word):
	// low's slot (x: 96..432, y: 120..206) must be darkened by the theme's soft backing;
	// high's slot (x: 528..864, y: 120..206) must keep the bright #f0ece4 background untouched.
	lowBgPx := img.RGBAAt(410, 163)
	if lowBgPx.R >= 160 || lowBgPx.G >= 160 || lowBgPx.B >= 160 {
		t.Errorf("low-contrast slot pixel (410, 163) = %v; expected soft dark backing behind unreadable text", lowBgPx)
	}
	highBgPx := img.RGBAAt(840, 163)
	if highBgPx != light {
		t.Errorf("high-contrast slot pixel (840, 163) = %v, want untouched background %v", highBgPx, light)
	}
}

// Any tappable slot smaller than the device's button height (sceneMetrics.button) is grown around
// its center to at least that size in both width and height, and receives taps there.
func TestCanvasSmallTappableSlotGrown(t *testing.T) {
	for _, tc := range []struct {
		name  string
		w, h  int
		round bool
	}{
		{"show5", 960, 480, false},
		{"spot", 480, 480, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := image.NewRGBA(image.Rect(0, 0, tc.w, tc.h))
			p := &paint{dst: img, w: tc.w, h: tc.h, round: tc.round}
			if !tc.round {
				p.sNum, p.sDen = tc.w, 960
			}
			m := p.sceneMetrics()
			// A tiny slot: ~2% wide by 3% tall (well under m.button on both Show and Spot).
			root := addonapi.Canvas("", "",
				addonapi.CanvasSlot("tiny", 0.49, 0.65, 0.02, 0.03, addonapi.Button("tiny", "Go", "")),
			)
			room := image.Rect(0, 0, tc.w, tc.h)
			lay := p.layoutScene(&root, room, false, nil)
			var btn *sceneBox
			for i := range lay.boxes {
				if lay.boxes[i].tap == "tiny" {
					btn = &lay.boxes[i]
					break
				}
			}
			if btn == nil {
				t.Fatal("tiny button slot not laid out")
			}
			if btn.r.Dx() < m.button || btn.r.Dy() < m.button {
				t.Errorf("grown button size = %dx%d, want at least %dx%d", btn.r.Dx(), btn.r.Dy(), m.button, m.button)
			}
			origCenter := image.Pt(int(0.50*float64(tc.w)), int(0.665*float64(tc.h)))
			gotCenter := image.Pt(btn.r.Min.X+btn.r.Dx()/2, btn.r.Min.Y+btn.r.Dy()/2)
			if dx, dy := gotCenter.X-origCenter.X, gotCenter.Y-origCenter.Y; dx < -2 || dx > 2 || dy < -2 || dy > 2 {
				t.Errorf("grown button center = %v, want near %v", gotCenter, origCenter)
			}
			if hit := lay.tapAt(gotCenter, 0, nil, image.Point{}); hit != "tiny" {
				t.Errorf("tapAt(%v) = %q, want %q", gotCenter, hit, "tiny")
			}
		})
	}
}

// On the Spot, a canvas slot extending outside the 480x480 circle is refused with bad_request,
// and on any screen a canvas is refused on an ordinary (non-full) page or card.
func TestCanvasSpotCircleAndSurfaceRefusal(t *testing.T) {
	outside := addonapi.Canvas("", "",
		addonapi.CanvasSlot("corner", 0.02, 0.02, 0.20, 0.15, addonapi.Title("Out"), "#ffffff"),
	)
	if _, err := RenderAddonFace("spot", "Radio", false, time.Time{}, outside, nil, nil); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("RenderAddonFace(spot) outside circle: want bad_request, got %v", err)
	}
	if _, err := RenderAddonSceneAs("spot", "Radio", addonapi.OnPage, "", false, true, outside, nil, nil); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("RenderAddonSceneAs(spot, full) outside circle: want bad_request, got %v", err)
	}

	good := addonapi.Canvas("", "",
		addonapi.CanvasSlot("station", 0.10, 0.25, 0.80, 0.15, addonapi.Title("KXYZ"), "#ffffff"),
	)
	if _, err := RenderAddonSceneAs("show5", "Radio", addonapi.OnPage, "", false, false, good, nil, nil); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("RenderAddonSceneAs(show5, !full): want bad_request, got %v", err)
	}
	if _, err := RenderAddonSceneAs("show5", "Radio", addonapi.OnCard, "", false, false, good, nil, nil); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("RenderAddonSceneAs(show5, card): want bad_request, got %v", err)
	}
	if _, err := RenderAddonSceneAs("show5", "Radio", addonapi.OnPage, "", false, true, good, nil, nil); err != nil {
		t.Fatalf("RenderAddonSceneAs(show5, full): unexpected error %v", err)
	}
}
