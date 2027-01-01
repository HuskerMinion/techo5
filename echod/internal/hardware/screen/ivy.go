//go:build !dot && !spot && !panel

package screen

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// The Lenovo Smart Display 7's panel is 600 by 1024 (jd9364, BOE), reached through MediaTek's display
// manager exactly as the Smart Clock's 480 by 800 panel is (sparrow.go, openMTKDispMgr): the same
// MT8167 display stack, only a larger panel. It stands in landscape, so the canvas is turned onto it
// (rotated, geometry_cronos.go), the 1024 by 600 the user sees.
const ivyPanelW, ivyPanelH = 600, 1024

func init() {
	if layout.Ivy() {
		registerOutput(outputOpener{name: "mtk-disp-mgr", open: openIvy})
	}
}

func openIvy() (*Device, error) { return openMTKDispMgr(ivyPanelW, ivyPanelH) }
