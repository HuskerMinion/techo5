//go:build dot && !donut

package portal

// here is whether the device has the sign-in at all. Every Dot looks for a network that wants one, which
// is a plain request now and then, and says so (dot.go); only the Dot 3's build opens the hotspot
// (here_donut.go).
func here() bool { return true }

// hotspotHere is whether this device may open the hotspot: not on this build. The Echo Dot 2nd gen and
// the Echo 2nd gen's Wi-Fi driver hung when asked for an access point, and the Echo Dot 5th gen (its own
// build, cannoli) has not been tried: those say what the network wants and how else to get on, and carry
// only that clip.
var hotspotHere = func() bool { return false }

// speaksPassword is whether the password is said rather than shown: a Dot has no screen.
var speaksPassword = func() bool { return true }
