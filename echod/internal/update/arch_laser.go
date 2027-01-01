//go:build dot && cannoli && brownie && laser

package update

// archSuffix marks the Echo 4th gen's builds (-tags dot,cannoli,brownie,laser). Never the Echo Dot 4th
// gen's, though the platform is the same: another board (six microphones, two amplifiers, twenty-four
// LEDs) and root filesystem, so a brownie release must not install here, nor this one there
// (Manifest.Serves).
const archSuffix = "-laser"

// rootfsArch is the key this device's root filesystem is published under: arm-laser.
func rootfsArch() string { return arch }
