//go:build !dot && !spot

package tessera

import (
	"slices"
	"testing"
)

// The Show 5's choices keep cells of 120 pixels or more and not much longer one way than the other.
func TestGridChoices(t *testing.T) {
	got := gridChoices(grid{960, 480, 4, 2})
	for _, want := range []string{"4x2", "6x3", "8x4", "3x2"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is not offered on a Show 5: %v", want, got)
		}
	}
	for _, not := range []string{"8x1", "1x4", "9x2", "6x5"} {
		if slices.Contains(got, not) {
			t.Errorf("%s is offered on a Show 5: %v", not, got)
		}
	}
}

// A grid chosen is in force where the screen has room for it, and the screen's own otherwise.
func TestChosen(t *testing.T) {
	base := grid{960, 480, 4, 2}
	if g := chosen(base, "6x3"); g != (grid{960, 480, 6, 3}) {
		t.Errorf("6x3 gave %v", g)
	}
	for _, c := range []string{"", "Automatic (4x2)", "9x9", "6 x 3"} {
		if g := chosen(base, c); g != base {
			t.Errorf("%q gave %v, want the screen's own", c, g)
		}
	}
}

// Portrait screens flip the column and row limits so tall panels offer tall grids up to eight rows
// and reject landscape-only shapes.
func TestGridChoicesPortrait(t *testing.T) {
	got800 := gridChoices(grid{800, 1280, 3, 4})
	for _, want := range []string{"3x4", "3x5", "3x6", "4x6", "4x8"} {
		if !slices.Contains(got800, want) {
			t.Errorf("%s is not offered on an 800x1280 portrait panel: %v", want, got800)
		}
	}
	for _, not := range []string{"5x3", "6x3", "6x6", "1x4", "4x1", "3x9"} {
		if slices.Contains(got800, not) {
			t.Errorf("%s is offered on an 800x1280 portrait panel: %v", not, got800)
		}
	}

	got768 := gridChoices(grid{768, 1280, 3, 5})
	for _, want := range []string{"3x4", "3x5", "3x6", "4x6"} {
		if !slices.Contains(got768, want) {
			t.Errorf("%s is not offered on a 768x1280 portrait panel: %v", want, got768)
		}
	}
	for _, not := range []string{"5x3", "6x4", "3x9"} {
		if slices.Contains(got768, not) {
			t.Errorf("%s is offered on a 768x1280 portrait panel: %v", not, got768)
		}
	}

	// A tall 600x1280 panel picks 3x6 automatically, so 3x6 must be offered in its choices.
	got600 := gridChoices(grid{600, 1280, 3, 6})
	if !slices.Contains(got600, "3x6") {
		t.Errorf("3x6 is not offered on a 600x1280 portrait panel: %v", got600)
	}

	base := grid{800, 1280, 3, 4}
	if g := chosen(base, "3x6"); g != (grid{800, 1280, 3, 6}) {
		t.Errorf("3x6 on portrait gave %v", g)
	}
	if g := chosen(base, "5x3"); g != base {
		t.Errorf("landscape-only 5x3 on portrait gave %v, want %v", g, base)
	}
}
