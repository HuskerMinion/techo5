//go:build spot && !dot

package portal

import (
	"os"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// here is whether the device has the sign-in at all: the Echo Spot, as the Show does.
func here() bool { return !layout.OnAndroid() }

// spotAPReady is the mark boot.sh leaves once the Spot's Wi-Fi driver (Broadcom's bcmdhd) has read
// TECHO5's config.txt beside its NVRAM and said so: disable_proptx=1 (device.conf WIFI_DRIVER_CONF).
// Without it the driver turns its packet flow control on whenever an access point is up, and the first
// packets the Spot itself sends on ap0 stall the Wi-Fi link: still associated, nothing through, until
// ap0 goes (2026-11-30, 4 of 4 tries; with the setting, 47 minutes with a phone on it and no loss).
var spotAPReady = "/run/techo5/wifi-ap-ready"

// hotspotHere is whether this device may open the hotspot: only once the driver runs with that setting.
// A Spot just updated has it from its first boot on the new image (boot.sh writes it before the driver
// loads); one whose store could not be written never offers a hotspot that would cut its own link.
var hotspotHere = spotHotspot

func spotHotspot() bool {
	_, err := os.Stat(spotAPReady)
	return err == nil
}

// speaksPassword is whether the password is said rather than shown: shown, on the round screen.
var speaksPassword = func() bool { return false }

// deviceAP is the way this device opens its access point: hostapd on an ap0 the session makes from the
// link's phy (apWay).
func deviceAP() apWay { return apWay{iface: defaultAP} }

// sharesLinkChannel is whether the radio keeps an access point on the Wi-Fi link's channel whatever
// iw says: bcmdhd lists two channels at once (#channels <= 2) but runs ap0 beside the link on the
// link's channel only (same channel concurrency); a hotspot asked for channel 6 beaconed on 36.
const sharesLinkChannel = true
