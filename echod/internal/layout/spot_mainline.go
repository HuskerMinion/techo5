//go:build spot

package layout

import "os"

// The Echo Spot can also run TECHO5's 6.18 kernel (tools/linux/mt8163) instead of LineageOS's 4.9
// one. The board is the same, so Board still reads rook; what changes is every driver's name, and
// that 6.18 has no /proc/idme. SpotMainline tells the two apart from the kernel's release alone, as
// AthenaMainline and CronosMainline do on the Show build.
var spotMainline = mainlineRelease(kernelRelease())

// SpotMainline is whether this is the Echo Spot on a mainline kernel.
func SpotMainline() bool { return spotMainline }

// idmeFallback reads one idme field from the eMMC where /proc/idme is missing: on 6.18, from idme's
// area on the second boot partition, read only. On 4.9 /proc/idme is always there, so nothing.
func idmeFallback(name string) (string, bool) {
	if !spotMainline {
		return "", false
	}
	b, err := os.ReadFile(idmeBootArea)
	if err != nil {
		return "", false
	}
	return parseIdme(b, name)
}
