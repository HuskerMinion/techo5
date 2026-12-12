//go:build !dot && !spot && !panel

package touch

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// The Lenovo Smart Clock's touch controller is MediaTek's own driver ("mtk-tpd"), reporting the
// 480 by 800 portrait panel's axes; the device stands landscape, an 800 by 480 canvas.
func init() {
	if layout.Sparrow() {
		deviceName = "mtk-tpd"
		Width, Height = 800, 480
		rawFallbackW, rawFallbackH = 480, 800
	}
}
