//go:build !dot && !spot && !panel

package update

// releases is where Polar's releases for the Echo Shows would be published. There are none yet, and a
// manifest is only believed when the key in trust.go signed it, so no update is installed from here.
const releases = "https://github.com/fraa2a/polar/releases"
