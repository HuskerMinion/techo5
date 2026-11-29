//go:build dot

package portal

// here is whether the device has the sign-in at all: not a Dot, which has neither the access point nor a
// screen to show a password on.
func here() bool { return false }
