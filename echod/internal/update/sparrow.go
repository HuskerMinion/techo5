//go:build !dot && !spot && !panel

package update

import (
	"runtime"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Lenovo Smart Clock runs the Show's daemon, but none of the Show's releases fits it: its daemon and
// its root filesystem are keyed "-sparrow", which no release carries, so the updater leaves it be.
func init() { keySparrow() }

// onSparrow is the layout's, a variable so a test can stand on the board.
var onSparrow = layout.Sparrow

func keySparrow() {
	if onSparrow() {
		arch = runtime.GOARCH + "-sparrow"
	}
}
