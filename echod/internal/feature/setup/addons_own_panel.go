//go:build panel

package setup

import (
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
)

// An add-on of the owner's own (addons_own.go) is a program run as a user of its own, which Android
// does not let the Panel do: its add-ons are wasm modules inside echod, and the card offers only the
// catalog and the dev folder. So the Panel's card has no "Install your own add-on" section and no
// row is ever marked as the owner's own; these stand in for the functions addons_own.go provides
// where such add-ons can be installed.

// addonOwnWarning is not shown on a Panel, where there is no add-on of the owner's own; the words
// stay here so addonWarningFor has the same shape on both builds.
func addonOwnWarning() string { return `<p>` + tr("web_addons_own_warning") + `</p>` }

// addonWarningFor is the warning above an add-on's box.
func addonWarningFor(own bool) string {
	if own {
		return addonOwnWarning() + addonWarning()
	}
	return addonWarning()
}

func addonsOwn(http.ResponseWriter, string, *addons.Feature) {}

func addonOwnRow(http.ResponseWriter, string, addons.Status) {}

func addonOwnUpdate(http.ResponseWriter, addons.Status) {}
