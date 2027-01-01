//go:build !panel

package wake

// ImageDir is where the Linux image carries its stock wake word models, the same directory boot.sh
// copies from at start. A variable so tests can point it at a temporary directory.
var ImageDir = "/usr/share/techo5/models"

// appRestoresStock: off the Panel nothing but ImageDir puts a stock word back.
const appRestoresStock = false
