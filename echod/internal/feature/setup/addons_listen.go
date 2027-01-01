package setup

import (
	"fmt"
	"html"
	"net/http"
	"slices"
	"strconv"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// How long an add-on with listen.longer may have the device listen on after an answer (listen1), chosen
// on its card.

// listenLimits are the choices, in seconds.
var listenLimits = []int{addonapi.MinListenLimit, addonapi.DefaultListenLimit, 45, 60, addonapi.MaxListenSeconds}

// addonListens is whether add-on id may listen longer; a variable for unit tests.
var addonListens = func(id string) bool {
	g, ok := addons.Get().APIGrantOf(id)
	return ok && slices.Contains(g.Capabilities(), addonapi.CapListenLonger)
}

func init() { saves["addon-listen"] = saveAddonListen }

func addonListen(w http.ResponseWriter, token string, s addons.Status) {
	if !addonListens(s.ID) {
		return
	}
	fmt.Fprintf(w, `<details><summary>%s</summary><div class="body"><form method="post" action="/setup/save">`, tr("web_addons_listen_title"))
	hidden(w, token, "addon-listen")
	fmt.Fprintf(w, `<input type="hidden" name="id" value="%s"><p class="note">%s</p><p><select name="seconds">`,
		html.EscapeString(s.ID), tr("web_addons_listen_note"))
	now := addonhost.ListenLimit(s.ID)
	for _, n := range listenLimits {
		on := ""
		if n == now {
			on = " selected"
		}
		fmt.Fprintf(w, `<option value="%d"%s>%s</option>`, n, on, trf("web_addons_listen_d_seconds", n))
	}
	fmt.Fprintf(w, `</select> <button type="submit">%s</button></p></form></div></details>`, tr("web_save"))
}

func saveAddonListen(r *http.Request) string {
	id, problem := addonID(r)
	if problem != "" {
		return problem
	}
	n, err := strconv.Atoi(r.PostFormValue("seconds"))
	if !addonListens(id) || err != nil || !slices.Contains(listenLimits, n) {
		return tr("web_addons_listen_not_here")
	}
	if err := config.Set().Home().AddonListen(id, n); err != nil {
		return err.Error()
	}
	return ""
}
