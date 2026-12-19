//go:build !dot

package display

import (
	"fmt"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/improv"
)

// The page that takes a Wi-Fi network from a phone or computer over Bluetooth (feature/improv): its
// words, which the Show and the Spot draw each in their own way. The tap that opens it is what lets a
// network be taken, and leaving it ends the offer. Once joined the setup page is open, and its address
// is shown; getting in still takes a press on the device.

// phoneWifiWords is what the page says for st: what to do, how it stands, and what its button is.
func phoneWifiWords(st improv.Status) (say, note, button string) {
	button = tr("cancel")
	if st.Name != "" {
		say = fmt.Sprintf(tr("ui_improv_how"), st.Name)
	}
	switch st.Phase {
	case improv.Off, improv.Starting:
		say = tr("ui_improv_starting")
	case improv.Waiting:
		note = tr("ui_improv_waiting")
	case improv.Joining:
		note = fmt.Sprintf(tr("ui_wifi_connecting_s"), st.SSID)
	case improv.Failed:
		note = tr("ui_improv_failed")
	case improv.Joined:
		say, button = tr("wifi_connected"), tr("done")
		note = fmt.Sprintf(tr("ui_setup_open_url"), setupURL())
	case improv.Unavailable:
		say, button = tr("ui_improv_unavailable"), tr("done")
	}
	return say, note, button
}

// improvButtonLine is the Bluetooth button's label on one line, where its place has no room for two.
func improvButtonLine() string {
	return strings.ReplaceAll(tr("ui_improv_button"), "\n", " ")
}
