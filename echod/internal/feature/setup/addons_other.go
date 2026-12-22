//go:build !panel

package setup

// addonsPanelNote is nothing off a Panel: the catalog names those devices and the card has
// something to offer (addons_panel.go).
func addonsPanelNote(int, int) string { return "" }
