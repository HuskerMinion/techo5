//go:build panel

package setup

// addonsPanelNote is the line the Add-ons card adds on a Panel when it has nothing to offer: the
// catalog names no Panel devices yet, and the only add-ons that run are the ones dropped in the
// app's dev folder, which a release build cannot write to. An empty card that says nothing reads
// as broken; this says why it is empty (addons.go). Empty counts: nothing installed, nothing free
// to install.
func addonsPanelNote(installed, free int) string {
	if installed > 0 || free > 0 {
		return ""
	}
	return tr("web_addons_panel_empty")
}
