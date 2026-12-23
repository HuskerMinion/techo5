//go:build linux && dot

package btaudio

import (
	"runtime"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// brownieArch is runtime.GOARCH ("arm" on Amazon's 32-bit 4.9 kernel, "arm64" on TECHO5's 64-bit
// mainline 6.18 kernel). A variable so tests can exercise both kernels on any host.
var brownieArch = runtime.GOARCH

// isBrownieMainline is the Echo Dot 4th gen (brownie) on TECHO5's 64-bit 6.18 kernel: the kernel's
// own btmtksdio drives its MT7663, the same chip as athena on mainline, with Secure Connections off
// for good. On Amazon's 32-bit 4.9 kernel (arm), btbridge drives /dev/stpbt and the setting is offered.
func isBrownieMainline() bool { return layout.Brownie() && brownieArch == "arm64" }
