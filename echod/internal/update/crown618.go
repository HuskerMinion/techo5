//go:build !dot && !spot && !panel

package update

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// crown618Rootfs is the 1st gen Show 8 on TECHO5's 6.18 kernel: its root filesystem is keyed
// "arm-crown618" (tools/linux/crown618/overlay/etc/techo5/device.conf, T5_ROOTFS_KEY). As
// cronos618.go is for the 2nd gen Show 5.
const crown618Rootfs = "crown618"

func init() {
	if layout.CrownMainline() {
		boardRootfs = crown618Rootfs
	}
}
