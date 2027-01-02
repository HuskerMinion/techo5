package segclock

import "testing"

func TestEveryStyleHasTenDigitsOfItsOwn(t *testing.T) {
	if len(styleDigits) != len(Styles)-1 {
		t.Errorf("%d styles named, %d drawn besides the default", len(Styles), len(styleDigits))
	}
	for _, style := range Styles {
		seen := map[[matrixRows]uint8]rune{}
		for r := '0'; r <= '9'; r++ {
			d := digitShape(r, style)
			if other, same := seen[d]; same {
				t.Errorf("%s: %c looks like %c", style, r, other)
			}
			seen[d] = r
			if d[0] == 0 || d[matrixRows-1] == 0 {
				t.Errorf("%s: %c is not the full height", style, r)
			}
			for _, row := range d {
				if row > 0b1111 {
					t.Errorf("%s: %c is wider than four LEDs", style, r)
				}
			}
			if want := matrixFont[r]; style == Styles[0] && d != want {
				t.Errorf("the default's %c is %v, want %v", r, d, want)
			}
		}
		for _, r := range "-° " {
			if digitShape(r, style) != matrixFont[r] {
				t.Errorf("%s: %q is not the one every style has", style, r)
			}
		}
	}
}

func TestStyleOf(t *testing.T) {
	for name, want := range map[string]string{"": "Rounded", "Rounded": "Rounded", "Square": "Square", "Bold": "Bold", "Comic": "Rounded"} {
		if got := StyleOf(name); got != want {
			t.Errorf("%q is %q, want %q", name, got, want)
		}
	}
}

func TestTheFaceIsDrawnInItsStyle(t *testing.T) {
	// 0 is 10 LEDs rounded and 14 square. No style, or one there is not, is the default.
	for style, want := range map[string]int{"": 10, "Rounded": 10, "Comic": 10, "Square": 14} {
		if got := matrixLit(matrixFace(Face{Text: "0", Style: style}, 1)); got != want {
			t.Errorf("0 in %q lights %d, want %d", style, got, want)
		}
	}
}
