//go:build panel

package setup

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// A Panel's setup page carries the Add-ons card like any device's: the Panel runs add-ons as wasm
// modules inside echod (feature/addons, wasmHost), so there is a card to manage them with — and
// no line saying they cannot be here. And when the card has nothing to offer — no Panel device in
// the catalog, nothing installed — it says why rather than showing nothing.
func TestThePanelShowsTheAddonsCard(t *testing.T) {
	w := httptest.NewRecorder()
	addonsSection(w, "tok")
	body := w.Body.String()
	if strings.Contains(body, "Add-ons are not part of TECHO5 Panel") {
		t.Errorf("the Panel still says add-ons are not here:\n%s", body)
	}
	if !strings.Contains(body, `id="sec-addons"`) || !strings.Contains(body, "<form") {
		t.Errorf("the Panel's add-ons card:\n%s", body)
	}
	if strings.Contains(body, tr("web_addons_own_title")) {
		t.Errorf("a Panel offers no add-on of the owner's own:\n%s", body)
	}
	if !strings.Contains(body, "WebAssembly") {
		t.Errorf("the empty Panel card does not explain itself:\n%s", body)
	}
}

// The note is for the empty card only: one installed add-on or one free one to install is the
// card doing its job, and needs no explaining (addons_panel.go).
func TestThePanelOnlyExplainsAnEmptyCard(t *testing.T) {
	if addonsPanelNote(1, 0) != "" || addonsPanelNote(0, 3) != "" {
		t.Error("a card with something on it does not need the note")
	}
	if addonsPanelNote(0, 0) == "" {
		t.Error("an empty Panel card says nothing about why it is empty")
	}
}
