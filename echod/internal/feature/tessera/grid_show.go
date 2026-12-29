//go:build !dot && !spot && !panel

package tessera

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// screenGrid is the grid of this Show's screen, known from its board. A variable: a board of this
// build whose screen is none of the Shows' sets its own (gridForSize, from its panel's size).
var screenGrid = func() grid {
	if layout.Ivy() {
		return gridForSize(1024, 600)
	}
	return gridFor(layout.Show8() || layout.ThinkSmart() || layout.Amber(), layout.Skylight())
}

// screenDPI is the density of this Show's glass, which the add-on's editor sizes its preview by: 960 by
// 480 on 5.5 inches, 1280 by 800 on 8, and 1024 by 600 on the Smart Display's 7. 0, which says nothing, for a screen whose size is not known.
func screenDPI() int {
	switch {
	case layout.Show5():
		return 195
	case layout.Show8() || layout.ThinkSmart() || layout.Amber():
		return 189
	case layout.Ivy():
		return 170
	}
	return 0
}
