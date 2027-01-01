//go:build !dot && !panel

package vendorwake

// StoreDir is the writable state directory on /data where Shows and Spot keep the adopted engine
// (matches layout.StateDir; /store is mounted read-only on those images). It is a variable so tests
// can override it.
var StoreDir = "/data/misc/techo5"

const isPanel = false
