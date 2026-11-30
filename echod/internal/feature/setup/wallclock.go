package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/wallclock"
)

func init() { saves["wallclock"] = saveWallClock }

// wallClockSetting is the part of the wall clock the section uses.
type wallClockSetting interface {
	Here() bool
	Enabled() bool
	Address() string
	Status() string
	Set(on bool, address string) error
	Pair() error
}

// wallClocks is wallclock's singleton. A variable for the tests, which do not start Bluetooth.
var wallClocks = func() wallClockSetting { return wallclock.Get() }

// wallClockSection is the Echo Wall Clock: off by default, and paired from here by putting the clock
// in pairing mode and pressing its button. On every device whose Bluetooth is the daemon's; not the
// panel, whose Bluetooth is Android's.
func wallClockSection(w http.ResponseWriter, token string) {
	wc := wallClocks()
	if !wc.Here() {
		return
	}
	sectionOpen(w, "wallclock", "Echo Wall Clock", wallClockSummary(wc.Enabled(), wc.Status())...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "wallclock")
	fmt.Fprintf(w, `
	 <p><label><input type="checkbox" name="on" value="yes" style="width:auto"%s> %s</label></p>
	 <label for="wcaddr">%s</label>
	 <input id="wcaddr" name="address" value="%s" placeholder="%s" autocomplete="off">
	 <p class="note">%s</p>`, checkedIf(wc.Enabled()), tr("web_wallclock_show_timers"), tr("web_wallclock_clock_address"),
		html.EscapeString(wc.Address()), trAttr("web_wallclock_address_placeholder"), tr("web_wallclock_note"))
	if s := wc.Status(); s != "" {
		fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_wallclock_now_s", html.EscapeString(s)))
	}
	fmt.Fprintf(w, `
	 <p><button type="submit">%s</button>
	  <button type="submit" name="pair" value="yes" class="quiet">%s</button></p>
	 </form>`, tr("web_save"), tr("web_wallclock_pair_the_clock"))
	sectionClose(w)
}

// wallClockSummary is the line on the shut card: on or off, and what the clock is doing when it is on.
func wallClockSummary(on bool, status string) []string {
	if !on {
		return []string{tr("web_off")}
	}
	if status == "" {
		return []string{tr("web_on")}
	}
	return []string{tr("web_on"), status}
}

func saveWallClock(r *http.Request) string {
	wc := wallClocks()
	if !wc.Here() {
		return tr("web_wallclock_no_wall_clock")
	}
	on := r.PostFormValue("on") == "yes"
	address := strings.TrimSpace(r.PostFormValue("address"))
	if err := wc.Set(on, address); err != nil {
		return err.Error()
	}
	if r.PostFormValue("pair") != "yes" {
		return ""
	}
	if !on {
		return tr("web_wallclock_turn_on_then_pair")
	}
	if err := wc.Pair(); err != nil {
		return err.Error()
	}
	slog.Info("setup page: wall clock pairing started")
	return ""
}
