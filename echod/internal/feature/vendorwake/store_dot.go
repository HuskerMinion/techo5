//go:build dot

package vendorwake

// StoreDir is the Dots' writable device store, where the boot script and AdoptScript keep the
// adopted engine. It is a variable so tests can override it.
var StoreDir = "/store/techo5"

const isPanel = false
