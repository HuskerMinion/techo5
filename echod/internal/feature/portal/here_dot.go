//go:build dot && !donut && !cannoli && !lidar

package portal

import (
	"os"
	"strings"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// here is whether the device has the sign-in at all. Every Dot looks for a network that wants one, which
// is a plain request now and then, and says so (dot.go).
func here() bool { return true }

// apFixMarker is the read-only parameter techo5-dot's kernel patch 0050 adds to the MT8163's Wi-Fi driver
// (wlan_mt), always Y: the running kernel has the fix for the panic that a Wi-Fi 6 phone joining its access
// point set off (an element with no checker called through a NULL pointer). The kernel's release is the
// same with the fix or without, so this is the only way to tell.
const apFixMarker = "/sys/module/wlan_mt/parameters/techo5_ap_ie_checked"

// hotspotHere is whether this device may open the hotspot: the Echo Dot 2nd gen (biscuit) and the Echo 2nd
// gen (radar, the same driver on the same 3.18 kernel and patches), on Amazon's 3.18 kernel with patch
// 0050 in it. Not the Echo 2nd gen on Linux 6.1 (LibreEcho's driver, untried). Looked at once: neither the
// kernel nor its parameters change while it runs.
var hotspotHere = sync.OnceValue(func() bool {
	if layout.Board != "biscuit" && !layout.Radar() {
		return false
	}
	release, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	marker, _ := os.ReadFile(apFixMarker)
	return gen2Ready(string(release), string(marker))
})

// gen2Ready is whether a kernel of this release with this marker's value may run the access point: 3.18,
// Amazon's, and the marker Y (patch 0050).
func gen2Ready(release, marker string) bool {
	return strings.HasPrefix(strings.TrimSpace(release), "3.18.") && strings.TrimSpace(marker) == "Y"
}

// deviceAP is the way this device opens its access point: wpa_supplicant on p2p0 (apWay).
func deviceAP() apWay { return apWay{iface: p2pAP, supplicant: true} }

// speaksPassword is whether the password is said rather than shown: a Dot has no screen.
var speaksPassword = func() bool { return true }
