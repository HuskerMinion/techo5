package polarui

import (
	"strconv"

	"github.com/HuskerMinion/techo5/echod/internal/feature/setup"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

// webSetting is the switch for the web settings page (feature/setup SetAlways), with where to find it.
func (u *UI) webSetting() setting {
	on := setup.Get().Always()
	sub := word("All settings from a browser on your network", "Tutte le impostazioni da un browser della tua rete")
	if on {
		if ips := metrics.Addresses(); len(ips) > 0 {
			sub = "http://" + ips[0].String() + ":" + strconv.Itoa(web.Port) + "/setup"
		}
	}
	return setting{id: "websetup", label: word("Web settings", "Impostazioni web"), sub: sub, kind: "toggle", on: on,
		press: func(int) { saved(setup.Get().SetAlways(!on)) }}
}
