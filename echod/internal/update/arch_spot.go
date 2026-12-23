//go:build spot

package update

import "strings"

// archSuffix marks the Spot's builds, so a release carrying another device's binary offers this one
// nothing rather than the wrong thing.
const archSuffix = "-spot"

// rootfsArch is the key this device's root filesystem is published under: its architecture, as
// for its binary ("arm-spot"; arch_cronos.go has why the Show 8 2nd gen differs). On TECHO5's 6.18
// kernel it is the bare architecture followed by "-rook618" (spot618.go), "arm-rook618" as the
// rootfs's device.conf names it, without the binary's "-spot".
func rootfsArch() string {
	if boardRootfs != "" {
		return strings.TrimSuffix(arch, archSuffix) + "-" + boardRootfs
	}
	return arch
}
