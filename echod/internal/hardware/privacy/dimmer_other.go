//go:build !dot || !cannoli || brownie || churro

package privacy

// LightDimmer is nil on a device whose mute light has no range.
func LightDimmer() Dimmer { return nil }
