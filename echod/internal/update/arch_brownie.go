//go:build dot && cannoli && brownie && !laser

package update

// archSuffix marks the Echo Dot 4th gen's builds (-tags dot,cannoli,brownie). Never the Echo Dot 5th
// gen's: another SoC (MT8512) and kernel (4.9), so a cannoli release must not install here, nor this
// one there (Manifest.Serves).
const archSuffix = "-brownie"

// rootfsArch is the key this device's root filesystem is published under: arm-brownie.
func rootfsArch() string { return arch }
