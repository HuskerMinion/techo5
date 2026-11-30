package setup

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
)

// lockSection is the settings lock (feature/security lock.go): a PIN the device asks for before its
// settings change. Only on a device with a screen. The PIN is never shown.
func lockSection(w http.ResponseWriter, token string) {
	if !hasScreen {
		return
	}
	sectionOpen(w, "lock", tr("web_lock_title"), onOff(security.LockSet()))
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "lock")
	state := tr("web_lock_state_off")
	if security.LockSet() {
		state = tr("web_lock_state_on")
	}
	// The PIN is a secret as the others are (secret.go): never written into the page, with a Show box for
	// a PIN typed on a phone. It is not secretField's "leave it empty to keep it": an empty PIN is
	// refused, and the state above already says whether one is set.
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s %s</p>
	 %s
	 <p><button type="submit" name="do" value="set">%s</button></p></form>`, state, tr("web_lock_note"),
		onceField("lockpin", tr("web_lock_new_pin"), "pin", `inputmode="numeric" pattern="[0-9]{4,8}" required`), tr("web_lock_set_pin"))
	if security.LockSet() {
		// The screen itself behind the PIN (#799), for a child's device; a form of its own, as the screen's
		// row is one of its own.
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "lock")
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="toopen" value="yes" style="width:auto"%s> %s</label></p>
		 <p><button type="submit" name="do" value="toopen">%s</button></p></form>`, checkedIf(config.Get().Security.LockToOpen),
			tr("web_lock_to_open"), tr("web_save"))
		// Turning it off is a form of its own, behind a box to tick: it was a button beside Set the
		// PIN, and one press there left the settings open to anyone at the screen.
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "lock")
		fmt.Fprintf(w, `<p><label><input type="checkbox" name="understood" value="yes">
		  %s</label></p>
		 <p><button type="submit" name="do" value="clear" class="danger">%s</button></p></form>`, tr("web_lock_off_understood"), tr("web_lock_turn_off"))
	}
	sectionClose(w)
}

func saveLock(r *http.Request) string {
	if r.PostFormValue("do") == "toopen" {
		if err := security.Get().SetLockToOpen(r.PostFormValue("toopen") == "yes"); err != nil {
			return err.Error()
		}
		return ""
	}
	pin := ""
	if r.PostFormValue("do") == "clear" && r.PostFormValue("understood") != "yes" {
		return tr("web_lock_tick_box")
	}
	if r.PostFormValue("do") != "clear" {
		pin = r.PostFormValue("pin")
		if pin == "" {
			return tr("web_lock_type_pin")
		}
	}
	if err := security.Get().SetPIN(pin); err != nil {
		return err.Error()
	}
	slog.Info("setup page: settings lock", "on", pin != "")
	return ""
}
