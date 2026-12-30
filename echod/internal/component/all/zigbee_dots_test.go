//go:build dot && !(cannoli && brownie && laser) && !lidar

package all

// zigbeeRadio is empty off the Echo 4th gen and the Echo Plus 2nd gen, the two with the radio.
func zigbeeRadio() []string { return nil }
