//go:build !spot

package layout

// SpotMainline is never true off the Spot's build.
func SpotMainline() bool { return false }
