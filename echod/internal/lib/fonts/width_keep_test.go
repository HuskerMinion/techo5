package fonts

import (
	"testing"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// A width a Stack kept is the width measured afresh, asked once or again, with kerning and characters
// from more than one layer, and with Hebrew put in visual order first.
func TestKeptWidthIsTheMeasuredWidth(t *testing.T) {
	goFont, _ := Font(Go, false)
	inter, _ := Font("inter", false)
	a, _ := opentype.NewFace(inter, &opentype.FaceOptions{Size: 30, DPI: 72})
	b, _ := opentype.NewFace(goFont, &opentype.FaceOptions{Size: 30, DPI: 72})
	s := NewStack(nil, Layer{Face: a, Font: inter}, Layer{Face: b, Font: goFont})
	fresh := NewStack(nil, Layer{Face: a, Font: inter}, Layer{Face: b, Font: goFont})

	for _, str := range []string{"", "AVATAR To", "Wi-Fi ♪ connected", "שלום world", "fd10:ca1a:b0de::40ac", "AVATAR To"} {
		for range 2 {
			want := font.MeasureString(fresh, hebrewVisualOrder(str))
			if got := MeasureString(s, str); got != want {
				t.Errorf("MeasureString(%q) = %v, want %v", str, got, want)
			}
		}
	}
	if _, _, ok := s.keptWidth("Wi-Fi ♪ connected"); !ok {
		t.Error("the width was not kept")
	}
}

// A layer dropped for breaking lets every kept width go, and a width measured while it was dropped is
// not kept: the characters it drew have another layer's advances now.
func TestKeptWidthsGoWhenALayerIsDropped(t *testing.T) {
	goFont, _ := Font(Go, false)
	big, _ := opentype.NewFace(goFont, &opentype.FaceOptions{Size: 60, DPI: 72})
	small, _ := opentype.NewFace(goFont, &opentype.FaceOptions{Size: 30, DPI: 72})
	s := NewStack(nil, Layer{Face: big, Font: goFont}, Layer{Face: small, Font: goFont})

	before := MeasureString(s, "hello")
	_, gen, _ := s.keptWidth("other")
	s.layers[0].Face = panicFace{s.layers[0].Face}
	s.GlyphAdvance('h') // the big layer breaks and is dropped
	if len(s.layers) != 1 {
		t.Fatalf("%d layers, want the broken one dropped", len(s.layers))
	}
	after := MeasureString(s, "hello")
	if after == before || after != font.MeasureString(small, "hello") {
		t.Errorf("after the drop %v (before %v), want the small layer's %v", after, before, font.MeasureString(small, "hello"))
	}
	s.keepWidth("other", fixed.I(1), gen) // measured before the drop
	if _, _, ok := s.keptWidth("other"); ok {
		t.Error("a width measured before the layers changed was kept")
	}
}
