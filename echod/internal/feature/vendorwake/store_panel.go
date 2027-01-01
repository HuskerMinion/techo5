//go:build panel

package vendorwake

// StoreDir is empty on the Panel: the Android app does not run Amazon's wake engine.
var StoreDir = ""

const isPanel = true
