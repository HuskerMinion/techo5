package addonapi

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"
)

// solidPNG encodes a solid w by h PNG of color c for ValidLook tests.
func solidPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// mustLookJSON marshals a Block for ValidLook.
func mustLookJSON(t *testing.T, b Block) []byte {
	t.Helper()
	raw, err := Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestValidLook(t *testing.T) {
	darkBg := solidPNG(t, 480, 240, color.RGBA{0x18, 0x16, 0x14, 0xff})
	lightBg := solidPNG(t, 480, 240, color.RGBA{0xf2, 0xee, 0xe8, 0xff})

	goodCanvas := Canvas("bg", "saira",
		CanvasSlot("station", 0.10, 0.20, 0.80, 0.14, Title("KXYZ 101.1 FM"), "#f5e6c8"),
		CanvasSlot("song", 0.10, 0.38, 0.80, 0.10, Text("Take It Easy"), "#d8ccb8"),
		CanvasSlot("play", 0.40, 0.65, 0.20, 0.18, Button("play", "Play", "")),
	)

	t.Run("good look on show face", func(t *testing.T) {
		if err := ValidLook(mustLookJSON(t, goodCanvas), map[string][]byte{"bg.png": darkBg}, LookOptions{}); err != nil {
			t.Fatalf("expected valid look, got: %v", err)
		}
		// Bare image name key in files map is also accepted.
		if err := ValidLook(mustLookJSON(t, goodCanvas), map[string][]byte{"bg": darkBg}, LookOptions{}); err != nil {
			t.Fatalf("expected valid look with bare key, got: %v", err)
		}
	})

	t.Run("bad box outside screen and non-positive size", func(t *testing.T) {
		badRight := Canvas("bg", "",
			CanvasSlot("over", 0.70, 0.25, 0.40, 0.15, Title("Wide"), "#ffffff"),
		)
		err := ValidLook(mustLookJSON(t, badRight), map[string][]byte{"bg.png": darkBg}, LookOptions{})
		if err == nil || !strings.Contains(err.Error(), `"over"`) || !strings.Contains(err.Error(), "outside") {
			t.Fatalf("expected out-of-bounds box error for over, got: %v", err)
		}

		badNeg := Canvas("bg", "",
			CanvasSlot("neg", -0.05, 0.25, 0.30, 0.15, Title("Left"), "#ffffff"),
		)
		err = ValidLook(mustLookJSON(t, badNeg), map[string][]byte{"bg.png": darkBg}, LookOptions{})
		if err == nil || !strings.Contains(err.Error(), `"neg"`) {
			t.Fatalf("expected negative x box error, got: %v", err)
		}

		badZero := Canvas("bg", "",
			CanvasSlot("zero", 0.20, 0.25, 0, 0.15, Title("Zero"), "#ffffff"),
		)
		err = ValidLook(mustLookJSON(t, badZero), map[string][]byte{"bg.png": darkBg}, LookOptions{})
		if err == nil || !strings.Contains(err.Error(), `"zero"`) {
			t.Fatalf("expected zero-width box error, got: %v", err)
		}
	})

	t.Run("overlap with device status pill on show face", func(t *testing.T) {
		onPill := Canvas("bg", "",
			CanvasSlot("top_banner", 0.35, 0.01, 0.30, 0.10, Title("Top"), "#ffffff"),
		)
		err := ValidLook(mustLookJSON(t, onPill), map[string][]byte{"bg.png": darkBg}, LookOptions{Face: true})
		if err == nil || !strings.Contains(err.Error(), `"top_banner"`) || !strings.Contains(err.Error(), "pill") {
			t.Fatalf("expected pill overlap error, got: %v", err)
		}
	})

	t.Run("overlap with face small time on show", func(t *testing.T) {
		onTime := Canvas("bg", "",
			CanvasSlot("corner", 0.02, 0.04, 0.15, 0.10, Title("Hi"), "#ffffff"),
		)
		// Allowed when ShowTime is false.
		if err := ValidLook(mustLookJSON(t, onTime), map[string][]byte{"bg.png": darkBg}, LookOptions{Face: true, ShowTime: false}); err != nil {
			t.Fatalf("expected top-left slot allowed without ShowTime, got: %v", err)
		}
		// Refused when ShowTime is true.
		err := ValidLook(mustLookJSON(t, onTime), map[string][]byte{"bg.png": darkBg}, LookOptions{Face: true, ShowTime: true})
		if err == nil || !strings.Contains(err.Error(), `"corner"`) || !strings.Contains(err.Error(), "small time") {
			t.Fatalf("expected small time overlap error, got: %v", err)
		}
	})

	t.Run("overlap with full-page close button and pill on show", func(t *testing.T) {
		onClose := Canvas("bg", "",
			CanvasSlot("top_right", 0.85, 0.02, 0.12, 0.10, Title("X"), "#ffffff"),
		)
		err := ValidLook(mustLookJSON(t, onClose), map[string][]byte{"bg.png": darkBg}, LookOptions{Full: true})
		if err == nil || !strings.Contains(err.Error(), `"top_right"`) || !strings.Contains(err.Error(), "close") {
			t.Fatalf("expected full-page pill/close overlap error, got: %v", err)
		}
	})

	t.Run("spot circle and spot small time rules", func(t *testing.T) {
		spotBg := solidPNG(t, 480, 480, color.RGBA{0x14, 0x18, 0x20, 0xff})
		goodSpot := Canvas("bg", "inter",
			CanvasSlot("station", 0.20, 0.22, 0.60, 0.12, Title("KXYZ"), "#f5f5f5"),
			CanvasSlot("play", 0.35, 0.58, 0.30, 0.16, Button("play", "Play", "")),
		)
		if err := ValidLook(mustLookJSON(t, goodSpot), map[string][]byte{"bg.png": spotBg}, LookOptions{Round: true, Face: true, ShowTime: true}); err != nil {
			t.Fatalf("expected valid Spot look, got: %v", err)
		}

		// Top-left corner of square sits outside the 480x480 circle.
		outside := Canvas("bg", "",
			CanvasSlot("corner", 0.02, 0.02, 0.20, 0.15, Title("Out"), "#ffffff"),
		)
		err := ValidLook(mustLookJSON(t, outside), map[string][]byte{"bg.png": spotBg}, LookOptions{Round: true, Face: true})
		if err == nil || !strings.Contains(err.Error(), `"corner"`) || !strings.Contains(err.Error(), "circle") {
			t.Fatalf("expected Spot circle error, got: %v", err)
		}

		// Top center inside circle overlaps Spot's small time overlay when ShowTime is true.
		onSpotTime := Canvas("bg", "",
			CanvasSlot("top_mid", 0.36, 0.08, 0.28, 0.08, Title("Top"), "#ffffff"),
		)
		err = ValidLook(mustLookJSON(t, onSpotTime), map[string][]byte{"bg.png": spotBg}, LookOptions{Round: true, Face: true, ShowTime: true})
		if err == nil || !strings.Contains(err.Error(), `"top_mid"`) || !strings.Contains(err.Error(), "small time") {
			t.Fatalf("expected Spot small time overlap error, got: %v", err)
		}
	})

	t.Run("unreadable text slot reported", func(t *testing.T) {
		// Light gray text on a light background fails the 4.5:1 contrast rule.
		lowContrast := Canvas("bg", "",
			CanvasSlot("faint", 0.10, 0.25, 0.80, 0.15, Title("Hard to read"), "#d8d4ce"),
		)
		err := ValidLook(mustLookJSON(t, lowContrast), map[string][]byte{"bg.png": lightBg}, LookOptions{})
		if err == nil || !strings.Contains(err.Error(), `"faint"`) || !strings.Contains(err.Error(), "4.5:1") {
			t.Fatalf("expected 4.5:1 readability error for faint, got: %v", err)
		}

		// Dark text on the same light background passes.
		readable := Canvas("bg", "",
			CanvasSlot("crisp", 0.10, 0.25, 0.80, 0.15, Title("Easy to read"), "#1a1816"),
		)
		if err := ValidLook(mustLookJSON(t, readable), map[string][]byte{"bg.png": lightBg}, LookOptions{}); err != nil {
			t.Fatalf("expected dark text on light bg to pass, got: %v", err)
		}
	})

	t.Run("default-colored small text slot allowed", func(t *testing.T) {
		noBg := Canvas("", "",
			CanvasSlot("sub", 0.10, 0.40, 0.80, 0.10, Block{Type: BlockText, Text: "Subtitle", Size: SizeSmall}),
		)
		if err := ValidLook(mustLookJSON(t, noBg), nil, LookOptions{}); err != nil {
			t.Fatalf("small text slot with default color and no bg refused: %v", err)
		}

		onLight := Canvas("bg", "",
			CanvasSlot("sub", 0.10, 0.40, 0.80, 0.10, Block{Type: BlockText, Text: "Subtitle", Size: SizeSmall}),
		)
		if err := ValidLook(mustLookJSON(t, onLight), map[string][]byte{"bg.png": lightBg}, LookOptions{}); err != nil {
			t.Fatalf("small text slot with default color on light bg refused: %v", err)
		}
	})

	t.Run("unknown font refused", func(t *testing.T) {
		badFont := Canvas("bg", "papyrus",
			CanvasSlot("title", 0.10, 0.25, 0.80, 0.15, Title("Hello"), "#ffffff"),
		)
		err := ValidLook(mustLookJSON(t, badFont), map[string][]byte{"bg.png": darkBg}, LookOptions{})
		if err == nil || !strings.Contains(err.Error(), `"papyrus"`) {
			t.Fatalf("expected unknown font error, got: %v", err)
		}
	})

	t.Run("disallowed slot block and color on button refused", func(t *testing.T) {
		badBlock := Canvas("bg", "",
			CanvasSlot("nested", 0.10, 0.25, 0.80, 0.30, Column(Text("nope"))),
		)
		err := ValidLook(mustLookJSON(t, badBlock), map[string][]byte{"bg.png": darkBg}, LookOptions{})
		if err == nil || !strings.Contains(err.Error(), `"nested"`) {
			t.Fatalf("expected disallowed slot block error, got: %v", err)
		}

		colorOnBtn := Canvas("bg", "",
			CanvasSlot("accept", 0.10, 0.50, 0.30, 0.15, Button("accept", "Accept", ""), "#2e7d32"),
		)
		err = ValidLook(mustLookJSON(t, colorOnBtn), map[string][]byte{"bg.png": darkBg}, LookOptions{})
		if err == nil || !strings.Contains(err.Error(), `"accept"`) || !strings.Contains(err.Error(), "color") {
			t.Fatalf("expected button color refusal, got: %v", err)
		}
	})

	t.Run("missing background file reported", func(t *testing.T) {
		err := ValidLook(mustLookJSON(t, goodCanvas), map[string][]byte{}, LookOptions{})
		if err == nil || !strings.Contains(err.Error(), `"bg"`) {
			t.Fatalf("expected missing background file error, got: %v", err)
		}
	})

	t.Run("missing nested image in list slot reported", func(t *testing.T) {
		withList := Canvas("bg", "",
			CanvasSlot("stations", 0.10, 0.20, 0.80, 0.65, List(Section{
				Heading: "Stations",
				Items: []Block{
					{Type: BlockRow, ID: "st_a", Name: "thumb_missing", Children: []Block{Text("KEXP")}},
					ImageNamed("art_missing"),
				},
			})),
		)
		err := ValidLook(mustLookJSON(t, withList), map[string][]byte{"bg.png": darkBg}, LookOptions{})
		if err == nil || !strings.Contains(err.Error(), `"thumb_missing"`) || !strings.Contains(err.Error(), `"art_missing"`) {
			t.Fatalf("expected missing nested list images reported, got: %v", err)
		}
		// Providing both files makes the look valid.
		if err := ValidLook(mustLookJSON(t, withList), map[string][]byte{
			"bg.png":            darkBg,
			"thumb_missing.png": darkBg,
			"art_missing.png":   darkBg,
		}, LookOptions{}); err != nil {
			t.Fatalf("expected valid look with nested list images present, got: %v", err)
		}
	})

	t.Run("canvas PIN pad refused (ten digits and 3x3 keypad)", func(t *testing.T) {
		// Ten digit slots 0-9 are refused.
		tenSlots := make([]Slot, 0, 10)
		for i := range 10 {
			x := 0.04 + float64(i%5)*0.18
			y := 0.25 + float64(i/5)*0.25
			d := string(rune('0' + i))
			tenSlots = append(tenSlots, CanvasSlot("k"+d, x, y, 0.14, 0.16, Button("k"+d, d, "")))
		}
		tenPad := Canvas("bg", "", tenSlots...)
		if err := ValidCanvas(tenPad, LookOptions{}, nil); CodeOf(err) != CodeBadRequest || !strings.Contains(err.Error(), "PIN pad") {
			t.Fatalf("10 digit canvas slots: want PIN pad bad_request, got %v", err)
		}

		// A 3x3 canvas keypad of 6 digits + 3 short labels (under 10 digits) is also refused.
		labels := []string{"1", "2", "3", "4", "5", "6", "A", "B", "C"}
		gridSlots := make([]Slot, 0, 9)
		for i, lbl := range labels {
			x := 0.20 + float64(i%3)*0.20
			y := 0.20 + float64(i/3)*0.22
			id := "g" + string(rune('a'+i))
			gridSlots = append(gridSlots, CanvasSlot(id, x, y, 0.15, 0.16, Button(id, lbl, "")))
		}
		gridPad := Canvas("bg", "", gridSlots...)
		if err := ValidCanvas(gridPad, LookOptions{}, nil); CodeOf(err) != CodeBadRequest || !strings.Contains(err.Error(), "PIN pad") {
			t.Fatalf("3x3 canvas keypad: want PIN pad bad_request, got %v", err)
		}

		// The same keypad with each key's box taller than the gap to the next row, so the boxes overlap
		// row to row while the keys are still drawn as a 3x3 grid, is refused too.
		var tallSlots []Slot
		for i, lbl := range []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"} {
			x := 0.20 + float64(i%3)*0.20
			y := 0.20 + float64(i/3)*0.22
			id := "t" + string(rune('a'+i))
			tallSlots = append(tallSlots, CanvasSlot(id, x, y, 0.15, 0.25, Button(id, lbl, "")))
		}
		if err := ValidCanvas(Canvas("bg", "", tallSlots...), LookOptions{}, nil); CodeOf(err) != CodeBadRequest || !strings.Contains(err.Error(), "PIN pad") {
			t.Fatalf("3x3 canvas keypad with overlapping boxes: want PIN pad bad_request, got %v", err)
		}

		// A 3x3 digit pad plus one tall short-labeled key spanning all three rows is still refused.
		withTallSpan := append(slices.Clone(gridSlots), CanvasSlot("span", 0.02, 0.20, 0.12, 0.60, Button("span", "OK", "")))
		if err := ValidCanvas(Canvas("bg", "", withTallSpan...), LookOptions{}, nil); CodeOf(err) != CodeBadRequest || !strings.Contains(err.Error(), "PIN pad") {
			t.Fatalf("3x3 canvas keypad plus tall spanning key: want PIN pad bad_request, got %v", err)
		}

		// A 3x3 digit pad with a fourth short-labeled decoy key in each row is still refused.
		withFourth := slices.Clone(gridSlots)
		for row, lbl := range []string{"X", "Y", "Z"} {
			id := "d" + strings.ToLower(lbl)
			withFourth = append(withFourth, CanvasSlot(id, 0.80, 0.20+float64(row)*0.22, 0.14, 0.16, Button(id, lbl, "")))
		}
		if err := ValidCanvas(Canvas("bg", "", withFourth...), LookOptions{}, nil); CodeOf(err) != CodeBadRequest || !strings.Contains(err.Error(), "PIN pad") {
			t.Fatalf("3x3 canvas keypad with fourth key per row: want PIN pad bad_request, got %v", err)
		}

		// Six radio preset buttons in one row plus three band buttons in another are not a 3x3 keypad.
		var presets []Slot
		for i := range 6 {
			d := string(rune('1' + i))
			presets = append(presets, CanvasSlot("p"+d, 0.04+float64(i)*0.15, 0.72, 0.12, 0.14, Button("p"+d, d, "")))
		}
		for i, lbl := range []string{"AM", "FM", "BT"} {
			id := "b" + string(rune('a'+i))
			presets = append(presets, CanvasSlot(id, 0.20+float64(i)*0.20, 0.48, 0.15, 0.14, Button(id, lbl, "")))
		}
		if err := ValidCanvas(Canvas("bg", "", presets...), LookOptions{}, nil); err != nil {
			t.Fatalf("radio presets row + band row refused: %v", err)
		}
	})
}

func TestCanvasSceneMethods(t *testing.T) {
	c := Canvas("bg", "saira",
		CanvasSlot("station", 0.10, 0.20, 0.80, 0.12, Title("KXYZ"), "#ffffff"),
		CanvasSlot("play", 0.40, 0.65, 0.20, 0.15, Button("play", "Play", "")),
		CanvasSlot("cover", 0.10, 0.40, 0.20, 0.20, ImageNamed("art")),
	)

	// Refused on a card and refused nested inside another block.
	if err := ValidScene(OnCard, c, nil); CodeOf(err) != CodeBadRequest {
		t.Fatalf("canvas on card: want bad_request, got %v", err)
	}
	if err := ValidScene(OnPage, Column(c), nil); CodeOf(err) != CodeBadRequest {
		t.Fatalf("nested canvas: want bad_request, got %v", err)
	}

	// Images includes both canvas background and slot image names.
	imgs := c.Images()
	if len(imgs) != 2 || imgs[0] != "bg" || imgs[1] != "art" {
		t.Fatalf("Images() = %v, want [bg art]", imgs)
	}

	// TapTarget finds button in a slot.
	if !c.TapTarget("play") {
		t.Fatal("TapTarget(play) = false, want true")
	}
	if c.TapTarget("station") {
		t.Fatal("TapTarget(station) = true, want false")
	}

	// Patched replaces a slot's block by slot id, keeping slot box and color.
	patched, ok, err := c.Patched("station", Title("WABC"))
	if err != nil || !ok {
		t.Fatalf("Patched(station): ok=%v err=%v", ok, err)
	}
	if patched.Slots[0].Block.Text != "WABC" || patched.Slots[0].Color != "#ffffff" || patched.Slots[0].Box != c.Slots[0].Box {
		t.Fatalf("Patched did not preserve slot box/color or update text: %+v", patched.Slots[0])
	}
	if c.Slots[0].Block.Text != "KXYZ" {
		t.Fatal("Patched mutated original canvas")
	}
	if err := ValidCanvas(patched, LookOptions{}, nil); err != nil {
		t.Fatalf("patched canvas failed ValidCanvas: %v", err)
	}
}

// An image slot that takes a tap (look2): allowed only on an image slot, a tap target by the slot's id,
// and kept through a patch of the slot's picture.
func TestCanvasPressedImageSlot(t *testing.T) {
	next := CanvasSlot("next", 0.82, 0.82, 0.16, 0.15, ImageNamed("next_leds"))
	next.Press = true
	c := Canvas("bg", "c64", next, CanvasSlot("art", 0.10, 0.40, 0.20, 0.20, ImageNamed("art")))
	if err := ValidCanvas(c, LookOptions{}, nil); err != nil {
		t.Fatalf("pressed image slot refused: %v", err)
	}
	if !c.TapTarget("next") {
		t.Fatal("TapTarget(next) = false, want true for a pressed image slot")
	}
	if c.TapTarget("art") {
		t.Fatal("TapTarget(art) = true: an image slot without press takes no tap")
	}
	patched, ok, err := c.Patched("next", ImageNamed("next_lit"))
	if err != nil || !ok || !patched.Slots[0].Press || !patched.TapTarget("next") {
		t.Fatalf("Patched lost press: ok=%v err=%v slot=%+v", ok, err, patched.Slots[0])
	}

	text := CanvasSlot("label", 0.10, 0.10, 0.30, 0.10, Title("Hi"))
	text.Press = true
	if err := ValidCanvas(Canvas("", "", text), LookOptions{}, nil); CodeOf(err) != CodeBadRequest {
		t.Fatalf("press on a text slot: want bad_request, got %v", err)
	}
	btn := CanvasSlot("go", 0.40, 0.40, 0.20, 0.15, Button("go", "Go", ""))
	btn.Press = true
	if err := ValidCanvas(Canvas("", "", btn), LookOptions{}, nil); CodeOf(err) != CodeBadRequest {
		t.Fatalf("press on a button slot: want bad_request, got %v", err)
	}
}

// The PIN-pad guard covers pictures that take a tap (look2): the device cannot read them, so a scene
// holds at most MaxPressedImages, and each is taken for a key drawn like a digit.
func TestCanvasPressedImagesNoKeypad(t *testing.T) {
	key := func(id string, col, row int, b Block) Slot {
		return CanvasSlot(id, 0.1+0.2*float64(col), 0.1+0.25*float64(row), 0.15, 0.2, b)
	}
	pic := func(id string, col, row int) Slot {
		s := key(id, col, row, ImageNamed("k"))
		s.Press = true
		return s
	}
	// Nine pictures in three rows of three: refused (too many pictures that take a tap).
	var nine []Slot
	for i := 0; i < 9; i++ {
		nine = append(nine, pic(fmt.Sprintf("k%d", i), i%3, i/3))
	}
	if err := ValidScene(OnPage, Canvas("", "", nine...), nil); CodeOf(err) != CodeBadRequest {
		t.Fatalf("nine pressed pictures: want bad_request, got %v", err)
	}
	// Four pictures and five digit buttons in three rows of three: a keypad, refused.
	var mixed []Slot
	for i := 0; i < 9; i++ {
		if i < 4 {
			mixed = append(mixed, pic(fmt.Sprintf("k%d", i), i%3, i/3))
		} else {
			mixed = append(mixed, key(fmt.Sprintf("k%d", i), i%3, i/3, Button(fmt.Sprintf("b%d", i), fmt.Sprint(i), "")))
		}
	}
	if err := ValidScene(OnPage, Canvas("", "", mixed...), nil); CodeOf(err) != CodeBadRequest {
		t.Fatalf("pictures and digit buttons in a 3x3 keypad: want bad_request, got %v", err)
	}
	// Four pictures and six digit buttons not in rows of three: refused as ten digit-like keys.
	var ten []Slot
	for i := 0; i < 10; i++ {
		s := CanvasSlot(fmt.Sprintf("k%d", i), 0.02+0.09*float64(i), 0.4, 0.08, 0.1, Button(fmt.Sprintf("b%d", i), fmt.Sprint(i), ""))
		if i < 4 {
			s.Block, s.Press = ImageNamed("k"), true
		}
		ten = append(ten, s)
	}
	if err := ValidScene(OnPage, Canvas("", "", ten...), nil); CodeOf(err) != CodeBadRequest {
		t.Fatalf("four pictures and six digit buttons: want bad_request, got %v", err)
	}
	// One picture that takes a tap, as the pixel display's Next: fine.
	if err := ValidScene(OnPage, Canvas("bg", "", pic("next", 2, 2)), nil); err != nil {
		t.Fatalf("one pressed picture refused: %v", err)
	}
}
