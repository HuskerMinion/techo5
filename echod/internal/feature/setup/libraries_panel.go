//go:build panel

package setup

import "net/http"

// librariesSection draws nothing on TECHO5 Panel, which does not run add-ons.
func librariesSection(http.ResponseWriter, string) {}

// librariesHere is false on TECHO5 Panel: no add-ons, so no libraries.
func librariesHere() bool { return false }
