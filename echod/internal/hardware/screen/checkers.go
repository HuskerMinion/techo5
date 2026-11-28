//go:build !dot && !spot && !panel

package screen

import (
	"os"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The 1st gen Echo Show 5 (checkers) on LineageOS 18.1 shows the framebuffer through Amazon's
// mtkfb, whose pan does not just move the scan-out: every FBIOPAN_DISPLAY reconfigures the display
// pipeline's overlay layers and triggers a command-queue update (mtkfb_pan_display_impl, then
// primary_display_trigger). On some of its panels that once-a-second trigger, the clock's, shows as a
// frame with the whole picture doubled and shifted sideways, on any page, even one that does not
// change (#494). The pipeline scans the page it shows out of memory on every refresh, so a frame
// written straight into that page is seen without a pan: there, every frame is drawn in place, on
// one page, and the pipeline is never touched again.
//
// Drawing in place can tear where a frame changes while the panel is scanning it out, for a single
// refresh; the doubled frame came on every pan, changed or not. The kd_hsd panel showed no doubled
// frame with flips (filmed at 120 fps), so it keeps them.

// cleanFlipPanels are the checkers panels that flip without the doubled frame, a comma-separated list
// of what their lcm= name ends with. A variable, so a test build can draw in place on one of them too.
var cleanFlipPanels = "st_kd_hsd"

func init() {
	if !layout.Checkers() {
		return
	}
	b, _ := os.ReadFile("/proc/cmdline")
	inPlace = drawsInPlace(string(b), cleanFlipPanels)
}

// drawsInPlace is whether a checkers unit with this kernel command line draws in place: every panel
// but one that flips cleanly, and a unit whose panel is not named.
func drawsInPlace(cmdline, clean string) bool {
	lcm := ""
	for _, f := range strings.Fields(cmdline) {
		if v, ok := strings.CutPrefix(f, "lcm="); ok {
			lcm = v
		}
	}
	for _, p := range strings.Split(clean, ",") {
		if p = strings.TrimSpace(p); p != "" && lcm != "" && strings.HasSuffix(lcm, p) {
			return false
		}
	}
	return true
}
