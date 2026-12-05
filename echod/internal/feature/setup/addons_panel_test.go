//go:build panel

package setup

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// A Panel's setup page carries the Add-ons card like any device's: the Panel runs add-ons as wasm
// modules inside echod (feature/addons, wasmHost), so there is a card to manage them with — and
// no line saying they cannot be here.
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
}
