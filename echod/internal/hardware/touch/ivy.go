//go:build !dot && !spot && !panel

package touch

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// The Lenovo Smart Display 7's touch controller is a FocalTech FT3427 (driver "fts_ts", input event1),
// reporting the 600 by 1024 portrait panel's axes; the device stands landscape, a 1024 by 600 canvas.
// Its kernel also brings up a stub "mtk-tpd" (the clock's controller name), so the name must be the
// FocalTech one to open the panel that is really there.
func init() {
	if layout.Ivy() {
		deviceName = "fts_ts"
		Width, Height = 1024, 600
		rawFallbackW, rawFallbackH = 600, 1024
	}
}
