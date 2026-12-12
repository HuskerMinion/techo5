//go:build !dot

package display

import (
	"fmt"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/setup"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

// The Privacy card's Setup page row. The page is for the settings that are miserable to type here —
// a stream URL, a phone account — and it is off until somebody asks for it, closing itself when it
// is left alone. Getting into it still takes a press on the device, whoever turned it on.

// demo shows a made-up address in place of this device's, for screenshots that will be published.
func setupRow(demo bool) settingRow {
	s := setup.Get()
	row := settingRow{id: "setuppage", label: tr("ui_setup_page"), sub: tr("ui_off"), kind: ctlToggle}
	switch {
	case s.Waiting():
		row.sub, row.on = tr("ui_setup_browser_waiting"), true
	case s.On():
		row.sub, row.on = fmt.Sprintf(tr("ui_setup_open_url"), setupURL()), true
		if demo {
			row.sub = fmt.Sprintf(tr("ui_setup_open_url"), fmt.Sprintf("http://192.168.1.50:%d", web.Port))
		}
	}
	return row
}

// setupURL is what to type into a browser: the address this device is on, not its name. A name is
// what the device is called in Home Assistant, which is not what a browser resolves, and somebody
// standing at the screen with a phone in their hand needs the thing they can type.
func setupURL() string {
	if a := web.TailnetOnlyAddr(); a != "" {
		return fmt.Sprintf("http://%s:%d", a, web.Port) // kept to the tailnet: the home address would be refused
	}
	for _, ip := range metrics.Addresses() {
		if v4 := ip.To4(); v4 != nil {
			return fmt.Sprintf("http://%s:%d", v4, web.Port)
		}
	}
	return fmt.Sprintf(tr("ui_setup_address_fallback"), web.Port)
}

// setupTailnetOnlyRow is the switch that keeps the setup page off the home network while the device is on
// a tailnet (setup's SetTailnetOnly): also here, on the device, so it can be turned off from the screen
// whatever the tailnet is doing.
func setupTailnetOnlyRow() settingRow {
	on := config.Get().SetupPage.TailnetOnly
	row := settingRow{id: "setuptailnet", label: tr("ui_setup_tailnet_only"), sub: tr("ui_setup_tailnet_only_sub"), kind: ctlToggle, on: on}
	if on && !web.TailnetOnlyActive() {
		row.sub = tr("ui_setup_tailnet_only_waiting")
	}
	return row
}
