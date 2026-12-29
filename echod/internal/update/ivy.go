//go:build !dot && !spot && !panel

package update

import (
	"runtime"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Lenovo Smart Display 7 runs the Show's daemon, but none of the Show's releases fits it: its
// daemon and its root filesystem are keyed "-ivy", which no release carries, so the updater leaves
// it be, as it does the Smart Clock's "-sparrow" (sparrow.go).
func init() { keyIvy() }

// onIvy is the layout's, a variable so a test can stand on the board.
var onIvy = layout.Ivy

func keyIvy() {
	if onIvy() {
		arch = runtime.GOARCH + "-ivy"
	}
}
