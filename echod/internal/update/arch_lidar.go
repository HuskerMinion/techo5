//go:build dot && lidar

package update

// archSuffix marks the Echo Plus 2nd gen (lidar) builds on the Dot release channel (releases_dot.go).
const archSuffix = "-lidar"

// rootfsArch is the key this device's root filesystem is published under: arm64-lidar.
func rootfsArch() string { return arch }
