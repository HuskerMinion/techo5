//go:build dot && lidar

package portal

// here is whether the device has captive-portal sign-in at all: on every Dot (here_dot.go).
func here() bool { return true }

// hotspotHere is whether this device may open a captive-portal hotspot.
//
// TODO: Verify AP interface support (hostapd / wpa_supplicant AP mode on MT7668) on a lidar unit
// running the mainline kernel before enabling the hotspot.
var hotspotHere = func() bool { return false }

// speaksPassword is whether the password is said rather than shown: lidar has no screen.
var speaksPassword = func() bool { return true }

// deviceAP is the access-point interface used if hotspotHere is enabled.
func deviceAP() apWay { return apWay{iface: defaultAP} }
