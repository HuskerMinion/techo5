//go:build dot && donut

package portal

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// here is whether the device has the sign-in at all: on every Dot (here_dot.go).
func here() bool { return true }

// hotspotHere is whether this device may open the hotspot: the Echo Dot 3rd gen and the Echo Input
// (layout.Donut, the MT8516 board), whose MT7668 has the ap0 the Show 5 1st gen's does, run by the same
// driver, and on which hostapd, dnsmasq and the fence were tried with a phone.
var hotspotHere = func() bool { return layout.Donut() }

// speaksPassword is whether the password is said rather than shown: a Dot has no screen.
var speaksPassword = func() bool { return true }

// deviceAP is the way this device opens its access point: hostapd on the ap0 its driver keeps (apWay).
func deviceAP() apWay { return apWay{iface: defaultAP} }
