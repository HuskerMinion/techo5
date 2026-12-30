//go:build (dot && cannoli && brownie && laser) || (dot && lidar)

package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/zigbee"
)

func init() {
	saves["zigbee"] = saveZigbee
	findKeywords["zigbee"] = []string{"zigbee", "thread", "matter", "z2m", "zigbee2mqtt", "border", "router"}
}

// radio is the part of the radio the section uses.
type radio interface {
	State() string
	SetOn(bool) error
	SetAddress(string) error
	Protocols() []string // none where the radio does not take a choice
	Protocol() string
	SetProtocol(string) error
}

// zigbeeRadio is the radio; a variable for the tests.
var zigbeeRadio = func() radio { return zigbee.Get() }

// zigbeeSection is the Zigbee and Thread radio (feature/zigbee) of the Echo 4th gen and the Echo Plus 2nd gen:
// off by default, the protocol where the radio runs one at a time, and who may use it besides Home Assistant.
func zigbeeSection(w http.ResponseWriter, token string) {
	c := config.Get().Zigbee
	state := zigbeeRadio().State()
	sum := []string{tr("web_off")}
	if c.On {
		sum = []string{tr("web_on"), state}
	}
	sectionOpen(w, "zigbee", tr("web_zigbee_title"), sum...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "zigbee")
	fmt.Fprintf(w, `
	 <p><label><input type="checkbox" name="on" value="yes" style="width:auto"%s> %s</label></p>`,
		checkedIf(c.On), tr("web_zigbee_switch"))
	if c.On {
		fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_zigbee_now_s", html.EscapeString(state)))
	}
	if choices := zigbeeRadio().Protocols(); len(choices) > 0 {
		choiceField(w, "protocol", tr("web_zigbee_protocol"), choices, zigbeeRadio().Protocol())
	}
	fmt.Fprintf(w, `
	 <label for="zbaddr">%s</label>
	 <input id="zbaddr" name="address" value="%s" placeholder="%s" autocomplete="off">
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_zigbee_address"), html.EscapeString(c.Address), trAttr("web_zigbee_address_placeholder"),
		trf("web_zigbee_note_s", zigbee.Port), tr("web_save"))
	sectionClose(w)
}

func saveZigbee(r *http.Request) string {
	address := strings.TrimSpace(r.PostFormValue("address"))
	// The address first: turned on, the radio is never open to one just taken away.
	if err := zigbeeRadio().SetAddress(address); err != nil {
		return err.Error()
	}
	if v, ok := changed(r, "protocol"); ok && len(zigbeeRadio().Protocols()) > 0 {
		if err := zigbeeRadio().SetProtocol(v); err != nil {
			return err.Error()
		}
	}
	on := r.PostFormValue("on") == "yes"
	if err := zigbeeRadio().SetOn(on); err != nil {
		return err.Error()
	}
	slog.Info("setup page: zigbee and thread radio saved", "on", on, "another_address", address != "")
	return ""
}
