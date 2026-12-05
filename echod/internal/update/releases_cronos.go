//go:build !dot && !spot && !panel

package update

// releases is where Polar's releases are published (.github/workflows/release.yml). A manifest from there
// is only believed when the key in trust.go signed it.
const releases = "https://github.com/fraa2a/polar/releases"
