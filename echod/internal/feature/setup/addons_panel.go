//go:build panel

package setup

import (
	"fmt"
	"net/http"
)

// addonsSection is a line instead of the Add-ons card on a TECHO5 Panel: Android does not let an app
// that targets Android 10 or later run a program it downloaded, so add-ons cannot run there
// (feature/addons, here_panel.go).
func addonsSection(w http.ResponseWriter, _ string) {
	sectionOpen(w, "addons", tr("web_addons_title"), tr("web_addons_not_on_panel"))
	fmt.Fprintf(w, `<p class="note" style="margin:0">%s</p>`, tr("web_addons_panel_why"))
	sectionClose(w)
}

func validAddonRowID(string) string { return "" }
