//go:build dot && iris

package update

// archSuffix marks the Iris's builds. No release carries one, so the Dot's releases, which this build
// looks at, offer it nothing rather than the Dot's program.
const archSuffix = "-iris"

// rootfsArch is a key no release publishes: the Iris keeps its stock root filesystem.
func rootfsArch() string { return arch + archSuffix }
