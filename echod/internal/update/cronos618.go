//go:build !dot && !spot && !panel

package update

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// cronos618Rootfs is the 2nd gen Show 5 on TECHO5's 6.18 kernel: its root filesystem is keyed
// "arm-cronos618" (tools/linux/cronos618/overlay/etc/techo5/device.conf, T5_ROOTFS_KEY), never the
// plain "arm" of the 4.9 Shows. The 4.9 rootfs carries 4.9 modules and would not come up on 6.18, and
// a release carrying no cronos618 rootfs leaves a 6.18 Show 5 where it is.
const cronos618Rootfs = "cronos618"

func init() {
	if layout.CronosMainline() {
		boardRootfs = cronos618Rootfs
	}
}
