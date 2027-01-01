//go:build !dot

package setup

import (
	"fmt"
	"net/http"
)

// netbirdSection says where NetBird went: the built-in client is gone (#580), and NetBird's own client
// runs from userdata instead, as its author's add-on. Shown where the built-in could run, which is
// wherever Tailscale can.
func netbirdSection(w http.ResponseWriter, _ string) {
	if !hasTailnet() {
		return
	}
	sectionOpen(w, "netbird", "NetBird", tr("web_netbird_an_addon"))
	fmt.Fprintf(w, `<p class="note" style="margin:0">%s</p>`,
		trf("web_netbird_note_s_s", "https://github.com/tioan/techo5-netbird", "https://github.com/HuskerMinion/techo5/blob/main/docs/external-asp.md#add-ons-others-have-made"))
	sectionClose(w)
}
