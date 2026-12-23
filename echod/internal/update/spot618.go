//go:build spot

package update

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// spot618Rootfs is the Echo Spot on TECHO5's 6.18 kernel: its root filesystem is keyed "arm-rook618"
// (tools/linux/rook618/overlay/etc/techo5/device.conf, T5_ROOTFS_KEY), never the plain "arm" of the
// 4.9 Spot. The 4.9 rootfs carries 4.9 modules and would not come up on 6.18, and a release carrying
// no rook618 rootfs leaves a 6.18 Spot where it is. As cronos618.go is for the 2nd gen Show 5.
const spot618Rootfs = "rook618"

// boardRootfs, when set, is the name this Spot's rootfs is keyed by after the architecture
// ("arm-<boardRootfs>"). Empty on 4.9.
var boardRootfs string

func init() {
	if layout.SpotMainline() {
		boardRootfs = spot618Rootfs
	}
}
