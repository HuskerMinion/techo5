package skinpack

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/palette"
)

func makeSolidPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func makeSolidJPEG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func makePatchyPNG(t *testing.T, w, h int, base, patch color.RGBA, patchW, patchH int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < patchW && y < patchH {
				img.SetRGBA(x, y, patch)
			} else {
				img.SetRGBA(x, y, base)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode patchy png: %v", err)
	}
	return buf.Bytes()
}

// makePNGHeader writes a PNG signature and a valid IHDR chunk with the given dimensions and no
// pixel data, so image.DecodeConfig reads w and h without allocating or decoding pixels.
func makePNGHeader(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	var ihdr [17]byte
	copy(ihdr[0:4], "IHDR")
	binary.BigEndian.PutUint32(ihdr[4:8], w)
	binary.BigEndian.PutUint32(ihdr[8:12], h)
	ihdr[12] = 8 // bit depth
	ihdr[13] = 6 // color type: RGBA
	ihdr[14] = 0 // compression
	ihdr[15] = 0 // filter
	ihdr[16] = 0 // interlace
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], 13)
	buf.Write(lenBuf[:])
	buf.Write(ihdr[:])
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc32.ChecksumIEEE(ihdr[:]))
	buf.Write(crcBuf[:])
	return buf.Bytes()
}

func TestParseFullValidPack(t *testing.T) {
	manifest := []byte(`{
		"skin": 1,
		"id": "fieldnotes",
		"name": "  Field notes  ",
		"colors": {
			"ground": "#f6f1e3",
			"accent": "#1e56b5",
			"text": "#1d2430",
			"dim": "#5a6270",
			"rules": "#d9d1c4",
			"card": "#fffaf0",
			"on": "#f2c94c"
		},
		"font": "inter",
		"filter": "eink",
		"clock": { "backdrop": "lcars" },
		"card": {
			"radius": 14,
			"outline": 1.5,
			"fill": "texture",
			"gradient": "#ece4d2",
			"texture": "paper.png",
			"shadow": 0.4,
			"glow": 0.2,
			"blur": 0.5
		},
		"on": { "style": "glow" },
		"background": { "kind": "image", "image": "canvas.jpg" }
	}`)

	paper := makeSolidPNG(t, 32, 32, color.NRGBA{0xff, 0xfa, 0xf0, 0xff})
	canvas := makeSolidJPEG(t, 32, 32, color.RGBA{0xf6, 0xf1, 0xe3, 0xff})
	files := map[string][]byte{
		"paper.png":  paper,
		"canvas.jpg": canvas,
	}

	opt := Options{
		KnownFont: func(name string) bool { return name == "inter" },
	}
	pack, warnings, err := Parse(manifest, files, opt)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if pack.ID != "fieldnotes" || pack.Name != "Field notes" {
		t.Errorf("got id=%q name=%q", pack.ID, pack.Name)
	}
	wantColors := Colors{
		Ground:  0xf6f1e3,
		Accent:  0x1e56b5,
		Text:    0x1d2430,
		Dim:     0x5a6270,
		Rules:   0xd9d1c4,
		Card:    0xfffaf0,
		On:      0xf2c94c,
		CardSet: true,
		OnSet:   true,
	}
	if pack.Colors != wantColors {
		t.Errorf("Colors = %+v, want %+v", pack.Colors, wantColors)
	}
	wantPreset := palette.Preset{
		Name:   "Field notes",
		Ground: 0xf6f1e3,
		Accent: 0x1e56b5,
		Text:   0x1d2430,
		Dim:    0x5a6270,
		Rules:  0xd9d1c4,
	}
	if got := pack.Colors.Preset(pack.Name); got != wantPreset {
		t.Errorf("Preset = %+v, want %+v", got, wantPreset)
	}
	if pack.Font != "inter" || pack.Filter != "eink" || pack.Clock.Backdrop != "lcars" {
		t.Errorf("got font=%q filter=%q backdrop=%q", pack.Font, pack.Filter, pack.Clock.Backdrop)
	}
	wantCard := Card{
		Radius:    14,
		RadiusSet: true,
		Outline:   1.5,
		Fill:      "texture",
		Gradient:  0xece4d2,
		Texture:   "paper.png",
		Shadow:    0.4,
		Glow:      0.2,
		Blur:      0.5,
	}
	if pack.Card != wantCard {
		t.Errorf("Card = %+v, want %+v", pack.Card, wantCard)
	}
	if pack.On.Style != "glow" {
		t.Errorf("On.Style = %q, want glow", pack.On.Style)
	}
	if pack.Background.Kind != "image" || pack.Background.Image != "canvas.jpg" {
		t.Errorf("Background = %+v", pack.Background)
	}
	if len(pack.Files) != 2 || !bytes.Equal(pack.Files["paper.png"], paper) || !bytes.Equal(pack.Files["canvas.jpg"], canvas) {
		t.Errorf("Files mismatch: got %d entries", len(pack.Files))
	}

	// Mutating the caller's map or bytes must not change the validated pack.
	files["paper.png"][0] ^= 0xff
	delete(files, "canvas.jpg")
	if pack.Files["paper.png"][0] == files["paper.png"][0] {
		t.Errorf("Pack.Files shares backing bytes with caller")
	}
	if _, ok := pack.Files["canvas.jpg"]; !ok {
		t.Errorf("Pack.Files shares map with caller")
	}
}

func TestParseMinimalValidPack(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		wantCard uint32
		wantOn   uint32
	}{
		{
			name: "dark minimal",
			manifest: `{
				"skin": 1,
				"id": "night1",
				"name": "Night",
				"colors": {
					"ground": "#000000",
					"accent": "#ffd60a",
					"text": "#ffffff",
					"dim": "#e6e6e6",
					"rules": "#5a5a5a"
				}
			}`,
			wantCard: 0x121212,
			wantOn:   0xffd60a,
		},
		{
			name: "light minimal uppercase hex",
			manifest: `{
				"skin": 1,
				"id": "paper2",
				"name": "Paper",
				"colors": {
					"ground": "#F6F1E3",
					"accent": "#1E56B5",
					"text": "#1D2430",
					"dim": "#5A6270",
					"rules": "#D9D1C4"
				}
			}`,
			wantCard: 0xeae5d7,
			wantOn:   0x1e56b5,
		},
		{
			name: "gradient fill",
			manifest: `{
				"skin": 1,
				"id": "grad1",
				"name": "Grad",
				"colors": {
					"ground": "#f6f1e3",
					"accent": "#1e56b5",
					"text": "#1d2430",
					"dim": "#5a6270",
					"rules": "#d9d1c4"
				},
				"clock": { "backdrop": "none" },
				"card": { "fill": "gradient", "gradient": "#ece4d2" },
				"on": { "style": "brightness" },
				"background": { "kind": "slideshow" }
			}`,
			wantCard: 0xeae5d7,
			wantOn:   0x1e56b5,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pack, warnings, err := Parse([]byte(tc.manifest), nil, Options{})
			if err != nil {
				t.Fatalf("Parse failed: %v", err)
			}
			if len(warnings) != 0 {
				t.Errorf("unexpected warnings: %v", warnings)
			}
			if pack.Colors.Card != tc.wantCard {
				t.Errorf("Card = #%06x, want #%06x", pack.Colors.Card, tc.wantCard)
			}
			if derived := pack.Colors.Preset(pack.Name).Card(); pack.Colors.Card != derived {
				t.Errorf("Card = #%06x, palette.Preset.Card() = #%06x", pack.Colors.Card, derived)
			}
			if pack.Colors.On != tc.wantOn {
				t.Errorf("On = #%06x, want #%06x", pack.Colors.On, tc.wantOn)
			}
			if pack.Colors.CardSet || pack.Colors.OnSet {
				t.Errorf("CardSet=%v OnSet=%v, want both false", pack.Colors.CardSet, pack.Colors.OnSet)
			}
			if pack.Files != nil {
				t.Errorf("Files = %v, want nil", pack.Files)
			}
		})
	}
}

func TestParseRequiredAndFieldErrors(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		wantErr  string
	}{
		{
			name:     "empty manifest",
			manifest: "",
			wantErr:  "empty",
		},
		{
			name:     "null manifest",
			manifest: "null",
			wantErr:  "JSON object",
		},
		{
			name:     "trailing data",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}} {"extra":1}`,
			wantErr:  "trailing data",
		},
		{
			name:     "missing skin",
			manifest: `{"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "skin is required",
		},
		{
			name:     "wrong skin version",
			manifest: `{"skin":2,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "skin version 2",
		},
		{
			name:     "missing id",
			manifest: `{"skin":1,"name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "id is required",
		},
		{
			name:     "bad id uppercase",
			manifest: `{"skin":1,"id":"Field","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  `id "Field"`,
		},
		{
			name:     "bad id hyphen",
			manifest: `{"skin":1,"id":"field-notes","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  `id "field-notes"`,
		},
		{
			name:     "bad id too long",
			manifest: `{"skin":1,"id":"abcdefghijklmnopqrstuvwxy","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "lowercase ASCII",
		},
		{
			name:     "missing name",
			manifest: `{"skin":1,"id":"a","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "name is required",
		},
		{
			name:     "blank name",
			manifest: `{"skin":1,"id":"a","name":"   ","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "name is required",
		},
		{
			name:     "name too long",
			manifest: `{"skin":1,"id":"a","name":"1234567890123456789012345","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "at most 24",
		},
		{
			name:     "name with control character",
			manifest: `{"skin":1,"id":"a","name":"Bad\nName","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "control characters",
		},
		{
			name:     "name with non-printable character",
			manifest: `{"skin":1,"id":"a","name":"Bad\u200bName","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "printable characters",
		},
		{
			name:     "missing ground",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "colors.ground is required",
		},
		{
			name:     "missing accent",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "colors.accent is required",
		},
		{
			name:     "missing text",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "colors.text is required",
		},
		{
			name:     "missing dim",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","rules":"#444444"}}`,
			wantErr:  "colors.dim is required",
		},
		{
			name:     "missing rules",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc"}}`,
			wantErr:  "colors.rules is required",
		},
		{
			name:     "short hex color",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "colors.ground must be #rrggbb",
		},
		{
			name:     "missing hash color",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "colors.ground must be #rrggbb",
		},
		{
			name:     "bad hex digit",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#gggggg","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  "colors.accent must be #rrggbb",
		},
		{
			name:     "bad optional card color",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444","card":"blue"}}`,
			wantErr:  "colors.card must be #rrggbb",
		},
		{
			name:     "bad optional on color",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444","on":"#1234567"}}`,
			wantErr:  "colors.on must be #rrggbb",
		},
		{
			name:     "unknown top-level field",
			manifest: `{"skin":1,"id":"a","name":"A","surprise":true,"colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`,
			wantErr:  `"surprise"`,
		},
		{
			name:     "unknown nested field in card",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"card":{"mystery":1}}`,
			wantErr:  `"mystery"`,
		},
		{
			name:     "unknown nested field in colors",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444","extra":"#ffffff"}}`,
			wantErr:  `"extra"`,
		},
		{
			name:     "bad filter",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"filter":"crt"}`,
			wantErr:  `filter "crt"`,
		},
		{
			name:     "bad backdrop",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"clock":{"backdrop":"mars"}}`,
			wantErr:  `clock.backdrop "mars"`,
		},
		{
			name:     "bad card fill",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"card":{"fill":"stripes"}}`,
			wantErr:  `card.fill "stripes"`,
		},
		{
			name:     "bad on style",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"on":{"style":"pulse"}}`,
			wantErr:  `on.style "pulse"`,
		},
		{
			name:     "bad background kind",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"background":{"kind":"video"}}`,
			wantErr:  `background.kind "video"`,
		},
		{
			name:     "card radius out of range",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"card":{"radius":41}}`,
			wantErr:  "card.radius",
		},
		{
			name:     "card outline negative",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"card":{"outline":-1}}`,
			wantErr:  "card.outline",
		},
		{
			name:     "card shadow out of range",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"card":{"shadow":1.5}}`,
			wantErr:  "card.shadow",
		},
		{
			name:     "card glow out of range",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"card":{"glow":-0.1}}`,
			wantErr:  "card.glow",
		},
		{
			name:     "card blur out of range",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"card":{"blur":2}}`,
			wantErr:  "card.blur",
		},
		{
			name:     "gradient fill without gradient color",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"card":{"fill":"gradient"}}`,
			wantErr:  "card.gradient is required",
		},
		{
			name:     "texture fill without texture file",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"card":{"fill":"texture"}}`,
			wantErr:  "card.texture is required",
		},
		{
			name:     "image background without image file",
			manifest: `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"background":{"kind":"image"}}`,
			wantErr:  "background.image is required",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pack, _, err := Parse([]byte(tc.manifest), nil, Options{})
			if err == nil {
				t.Fatalf("expected error containing %q, got pack %+v", tc.wantErr, pack)
			}
			if pack != nil {
				t.Errorf("expected nil pack on error, got %+v", pack)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestParseFilesAndImages(t *testing.T) {
	darkPNG := makeSolidPNG(t, 16, 16, color.NRGBA{0x10, 0x10, 0x10, 0xff})
	darkJPG := makeSolidJPEG(t, 16, 16, color.RGBA{0x10, 0x10, 0x10, 0xff})

	baseNoFiles := `{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"}}`
	withTexture := func(name string) string {
		return fmt.Sprintf(`{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"card":{"fill":"texture","texture":%q}}`, name)
	}
	withBG := func(name string) string {
		return fmt.Sprintf(`{"skin":1,"id":"a","name":"A","colors":{"ground":"#000000","accent":"#ffffff","text":"#ffffff","dim":"#cccccc","rules":"#444444"},"background":{"kind":"image","image":%q}}`, name)
	}

	nineFiles := map[string][]byte{}
	for i := 0; i < 9; i++ {
		nineFiles[fmt.Sprintf("f%d.png", i)] = darkPNG
	}

	tests := []struct {
		name     string
		manifest string
		files    map[string][]byte
		opt      Options
		wantErr  string
	}{
		{
			name:     "named texture missing",
			manifest: withTexture("paper.png"),
			files:    nil,
			wantErr:  `file "paper.png" is referenced by the pack but missing`,
		},
		{
			name:     "named background image missing",
			manifest: withBG("sky.jpg"),
			files:    nil,
			wantErr:  `file "sky.jpg" is referenced by the pack but missing`,
		},
		{
			name:     "extra unnamed file",
			manifest: baseNoFiles,
			files:    map[string][]byte{"extra.png": darkPNG},
			wantErr:  `file "extra.png" is not referenced by the pack`,
		},
		{
			name:     "bad file name uppercase",
			manifest: withTexture("Paper.png"),
			files:    map[string][]byte{"Paper.png": darkPNG},
			wantErr:  `file "Paper.png" has an invalid name`,
		},
		{
			name:     "bad file name path traversal",
			manifest: withTexture("../paper.png"),
			files:    map[string][]byte{"../paper.png": darkPNG},
			wantErr:  `file "../paper.png" has an invalid name`,
		},
		{
			name:     "bad file name unsupported extension",
			manifest: withTexture("paper.gif"),
			files:    map[string][]byte{"paper.gif": darkPNG},
			wantErr:  `file "paper.gif" has an invalid name`,
		},
		{
			name:     "bad file name stem too long",
			manifest: withTexture(strings.Repeat("a", 33) + ".png"),
			files:    map[string][]byte{strings.Repeat("a", 33) + ".png": darkPNG},
			wantErr:  "invalid name",
		},
		{
			name:     "too many files default limit",
			manifest: baseNoFiles,
			files:    nineFiles,
			wantErr:  "at most 8 allowed",
		},
		{
			name:     "too many files options cannot raise limit",
			manifest: baseNoFiles,
			files:    nineFiles,
			opt:      Options{MaxFiles: 20},
			wantErr:  "at most 8 allowed",
		},
		{
			name:     "too many files lowered by options",
			manifest: withTexture("a.png"),
			files:    map[string][]byte{"a.png": darkPNG, "b.png": darkPNG},
			opt:      Options{MaxFiles: 1},
			wantErr:  "at most 1 allowed",
		},
		{
			name:     "over byte cap lowered by options",
			manifest: withTexture("a.png"),
			files:    map[string][]byte{"a.png": darkPNG},
			opt:      Options{MaxBytes: 100},
			wantErr:  "at most 100 bytes allowed",
		},
		{
			name:     "over default 4 MiB byte cap",
			manifest: withTexture("big.png"),
			files:    map[string][]byte{"big.png": make([]byte, defaultMaxBytes+1)},
			wantErr:  fmt.Sprintf("at most %d bytes allowed", defaultMaxBytes),
		},
		{
			name:     "png bytes with jpeg extension",
			manifest: withTexture("wrong.jpeg"),
			files:    map[string][]byte{"wrong.jpeg": darkPNG},
			wantErr:  `image format is "png", expected "jpeg"`,
		},
		{
			name:     "jpeg bytes with png extension",
			manifest: withTexture("wrong.png"),
			files:    map[string][]byte{"wrong.png": darkJPG},
			wantErr:  `image format is "jpeg", expected "png"`,
		},
		{
			name:     "corrupt image header",
			manifest: withTexture("bad.png"),
			files:    map[string][]byte{"bad.png": []byte("not a png")},
			wantErr:  "invalid image header",
		},
		{
			name:     "png header exceeds side limit without decoding pixels",
			manifest: withTexture("bomb.png"),
			files:    map[string][]byte{"bomb.png": makePNGHeader(5000, 5000)},
			wantErr:  "dimensions 5000x5000 exceed 2560x2560 limit",
		},
		{
			name:     "png header exceeds pixel limit without decoding pixels",
			manifest: withTexture("wide.png"),
			files:    map[string][]byte{"wide.png": makePNGHeader(2560, 2000)},
			wantErr:  "5120000 pixels; at most 2304000 allowed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pack, _, err := Parse([]byte(tc.manifest), tc.files, tc.opt)
			if err == nil {
				t.Fatalf("expected error containing %q, got pack %+v", tc.wantErr, pack)
			}
			if pack != nil {
				t.Errorf("expected nil pack on error, got %+v", pack)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestParseFontHandling(t *testing.T) {
	manifest := []byte(`{
		"skin": 1,
		"id": "fonttest",
		"name": "Font test",
		"colors": {
			"ground": "#000000",
			"accent": "#ffd60a",
			"text": "#ffffff",
			"dim": "#e6e6e6",
			"rules": "#5a5a5a"
		},
		"font": "comic"
	}`)

	// Unknown font becomes "" with a warning and no error.
	pack, warnings, err := Parse(manifest, nil, Options{
		KnownFont: func(name string) bool { return name == "inter" },
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pack.Font != "" {
		t.Errorf("Font = %q, want empty", pack.Font)
	}
	wantWarn := []string{`font "comic" is not on this device; the default font is used`}
	if !slices.Equal(warnings, wantWarn) {
		t.Errorf("warnings = %q, want %q", warnings, wantWarn)
	}

	// Known font is kept without warning.
	pack, warnings, err = Parse(manifest, nil, Options{
		KnownFont: func(name string) bool { return name == "comic" },
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pack.Font != "comic" || len(warnings) != 0 {
		t.Errorf("got font=%q warnings=%v", pack.Font, warnings)
	}

	// Nil KnownFont keeps the font without warning.
	pack, warnings, err = Parse(manifest, nil, Options{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pack.Font != "comic" || len(warnings) != 0 {
		t.Errorf("got font=%q warnings=%v", pack.Font, warnings)
	}
}

func TestParseContrastFailures(t *testing.T) {
	t.Run("ground contrast failure", func(t *testing.T) {
		manifest := []byte(`{
			"skin": 1,
			"id": "lowground",
			"name": "Low ground",
			"colors": {
				"ground": "#202020",
				"accent": "#404040",
				"text": "#ffffff",
				"dim": "#cccccc",
				"rules": "#555555",
				"card": "#000000"
			}
		}`)
		pack, _, err := Parse(manifest, nil, Options{})
		if err == nil || pack != nil {
			t.Fatalf("expected failure, got pack=%+v err=%v", pack, err)
		}
		wantRatio := fmt.Sprintf("%.2f:1", palette.Contrast(0x404040, 0x202020))
		want := fmt.Sprintf("accent #404040 on the ground #202020 reads at %s; 4.5 is needed", wantRatio)
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	})

	t.Run("card contrast failure", func(t *testing.T) {
		// Original C64 text #8f82e0 on derived card #5043a8 reads at 2.38:1.
		manifest := []byte(`{
			"skin": 1,
			"id": "oldc64",
			"name": "Old C64",
			"colors": {
				"ground": "#3e3196",
				"accent": "#ffffff",
				"text": "#8f82e0",
				"dim": "#c7c1eb",
				"rules": "#7a6ccf"
			}
		}`)
		pack, _, err := Parse(manifest, nil, Options{})
		if err == nil || pack != nil {
			t.Fatalf("expected failure, got pack=%+v err=%v", pack, err)
		}
		want := "text #8f82e0 on the card #5043a8 reads at 2.38:1; 4.5 is needed"
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	})

	t.Run("gradient stop contrast failure", func(t *testing.T) {
		manifest := []byte(`{
			"skin": 1,
			"id": "badgrad",
			"name": "Bad grad",
			"colors": {
				"ground": "#000000",
				"accent": "#ffd60a",
				"text": "#ffffff",
				"dim": "#cccccc",
				"rules": "#555555"
			},
			"card": { "fill": "gradient", "gradient": "#e0e0e0" }
		}`)
		pack, _, err := Parse(manifest, nil, Options{})
		if err == nil || pack != nil {
			t.Fatalf("expected failure, got pack=%+v err=%v", pack, err)
		}
		for _, want := range []string{
			"text #ffffff on the card gradient #e0e0e0",
			"dim #cccccc on the card gradient",
			"accent #ffd60a on the card gradient",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not contain %q", err.Error(), want)
			}
		}
	})

	t.Run("solid texture contrast failure", func(t *testing.T) {
		manifest := []byte(`{
			"skin": 1,
			"id": "badtex",
			"name": "Bad tex",
			"colors": {
				"ground": "#000000",
				"accent": "#ffd60a",
				"text": "#ffffff",
				"dim": "#e6e6e6",
				"rules": "#5a5a5a"
			},
			"card": { "fill": "texture", "texture": "light.png" }
		}`)
		files := map[string][]byte{
			"light.png": makeSolidPNG(t, 32, 32, color.NRGBA{0xf0, 0xf0, 0xf0, 0xff}),
		}
		pack, _, err := Parse(manifest, files, Options{})
		if err == nil || pack != nil {
			t.Fatalf("expected failure, got pack=%+v err=%v", pack, err)
		}
		wantRatio := fmt.Sprintf("%.2f:1", palette.Contrast(0xffffff, 0xf0f0f0))
		want := fmt.Sprintf(`text #ffffff on the texture "light.png" #f0f0f0 reads at %s; 4.5 is needed`, wantRatio)
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	})

	t.Run("patchy texture fails 16x16 grid check", func(t *testing.T) {
		manifest := []byte(`{
			"skin": 1,
			"id": "patchy",
			"name": "Patchy",
			"colors": {
				"ground": "#000000",
				"accent": "#ffd60a",
				"text": "#ffffff",
				"dim": "#e6e6e6",
				"rules": "#5a5a5a"
			},
			"card": { "fill": "texture", "texture": "patch.png" }
		}`)
		// 32x32 image: one 2x2 cell in the top-left corner is white while the rest is black.
		files := map[string][]byte{
			"patch.png": makePatchyPNG(t, 32, 32,
				color.RGBA{0x00, 0x00, 0x00, 0xff},
				color.RGBA{0xff, 0xff, 0xff, 0xff},
				2, 2),
		}
		pack, _, err := Parse(manifest, files, Options{})
		if err == nil || pack != nil {
			t.Fatalf("expected failure for bright cell, got pack=%+v err=%v", pack, err)
		}
		want := `text #ffffff on the texture "patch.png" #ffffff reads at 1.00:1; 4.5 is needed`
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	})

	t.Run("background image contrast failure", func(t *testing.T) {
		manifest := []byte(`{
			"skin": 1,
			"id": "badbg",
			"name": "Bad bg",
			"colors": {
				"ground": "#000000",
				"accent": "#ffd60a",
				"text": "#ffffff",
				"dim": "#e6e6e6",
				"rules": "#5a5a5a"
			},
			"background": { "kind": "image", "image": "bright.jpg" }
		}`)
		files := map[string][]byte{
			"bright.jpg": makeSolidJPEG(t, 32, 32, color.RGBA{0xff, 0xff, 0xff, 0xff}),
		}
		pack, _, err := Parse(manifest, files, Options{})
		if err == nil || pack != nil {
			t.Fatalf("expected failure, got pack=%+v err=%v", pack, err)
		}
		if !strings.Contains(err.Error(), `on the background image "bright.jpg"`) {
			t.Errorf("error %q does not mention background image", err.Error())
		}
	})

	t.Run("transparent texture composites over card color", func(t *testing.T) {
		manifest := []byte(`{
			"skin": 1,
			"id": "sheer",
			"name": "Sheer",
			"colors": {
				"ground": "#f6f1e3",
				"accent": "#1e56b5",
				"text": "#1d2430",
				"dim": "#5a6270",
				"rules": "#d9d1c4",
				"card": "#fffaf0"
			},
			"card": { "fill": "texture", "texture": "grain.png" }
		}`)
		// Fully transparent texture over #fffaf0 should read as #fffaf0, not black.
		files := map[string][]byte{
			"grain.png": makeSolidPNG(t, 16, 16, color.NRGBA{0x00, 0x00, 0x00, 0x00}),
		}
		if _, _, err := Parse(manifest, files, Options{}); err != nil {
			t.Fatalf("transparent texture over readable card failed: %v", err)
		}
	})

	t.Run("several failures all reported", func(t *testing.T) {
		manifest := []byte(`{
			"skin": 1,
			"id": "BAD_ID",
			"name": "Multi fail",
			"colors": {
				"ground": "#333333",
				"accent": "#444444",
				"text": "#3a3a3a",
				"dim": "#3c3c3c",
				"rules": "#555555"
			},
			"filter": "bogus",
			"font": "missingfont"
		}`)
		pack, warnings, err := Parse(manifest, nil, Options{
			KnownFont: func(string) bool { return false },
		})
		if err == nil || pack != nil {
			t.Fatalf("expected failure, got pack=%+v err=%v", pack, err)
		}
		if len(warnings) != 1 {
			t.Errorf("expected 1 font warning alongside errors, got %v", warnings)
		}
		msg := err.Error()
		for _, want := range []string{
			`id "BAD_ID"`,
			`filter "bogus"`,
			"text #3a3a3a on the ground #333333",
			"dim #3c3c3c on the ground #333333",
			"accent #444444 on the ground #333333",
			"text #3a3a3a on the card #454545",
			"dim #3c3c3c on the card #454545",
			"accent #444444 on the card #454545",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("combined error missing %q:\n%s", want, msg)
			}
		}
	})
}

func TestBuiltinPalettesPass(t *testing.T) {
	palettes := []struct {
		id, name                     string
		ground, accent, text, dim, r string
	}{
		{"lcars", "LCARS", "#000000", "#ff9900", "#ffcc99", "#cc99cc", "#9999ff"},
		{"eink", "E-ink", "#f2f2f2", "#000000", "#1e1e1e", "#5a5a5a", "#bdbdbd"},
		{"synthwave", "Synthwave", "#1a0b2e", "#ff3b79", "#fde7ff", "#b967ff", "#05d9e8"},
		{"hal9000", "HAL 9000", "#050505", "#ff2a1a", "#e2e2e2", "#8c8c8c", "#3a3a3a"},
		{"c64", "Commodore 64", "#3e3196", "#ffffff", "#c7c0f0", "#c7c1eb", "#7a6ccf"},
		{"techo5basic", "TECHO5 BASIC", "#3e3196", "#ffffff", "#c7c0f0", "#c7c1eb", "#7a6ccf"},
		{"earthrise", "Earthrise", "#000000", "#7fb2ff", "#ffffff", "#d2d8e2", "#39424f"},
		{"prairie", "Prairie", "#0e1a30", "#f4c45a", "#fbf5e6", "#cdd3e0", "#2f4266"},
		{"controlroom", "Control room", "#111418", "#52e07c", "#f4f6f8", "#bcc3cc", "#3b434d"},
		{"bigplain", "Big and plain", "#000000", "#ffd60a", "#ffffff", "#e6e6e6", "#5a5a5a"},
		{"jarvis", "Jarvis", "#05080c", "#4fd8ff", "#e6f6ff", "#8fb4c6", "#1f3d4d"},
	}

	for _, p := range palettes {
		t.Run(p.name, func(t *testing.T) {
			manifest := fmt.Sprintf(`{
				"skin": 1,
				"id": %q,
				"name": %q,
				"colors": {
					"ground": %q,
					"accent": %q,
					"text": %q,
					"dim": %q,
					"rules": %q
				}
			}`, p.id, p.name, p.ground, p.accent, p.text, p.dim, p.r)

			pack, warnings, err := Parse([]byte(manifest), nil, Options{})
			if err != nil {
				t.Fatalf("%s failed Parse: %v", p.name, err)
			}
			if len(warnings) != 0 {
				t.Errorf("%s unexpected warnings: %v", p.name, warnings)
			}
			if want := pack.Colors.Preset(p.name).Card(); pack.Colors.Card != want {
				t.Errorf("%s derived card = #%06x, want #%06x", p.name, pack.Colors.Card, want)
			}
		})
	}
}

// TestRadiusLeftOutKeepsEachCardsCorner: a pack that says nothing of the corner keeps the screen's
// own, and one that says 0 asks for square corners.
func TestRadiusLeftOutKeepsEachCardsCorner(t *testing.T) {
	base := `{"skin":1,"id":"sq","name":"Square","colors":{"ground":"#000000","accent":"#ffd60a","text":"#ffffff","dim":"#e6e6e6","rules":"#5a5a5a"}%s}`
	for _, tc := range []struct {
		card   string
		set    bool
		radius float64
	}{
		{"", false, 0},
		{`,"card":{"radius":0}`, true, 0},
		{`,"card":{"radius":12.5}`, true, 12.5},
	} {
		pack, _, err := Parse([]byte(fmt.Sprintf(base, tc.card)), nil, Options{})
		if err != nil {
			t.Fatalf("%q: %v", tc.card, err)
		}
		if pack.Card.RadiusSet != tc.set || pack.Card.Radius != tc.radius {
			t.Errorf("%q: radius %v set %v, want %v set %v", tc.card, pack.Card.Radius, pack.Card.RadiusSet, tc.radius, tc.set)
		}
	}
}

// TestColorsCardAndOnSet checks that CardSet and OnSet distinguish explicit manifest colors from
// derived defaults.
func TestColorsCardAndOnSet(t *testing.T) {
	base := `{"skin":1,"id":"cols","name":"Colors","colors":{"ground":"#000000","accent":"#ffd60a","text":"#ffffff","dim":"#e6e6e6","rules":"#5a5a5a"%s}}`
	for _, tc := range []struct {
		extra   string
		cardSet bool
		onSet   bool
		card    uint32
		on      uint32
	}{
		{"", false, false, 0x121212, 0xffd60a},
		{`,"card":"#181820"`, true, false, 0x181820, 0xffd60a},
		{`,"on":"#44dd88"`, false, true, 0x121212, 0x44dd88},
		{`,"card":"#181820","on":"#44dd88"`, true, true, 0x181820, 0x44dd88},
	} {
		pack, _, err := Parse([]byte(fmt.Sprintf(base, tc.extra)), nil, Options{})
		if err != nil {
			t.Fatalf("%q: %v", tc.extra, err)
		}
		if pack.Colors.CardSet != tc.cardSet || pack.Colors.OnSet != tc.onSet {
			t.Errorf("%q: CardSet=%v OnSet=%v, want CardSet=%v OnSet=%v",
				tc.extra, pack.Colors.CardSet, pack.Colors.OnSet, tc.cardSet, tc.onSet)
		}
		if pack.Colors.Card != tc.card || pack.Colors.On != tc.on {
			t.Errorf("%q: Card=#%06x On=#%06x, want Card=#%06x On=#%06x",
				tc.extra, pack.Colors.Card, pack.Colors.On, tc.card, tc.on)
		}
	}
}

// TestGradientMiddleIsChecked: a gradient whose two stops each read can pass through the words' own
// color on the way, so the colors between are checked too.
func TestGradientMiddleIsChecked(t *testing.T) {
	m := `{"skin":1,"id":"grad","name":"Grad","colors":{"ground":"#000000","card":"#000000","accent":"#767676","text":"#767676","dim":"#767676","rules":"#333333"},"card":{"fill":"gradient","gradient":"#ffffff"}}`
	_, _, err := Parse([]byte(m), nil, Options{})
	if err == nil || !strings.Contains(err.Error(), "on the card gradient") {
		t.Fatalf("a gradient through the words' color was taken: %v", err)
	}
	if n := strings.Count(err.Error(), "on the card gradient"); n != 3 {
		t.Errorf("the gradient's failures reported %d times, want once for each of text, dim and accent", n)
	}
}
