//go:build panel

package setup

import (
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
)

// librariesSection draws nothing on TECHO5 Panel: the owner's folders are what an Echo add-on is
// given through the library API, and a wasm add-on on a Panel has no folders at all — its one
// stream carries API frames, not the library sockets (serve.ErrStreamCaps).
func librariesSection(http.ResponseWriter, string) {}

// librariesHere is false on TECHO5 Panel for the same reason: nothing can be assigned to an add-on
// that has no filesystem.
func librariesHere() bool { return false }

// addonLibraries draws nothing here, for the same reason.
func addonLibraries(http.ResponseWriter, string, addons.Status) {}
