//go:build dot && !(cannoli && brownie && laser)

package all

// zigbeeRadio is empty off the Echo 4th gen, the one device with the radio.
func zigbeeRadio() []string { return nil }
