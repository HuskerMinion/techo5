//go:build !dot && !spot && !panel

package update

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// The Lenovo Smart Display 8's root filesystem is keyed "arm-amber": the Show's arm daemon on the
// ThinkSmart View's kernel, with its own store, device tree and boot script. No other Show's rootfs may land on it, nor
// its on them, and a release carrying none leaves a Smart Display where it is.
func init() {
	if layout.Amber() {
		boardRootfs = "amber"
	}
}
