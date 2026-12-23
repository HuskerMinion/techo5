//go:build spot

package screen

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// On TECHO5's 6.18 kernel the Echo Spot's /dev/fb0 is mediatek-drm's fbdev emulation
// ("mediatekdrmfb"): 480 by 480, 32 bits, 960 lines virtual so two pages pan, and nothing shown until
// it is unblanked. Its backlight is "display-backlight", 0 to 1023, which backlightNode already falls
// back to where the 4.9 LED node is missing.
func init() { unblankOnOpen = spotUnblank(layout.SpotMainline()) }

// spotUnblank is unblankOnOpen as a function of whether the kernel is mainline: only 6.18's fbdev
// emulation needs it.
func spotUnblank(mainline bool) bool { return mainline }
