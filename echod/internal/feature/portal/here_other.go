//go:build !dot && !spot

package portal

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// here is whether the device has the sign-in at all: not on a tablet, whose Wi-Fi is Android's.
func here() bool { return !layout.OnAndroid() }

// hotspotHere is whether this device may open the hotspot: anywhere it has the sign-in, as far as the
// build goes (capableLocked looks at the radio and the tools).
var hotspotHere = func() bool { return true }

// speaksPassword is whether the password is said rather than shown: shown, on a screen.
var speaksPassword = func() bool { return false }

// deviceAP is the way this device opens its access point: hostapd on ap0, which a Show's driver keeps or
// the session makes (apWay).
func deviceAP() apWay { return apWay{iface: defaultAP} }
