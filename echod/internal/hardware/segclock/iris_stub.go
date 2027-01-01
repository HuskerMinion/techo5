//go:build !iris

package segclock

// findIris returns nil on devices that are not the Iris.
func findIris() *Clock { return nil }
