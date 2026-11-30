//go:build dot && cannoli

package portal

// here is whether the device has the sign-in at all: on every Dot (here_dot.go).
func here() bool { return true }

// hotspotHere is whether this device may open the hotspot: not the Echo Dot 5th gen, where it has not been
// tried. It says what the network wants and how else to get on, and carries only that clip.
var hotspotHere = func() bool { return false }

// deviceAP is the way a hotspot would be opened here, were it allowed.
func deviceAP() apWay { return apWay{iface: defaultAP} }

// speaksPassword is whether the password is said rather than shown: a Dot has no screen.
var speaksPassword = func() bool { return true }
