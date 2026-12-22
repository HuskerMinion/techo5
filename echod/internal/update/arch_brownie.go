//go:build dot && cannoli && brownie && !laser

package update

// archSuffix marks the Echo Dot 4th gen's builds (-tags dot,cannoli,brownie): "arm-brownie" on Amazon's
// 32-bit 4.9 kernel and "arm64-brownie" on TECHO5's 64-bit mainline 6.18 kernel. Never another Dot's:
// another SoC (MT8512), so a cannoli release must not install here, nor this one there (Manifest.Serves).
const archSuffix = "-brownie"

// rootfsArch is the key this device's root filesystem is published under: arm-brownie or arm64-brownie, or
// on a 6.18 unit whose store holds SquashFS slots (imageMode) arm64-brownie618, the image no 4.9 daemon
// can match.
func rootfsArch() string {
	if imageMode() {
		return rootfsKey618
	}
	return arch
}
