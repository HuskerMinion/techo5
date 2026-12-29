//go:build dot && (!cannoli || brownie || churro) && !lidar

package all

// boardTemp is empty off the Echo Dot 5th gen: the Echo 4th gen has one too, but only where
// its sensor answers, which it does not in a test.
func boardTemp() []string { return nil }
