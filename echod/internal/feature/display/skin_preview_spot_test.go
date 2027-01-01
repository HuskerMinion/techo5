//go:build spot

package display

import "os"

// PREVIEW_SKIN draws every Spot preview in that skin, as skin_preview_test.go does the Show's.
func init() {
	if v := os.Getenv("PREVIEW_SKIN"); v != "" {
		skinPreview = v
		applySkin(nil, 0, 0)
	}
}
