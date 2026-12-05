//go:build !panel

package addons

// On an Echo, add-ons live on userdata and their runtime scratch in RAM: the daemon is root and
// makes both folders itself.
var (
	Root   = "/data/techo5-addons"
	RunDir = "/run/techo5-addons"

	// DevRoot is where hand-dropped add-ons to try live, beside the catalog (dev.go).
	DevRoot = "/data/techo5-addons-dev"
)
