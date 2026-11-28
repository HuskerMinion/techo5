//go:build !dot && !spot

package display

import (
	"image"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vapick"
)

// Every row of the picker and its × are where a finger lands on them, at the Show 5's size and the
// Show 8's: what is drawn and what a tap means come from the same rectangles.
func TestThePickerIsTappedWhereItIsDrawn(t *testing.T) {
	for _, size := range []image.Point{{960, 480}, {1280, 800}} {
		img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
		r := newRenderer(img)
		s := scene{showPick: true, pick: vapick.State{Showing: true, Query: "dune", Items: []vapick.Item{
			{Kind: "movie", Title: "Dune", Year: "2021"},
			{Kind: "movie", Title: "Dune: Parte dos", Year: "2024"},
			{Kind: "show", Title: "Dune: Prophecy"},
		}}}
		r.pickPage(s)

		for i := range s.pick.Items {
			row := r.pickZones[i].r
			if row.Max.Y > r.h-r.s(pickFoot) {
				t.Errorf("%v: row %d runs into the counter's line at %v", size, i, row)
			}
			if _, got := r.pickTapped(row.Min.X+row.Dx()/2, row.Min.Y+row.Dy()/2); got != i {
				t.Errorf("%v: row %d reads as row %d", size, i, got)
			}
		}
		if closeBtn, row := r.pickTapped(r.pickCloseAt.Min.X+r.pickCloseAt.Dx()/2, r.pickCloseAt.Min.Y+r.pickCloseAt.Dy()/2); !closeBtn || row != -1 {
			t.Errorf("%v: the × reads as close=%v row=%d", size, closeBtn, row)
		}
		// Above the first row is the title's line, which is no row.
		if closeBtn, row := r.pickTapped(size.X/2, r.s(pickTop)-r.s(30)); closeBtn || row != -1 {
			t.Errorf("%v: the title reads as close=%v row=%d", size, closeBtn, row)
		}
	}
}
