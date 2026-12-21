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

// A grown tappable canvas slot stays clear of the Show's status pill and small time overlay, and
// stays inside the Spot's inscribed circle, shifting rather than shrinking below button size where
// possible.
func TestCanvasGrownTappableStaysInAllowedArea(t *testing.T) {
	// Show 5 face with small time: tiny button right below status pill and tiny button right beside
	// small time must both grow to full button size without overlapping either reserved zone.
	img := image.NewRGBA(image.Rect(0, 0, 960, 480))
	p := &paint{dst: img, w: 960, h: 480, sNum: 960, sDen: 960}
	m := p.sceneMetrics()
	room := image.Rect(0, 0, 960, 480)
	surf := canvasSurface{face: true, showTime: true}
	zones := p.canvasReservedZones(room, surf)
	root := addonapi.Canvas("", "",
		// Valid slot just below Show's 36 px status pill (y = 38/480).
		addonapi.CanvasSlot("below_pill", 0.49, 38.0/480.0, 0.02, 0.03, addonapi.Button("below_pill", "P", "")),
		// Valid slot just right of Show's small time (x = 200/960).
		addonapi.CanvasSlot("by_time", 200.0/960.0, 20.0/480.0, 0.02, 0.03, addonapi.Button("by_time", "T", "")),
	)
	if err := addonapi.ValidCanvas(root, addonapi.LookOptions{Width: 960, Height: 480, Face: true, ShowTime: true}, nil); err != nil {
		t.Fatalf("test canvas failed ValidCanvas: %v", err)
	}
	lay := p.layoutCanvasFor(&root, room, surf, nil)
	found := 0
	for _, b := range lay.boxes {
		if b.tap != "below_pill" && b.tap != "by_time" {
			continue
		}
		found++
		if b.r.Dx() < m.button || b.r.Dy() < m.button {
			t.Errorf("%s shrank below button size: %v (want >= %d)", b.tap, b.r, m.button)
		}
		for _, z := range zones {
			if b.r.Overlaps(z) {
				t.Errorf("%s grown box %v overlaps reserved zone %v", b.tap, b.r, z)
			}
		}
	}
	if found != 2 {
		t.Fatalf("laid out %d buttons, want 2", found)
	}

	// Spot face: tiny button near the circle's inner rim must grow to full button size and stay
	// completely inside the 480x480 circle.
	spotImg := image.NewRGBA(image.Rect(0, 0, 480, 480))
	sp := &paint{dst: spotImg, w: 480, h: 480, round: true}
	sm := sp.sceneMetrics()
	sRoom := image.Rect(0, 0, 480, 480)
	spotRoot := addonapi.Canvas("", "",
		addonapi.CanvasSlot("rim", 74.0/480.0, 100.0/480.0, 10.0/480.0, 10.0/480.0, addonapi.Button("rim", "R", "")),
	)
	if err := addonapi.ValidCanvas(spotRoot, addonapi.LookOptions{Width: 480, Height: 480, Round: true, Face: true}, nil); err != nil {
		t.Fatalf("spot rim test canvas failed ValidCanvas: %v", err)
	}
	sLay := sp.layoutCanvasFor(&spotRoot, sRoom, canvasSurface{face: true}, nil)
	var rimBox *sceneBox
	for i := range sLay.boxes {
		if sLay.boxes[i].tap == "rim" {
			rimBox = &sLay.boxes[i]
			break
		}
	}
	if rimBox == nil {
		t.Fatal("spot rim button not laid out")
	}
	if rimBox.r.Dx() < sm.button || rimBox.r.Dy() < sm.button {
		t.Errorf("spot rim button shrank: %v (want >= %d)", rimBox.r, sm.button)
	}
	if !rectInCircle(rimBox.r, sRoom) {
		t.Errorf("spot rim button %v extends outside the 480x480 circle", rimBox.r)
	}
}

// When drawCanvasText adds readability backing padding (padX), lines are re-wrapped/fitted to the
// inner width rather than overflowing into the padding or getting clipped at the box edge.
func TestCanvasTextBackingRefitsToInnerWidth(t *testing.T) {
	light := color.RGBA{0xf0, 0xec, 0xe4, 0xff}
	bg := solidTestPNG(t, 480, 240, light)
	imgs := func(b *addonapi.Block) ([]byte, string, bool) {
		if b != nil && b.Name == "light_bg" {
			return bg, "test/light_bg", true
		}
		return nil, "", false
	}
	// Narrow slot with low-contrast text that fills the full width; readability backing adds padX=8
	// on both sides, so refitted text must stay clear of the right padding band.
	txt := addonapi.Text("WWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWW")
	txt.MaxLines = 1
	txt.Align = "start"
	root := addonapi.Canvas("light_bg", "",
		addonapi.CanvasSlot("wide", 0.20, 0.30, 0.25, 0.14, txt, "#dcd8d0"),
	)
	img, err := RenderAddonFace("show5", "Radio", false, time.Time{}, root, imgs, nil)
	if err != nil {
		t.Fatalf("RenderAddonFace: %v", err)
	}
	// Slot pixel rect on 960x480: x in [192, 432), y in [144, 211), padX = 8 -> right padding x in [424, 432).
	// Every pixel in the inner right padding strip [426, 430) around vertical mid should match the
	// uniform backing color (no bright cream text glyphs spilling into the right padding).
	backing := img.RGBAAt(194, 177) // inside left padding strip [192, 200)
	for x := 426; x <= 429; x++ {
		for y := 160; y <= 195; y++ {
			if px := img.RGBAAt(x, y); px != backing {
				t.Fatalf("text glyph spilled into right backing padding at (%d,%d): got %v, backing %v", x, y, px, backing)
			}
		}
	}
}

// When drawCanvasText re-wraps inside the readability backing, a positive MaxLines is also capped
// to the number of lines that fit in the box height, ellipsizing the last line instead of
// overflowing the slot.
func TestCanvasTextBackingCapsMaxLinesToBoxHeight(t *testing.T) {
	room := image.Rect(0, 0, 960, 480)
	light := color.RGBA{0xf0, 0xec, 0xe4, 0xff}
	dst := image.NewRGBA(room)
	draw.Draw(dst, room, image.NewUniform(light), image.Point{}, draw.Src)
	bgImg := image.NewRGBA(room)
	draw.Draw(bgImg, room, image.NewUniform(light), image.Point{}, draw.Src)

	p := &paint{dst: dst, w: 960, h: 480, sNum: 960, sDen: 960}
	f := sceneFace(p.faceKey(), p.sceneMetrics().text[sceneSize(addonapi.SizeBody)], false)
	lh := lineH(f)
	if lh <= 0 {
		t.Fatalf("unexpected line height %d", lh)
	}

	txt := addonapi.Text("One two three four five six seven eight nine ten eleven twelve thirteen fourteen")
	txt.MaxLines = 3
	txt.Align = "start"
	box := &sceneBox{
		b:            &txt,
		face:         f,
		canvasText:   true,
		hasTextColor: true,
		textColor:    color.RGBA{0xdc, 0xd8, 0xd0, 0xff},
	}

	// Box fits only 1 line vertically even though MaxLines is 3: re-wrap must cap to 1 line with ellipsis.
	r := image.Rect(100, 120, 340, 120+lh+lh/2)
	inner := image.Rect(r.Min.X+p.s(8), r.Min.Y, r.Max.X-p.s(8), r.Max.Y)
	lines := p.refitCanvasText(box, inner, lh)
	if len(lines) != 1 || !strings.HasSuffix(lines[0], "…") {
		t.Fatalf("refitCanvasText(1-line box, MaxLines=3) = %q, want 1 ellipsized line", lines)
	}

	// When the box fits more lines than MaxLines, MaxLines still bounds the line count.
	txt2 := txt
	txt2.MaxLines = 2
	box2 := *box
	box2.b = &txt2
	tallInner := image.Rect(inner.Min.X, inner.Min.Y, inner.Max.X, inner.Min.Y+5*lh)
	lines2 := p.refitCanvasText(&box2, tallInner, lh)
	if len(lines2) != 2 || !strings.HasSuffix(lines2[1], "…") {
		t.Fatalf("refitCanvasText(5-line box, MaxLines=2) = %q, want 2 ellipsized lines", lines2)
	}

	// Drawing directly on an unclipped canvas must not paint any glyphs below r.Max.Y.
	p.drawCanvasText(box, r, room, themePalette(), bgImg)
	for y := r.Max.Y; y < min(r.Max.Y+2*lh, room.Max.Y); y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if px := dst.RGBAAt(x, y); px != light {
				t.Fatalf("text overflowed below slot at (%d,%d): got %v, want %v", x, y, px, light)
			}
		}
	}
}

// A pressed image slot (look2): its picture stays at the slot's own box, an invisible box grown to the
// button size takes the tap and sends the slot's id, and that box draws nothing.
func TestCanvasPressedImageSlot(t *testing.T) {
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
			s := addonapi.CanvasSlot("next", 0.47, 0.62, 0.06, 0.04, addonapi.ImageNamed("leds"))
			s.Press = true
			root := addonapi.Canvas("", "", s)
			room := image.Rect(0, 0, tc.w, tc.h)
			lay := p.layoutScene(&root, room, false, nil)
			own := slotPixelRect(room, s.Box)
			var hit *sceneBox
			for i := range lay.boxes {
				b := &lay.boxes[i]
				if b.hit {
					hit = b
				} else if b.b != nil && b.b.Type == addonapi.BlockImage && b.r != own {
					t.Errorf("the picture was laid out at %v, want its own box %v", b.r, own)
				}
			}
			if hit == nil || hit.tap != "next" {
				t.Fatalf("no tap box for the pressed slot: %+v", hit)
			}
			if hit.r.Dx() < m.button || hit.r.Dy() < m.button {
				t.Errorf("tap box %dx%d, want at least %dx%d", hit.r.Dx(), hit.r.Dy(), m.button, m.button)
			}
			c := image.Pt(own.Min.X+own.Dx()/2, own.Min.Y+own.Dy()/2)
			if id, step, b := lay.tapStepAt(c, 0, nil, image.Point{}); id != "next" || step != 0 || b != nil {
				t.Errorf("tapStepAt = %q, %d, %v; want next, 0, nil (a touch)", id, step, b)
			}
			before := append([]uint8(nil), img.Pix...)
			p.drawBox(hit, hit.r, room, lay.font, m, scenePalette{}, nil, nil, nil)
			if string(before) != string(img.Pix) {
				t.Error("the tap box drew something")
			}

			plain := addonapi.Canvas("", "", addonapi.CanvasSlot("art", 0.47, 0.62, 0.06, 0.04, addonapi.ImageNamed("leds")))
			if id := p.layoutScene(&plain, room, false, nil).tapAt(c, 0, nil, image.Point{}); id != "" {
				t.Errorf("an image slot without press took a tap: %q", id)
			}
		})
	}
}
