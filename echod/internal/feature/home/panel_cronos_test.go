//go:build !dot && !spot && !panel

package home

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// Photos and the rain map are made at the panel's own size, or they leave part of the screen empty.
func TestPanelSizeIsTheBoards(t *testing.T) {
	defer func(b string) { layout.Board = b }(layout.Board)
	for board, want := range map[string][2]int{
		"cronos": {960, 480}, "checkers": {960, 480}, "crown": {1280, 800}, "ivy": {1024, 600},
	} {
		layout.Board = board
		if w, h := panelSize(); w != want[0] || h != want[1] {
			t.Errorf("%s: %dx%d, want %dx%d", board, w, h, want[0], want[1])
		}
	}
}
