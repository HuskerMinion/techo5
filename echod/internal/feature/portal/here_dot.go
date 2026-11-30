//go:build dot

package portal

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// here is whether the device has the sign-in at all. Every Dot looks for a network that wants one, which
// is a plain request now and then, and says so (dot.go); only some can open the hotspot (hotspotHere).
func here() bool { return true }

// hotspotHere is whether this device may open the hotspot: the Echo Dot 3rd gen and the Echo Input
// (layout.Donut, the MT8516 board), whose MT7668 has the ap0 the Show 5 1st gen's does, run by the same
// driver, and on which hostapd, dnsmasq and the fence were tried with a phone. Not the Echo Dot 2nd gen or
// the Echo 2nd gen, whose Wi-Fi driver hung when asked for an access point, nor the Echo Dot 5th gen
// (cannoli), where it has not been tried: those say what the network wants and how else to get on.
var hotspotHere = func() bool { return layout.Donut() && !layout.Cannoli() }

// speaksPassword is whether the password is said rather than shown: a Dot has no screen.
var speaksPassword = func() bool { return true }
