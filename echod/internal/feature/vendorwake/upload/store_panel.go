//go:build panel

package upload

const isPanel = true

// storeReady is always false on the Panel: the Android app does not run
// Amazon's wake engine or adopt files for it.
func storeReady(string) bool { return false }
