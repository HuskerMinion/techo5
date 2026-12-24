//go:build !dot && !spot && !panel

package update

import (
	"runtime"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The Lenovo Smart Display 7 runs the Show's daemon, but none of the Show's releases fits it: its
// daemon and its root filesystem are keyed "-ivy", which no release carries, so the updater leaves
// it be, as it does the Smart Clock's "-sparrow" (sparrow.go).
func init() {
	if layout.Ivy() {
		arch = runtime.GOARCH + "-ivy"
		boardRootfs = "ivy"
	}
}
