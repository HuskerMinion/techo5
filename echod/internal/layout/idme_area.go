//go:build (!dot || lidar) && !panel

package layout

import "os"

func kernelRelease() string {
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return string(b)
}

// idmeBootArea is where Amazon keeps idme on the eMMC: the second boot partition. Amazon's kernel
// serves it as /proc/idme; mainline has no idme driver, so it is read from here, read only.
var idmeBootArea = "/dev/mmcblk0boot1"
