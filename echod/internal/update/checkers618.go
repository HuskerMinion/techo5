//go:build !dot && !spot && !panel

package update

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// checkers618Rootfs is the 1st gen Show 5 on TECHO5's 6.18 kernel: its root filesystem is keyed
// "arm-checkers618" (tools/linux/checkers618/overlay/etc/techo5/device.conf, T5_ROOTFS_KEY). As
// cronos618.go is for the 2nd gen Show 5.
const checkers618Rootfs = "checkers618"

func init() {
	if layout.CheckersMainline() {
		boardRootfs = checkers618Rootfs
	}
}
