//go:build dot && cannoli && churro

package update

// archSuffix marks the Echo Pop 1st gen's builds (-tags dot,cannoli,churro). Never another Dot's: another
// SoC family member (MT8519 with 64-bit userspace), kernel (6.18) and sound card, so a cannoli or brownie
// release must not install here, nor this one there (Manifest.Serves).
const archSuffix = "-churro"

// rootfsArch is the key this device's root filesystem is published under: arm64-churro.
func rootfsArch() string { return arch }
