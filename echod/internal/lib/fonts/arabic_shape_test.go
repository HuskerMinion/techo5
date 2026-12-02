package fonts

import (
	"bytes"
	ttf "github.com/go-text/typesetting/font"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"os"
	"testing"
)

func TestArabicShaping(t *testing.T) {
	face := arabicFace(t, 48)
	st := face
	word := "\u0645\u0631\u062d\u0628\u0627"
	sh := st.shape(word)
	if sh == nil || len(sh.glyphs) == 0 {
		t.Fatal("Arabic shaping unavailable")
	}
	var buf sfnt.Buffer
	naive := map[sfnt.GlyphIndex]bool{}
	for _, r := range word {
		g, _ := sh.font.GlyphIndex(&buf, r)
		naive[g] = true
	}
	joined := false
	for _, g := range sh.glyphs {
		if !naive[sfnt.GlyphIndex(g.GlyphID)] {
			joined = true
		}
		t.Logf("glyph=%d cluster=%d advance=%v", g.GlyphID, g.ClusterIndex, g.XAdvance)
	}
	if !joined {
		t.Fatal("Arabic contextual shaping not detected")
	}
	if sh.glyphs[0].ClusterIndex <= sh.glyphs[len(sh.glyphs)-1].ClusterIndex {
		t.Error("Arabic glyph order is not RTL")
	}
	b, adv := BoundString(face, word)
	if b.Empty() || adv <= 0 || adv != MeasureString(face, word) {
		t.Errorf("inconsistent Arabic bounds or advance: %v %v", b, adv)
	}
}

func arabicFace(t *testing.T, size float64) *Stack {
	t.Helper()
	path := os.Getenv("TECHO5_ARABIC_FONT")
	if path == "" {
		t.Skip("TECHO5_ARABIC_FONT is not set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := sfnt.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		t.Fatal(err)
	}
	source := &shapeSource{open: func() (*ttf.Face, error) { return ttf.ParseTTF(bytes.NewReader(data)) }}
	goFonts, err := fontsOf(Go)
	if err != nil {
		t.Fatal(err)
	}
	goFace, err := opentype.NewFace(goFonts[0], &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		t.Fatal(err)
	}
	st := NewStack(goFace, Layer{Face: goFace, Font: goFonts[0]}, Layer{Face: face, Font: f, shaper: source})
	st.size = size
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	return st
}

func TestArabicGlyphCoverage(t *testing.T) {
	st := arabicFace(t, 42)
	for i, layer := range st.layers {
		var buf sfnt.Buffer
		for _, r := range []rune{0x0028, 0x0029, 0x061F, 0x0645} {
			g, err := layer.Font.GlyphIndex(&buf, r)
			t.Logf("layer=%d rune=U+%04X glyph=%d err=%v", i, r, g, err)
		}
	}
}

func TestArabicMissingGlyphs(t *testing.T) {
	face := arabicFace(t, 42)
	_, rr := displayRuns(face, "\u0645\u0631\u062d\u0628\u0627 (\u0628\u0643\u0645)")
	for _, r := range rr {
		if r.shape == nil {
			continue
		}
		for _, g := range r.shape.glyphs {
			if g.GlyphID == 0 {
				t.Errorf("missing glyph in shaped run %q at cluster %d", r.text, g.ClusterIndex)
			}
		}
	}
}
