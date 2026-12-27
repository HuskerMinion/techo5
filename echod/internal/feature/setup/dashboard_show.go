//go:build !dot

package setup

import (
	"fmt"
	"html"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// dashboardSection is where a streamed dashboard comes from: the dashcast server's address and the key
// it asks for. Here as well as in the dashboard_server action, since a key is miserable to get into
// an action by hand. The key once saved is never shown again, only whether there is one.
func dashboardSection(w http.ResponseWriter, token string) {
	d := config.Get().Dashboard
	sectionOpen(w, "dashboard", tr("web_dashboard_server_title"), dashboardServerSummary(d, lastCheck.Load())...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "dashboard")
	fmt.Fprintf(w, `<label for="dashaddr">%s</label>
	 <input id="dashaddr" name="address" value="%s" placeholder="192.168.1.20:9555" autocomplete="off">
	 %s%s
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_dashboard_address"), html.EscapeString(d.Server), secretField("dashkey", tr("web_dashboard_key"), "key", d.Key != "", ""),
		checkNote(d.Server), tr("web_dashboard_server_note"), tr("web_save"))
	sectionClose(w)
}

// dashboardServerSummary is the line on the shut card: whether a server is set, whether it has a key,
// and what the last save's check found of it. The key is never said.
func dashboardServerSummary(d config.Dashboard, c *serverCheck) []string {
	if d.Server == "" {
		return []string{tr("web_dashboard_not_set_up")}
	}
	out := []string{tr("web_dashboard_set_up")}
	if d.Key == "" {
		out = append(out, tr("web_dashboard_sum_no_key"))
	}
	if c != nil && strings.Contains(c.said, d.Server) {
		if c.ok {
			out = append(out, tr("web_dashboard_sum_working"))
		} else {
			out = append(out, tr("web_dashboard_sum_not_working"))
		}
	}
	return out
}

// serverCheck is the dashboard server as the last save found it (dashboard.Check).
type serverCheck struct {
	said string
	ok   bool
	at   time.Time
}

// lastCheck is the last save's check, nil before one; it is shown while the address it was for is the
// one saved.
var lastCheck atomic.Pointer[serverCheck]

// checkNote is what the last check found, said beside the server it was for; nothing before one.
func checkNote(server string) string {
	c := lastCheck.Load()
	if c == nil || server == "" || !strings.Contains(c.said, server) {
		return ""
	}
	mark := tr("web_dashboard_not_working")
	if c.ok {
		mark = tr("web_dashboard_working")
	}
	return fmt.Sprintf(`
	 <p class="note">%s</p>`, trf("web_dashboard_checked_s_s_s", mark, c.at.Format("3:04 PM"), html.EscapeString(c.said)))
}

// dashboardPanelSection is the dashboard as a panel by a door wants it, on the Screen tab:
// whether there is one and how it is shown, whether it stands in for the clock, how big its tiles are
// and how they are laid out on the Show, and how long one opened by hand stays up. The same settings are in Home Assistant;
// which dashboard to show is there too, where the list of them is.
func dashboardPanelSection(w http.ResponseWriter, token string) {
	d := config.Get().Dashboard
	sectionOpen(w, "dashpanel", tr("web_dashboard_title"), dashboardPanelSummary(dashboard.Get().Mode(), d.Idle)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "dashpanel")
	fmt.Fprintf(w, `<label for="dashmode">%s</label><select id="dashmode" name="mode">`, tr("web_dashboard_title"))
	for _, m := range dashboard.Modes() {
		// The mode in force, as the dashboard reads it: one this device does not have is Off here too.
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, m, selected(m == dashboard.Get().Mode()), html.EscapeString(opt(m.Label())))
	}
	fmt.Fprint(w, `</select>`)
	if dashboard.HasTiles() {
		fmt.Fprintf(w, `<label for="dashtiles">%s</label><select id="dashtiles" name="tiles">`, tr("web_dashboard_tiles"))
		now := dashboard.Tiles()
		for _, l := range dashboard.TilesChoices() {
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(l), selected(l == now), html.EscapeString(opt(l)))
		}
		fmt.Fprint(w, `</select>`)
		fmt.Fprintf(w, `<label for="dashlayout">%s</label><select id="dashlayout" name="layout">`, tr("web_dashboard_tile_layout"))
		layout := dashboard.Layout()
		for _, l := range dashboard.LayoutChoices() {
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(l), selected(l == layout), html.EscapeString(opt(l)))
		}
		fmt.Fprint(w, `</select>`)
	}
	fmt.Fprintf(w, `<label for="dashback">%s</label><select id="dashback" name="back">`, tr("web_dashboard_back_after"))
	now := dashboard.Back()
	for _, l := range dashboard.BackChoices() {
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(l), selected(l == now), html.EscapeString(opt(l)))
	}
	tesseraNote := ""
	if slices.Contains(dashboard.Modes(), config.DashboardTessera) {
		tesseraNote = " " + tr("web_dashboard_tessera_note")
	}
	idle := ""
	if d.Idle {
		idle = " checked"
	}
	handle := ""
	if dashboard.HasTiles() { // the Show draws the handle; the Spot's dashboard has none
		handle = `<p><label><input type="checkbox" name="handle" value="yes" style="width:auto"` + checked(dashboard.Handle()) +
			`> ` + tr("web_dashboard_show_handle") + `</label> <span class="note">` + tr("web_dashboard_handle_hidden") + `</span></p>`
	}
	var rooms strings.Builder
	if dashboard.HasRooms() { // Rooms is drawn on the Spot alone
		fmt.Fprintf(&rooms, `<label for="dashdrawn">%s</label><select id="dashdrawn" name="drawn_layout">`, tr("web_dashboard_drawn_layout"))
		for _, l := range dashboard.DrawnLayoutChoices() {
			fmt.Fprintf(&rooms, `<option value="%s"%s>%s</option>`, html.EscapeString(l), selected(l == dashboard.DrawnLayout()), html.EscapeString(opt(l)))
		}
		fmt.Fprintf(&rooms, `</select><p class="note">%s</p>`, tr("web_dashboard_drawn_layout_note"))
		fmt.Fprintf(&rooms, `<p><label><input type="checkbox" name="rooms_menu" value="yes" style="width:auto"%s> %s</label><input type="hidden" name="has_rooms_menu" value="yes"></p>`,
			checked(dashboard.RoomsMenu()), tr("web_dashboard_rooms_menu"))
	}
	fmt.Fprintf(w, `</select>
	 <p><label><input type="checkbox" name="idle" value="yes" style="width:auto"%s> %s</label></p>
	 %s
	 %s
	 <p class="note">%s%s %s</p>
	 %s`, idle, tr("web_dashboard_idle"), rooms.String(), handle, tr("web_dashboard_modes_note"), tesseraNote, tr("web_dashboard_back_note"), tokenNote())
	alsoOnRow(w, token, "dashpanel")
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
}

// tokenNote says whether the device has the Home Assistant access a drawn dashboard is read with, and
// if not, where it gets one: Connect to Home Assistant on the Network tab (ha_signin.go). People who
// went looking for a token field here found none (#551).
func tokenNote() string {
	if hass.Get().Ready() {
		return `<p class="note">` + trf("web_dashboard_has_access_s", haAccessLink) + `</p>`
	}
	return `<p class="bad">` + tr("web_dashboard_no_access") + `</p>
	 <p class="note">` + trf("web_dashboard_connect_s", haAccessLink) + `</p>`
}

// haAccessLink is the address of Connect to Home Assistant on the Network tab, for tokenNote's words.
const haAccessLink = "/setup?tab=network&amp;open=haaccess#sec-haaccess"

// saveDashboardPanel keeps what dashboardPanelSection asked, refusing a choice the page did not offer.
func saveDashboardPanel(r *http.Request) string {
	f := dashboard.Get()
	mode := config.DashboardMode(r.PostFormValue("mode"))
	if !slices.Contains(dashboard.Modes(), mode) {
		return tr("web_dashboard_not_a_mode")
	}
	back := r.PostFormValue("back")
	if !slices.Contains(dashboard.BackChoices(), back) {
		return tr("web_dashboard_not_a_back")
	}
	tiles, layout := "", ""
	if dashboard.HasTiles() {
		tiles = r.PostFormValue("tiles")
		if !slices.Contains(dashboard.TilesChoices(), tiles) {
			return tr("web_dashboard_not_a_tile_size")
		}
		// A form from before the setting, or one that leaves it out, leaves it as it is.
		if posted, ok := r.PostForm["layout"]; ok && len(posted) > 0 {
			layout = posted[0]
			if !slices.Contains(dashboard.LayoutChoices(), layout) {
				return tr("web_dashboard_not_a_layout")
			}
		}
	}
	if mode != f.Mode() {
		if err := f.ChooseMode(mode); err != nil {
			return trf("web_dashboard_could_not_save_s", err.Error())
		}
	}
	if on := r.PostFormValue("idle") == "yes"; on != f.Idle() {
		if err := f.ChooseIdle(on); err != nil {
			return trf("web_dashboard_could_not_save_s", err.Error())
		}
	}
	// A form from before the setting, or one that leaves it out, leaves it as it is.
	if posted, ok := r.PostForm["drawn_layout"]; ok && len(posted) > 0 && dashboard.HasRooms() && posted[0] != dashboard.DrawnLayout() {
		if !slices.Contains(dashboard.DrawnLayoutChoices(), posted[0]) {
			return tr("web_dashboard_not_a_layout")
		}
		if err := f.ChooseDrawnLayout(posted[0]); err != nil {
			return trf("web_dashboard_could_not_save_s", err.Error())
		}
	}
	// A box left clear sends nothing: has_rooms_menu says that the form had one.
	if dashboard.HasRooms() && r.PostFormValue("has_rooms_menu") != "" {
		if on := r.PostFormValue("rooms_menu") == "yes"; on != dashboard.RoomsMenu() {
			if err := f.ChooseRoomsMenu(on); err != nil {
				return trf("web_dashboard_could_not_save_s", err.Error())
			}
		}
	}
	if dashboard.HasTiles() {
		if on := r.PostFormValue("handle") == "yes"; on != dashboard.Handle() {
			if err := f.ChooseHandle(on); err != nil {
				return trf("web_dashboard_could_not_save_s", err.Error())
			}
		}
	}
	if back != dashboard.Back() {
		f.SetBack(back)
	}
	if tiles != "" && tiles != dashboard.Tiles() {
		f.SetTiles(tiles)
	}
	if layout != "" && layout != dashboard.Layout() {
		f.SetLayout(layout)
	}
	return ""
}

// saveDashboard keeps the server, and the key when a new one was typed. The address is cleaned up
// by SetServer (a pasted https://…/ becomes host:port), and one it cannot make sense of is said
// here rather than saved.
func saveDashboard(r *http.Request) string {
	addr := r.PostFormValue("address")
	key := strings.TrimSpace(r.PostFormValue("key"))
	if key == "" {
		key = config.Get().Dashboard.Key
	}
	if err := dashboard.Get().SetServer(addr, key); err != nil {
		return trf("web_dashboard_could_not_save_s", err.Error())
	}
	// Tried at once, so a wrong address or key is said here rather than found as an empty screen.
	d := config.Get().Dashboard
	if d.Server == "" {
		lastCheck.Store(nil)
		return ""
	}
	said, ok := dashboard.Check(d.Server, d.Key)
	lastCheck.Store(&serverCheck{said: said, ok: ok, at: time.Now()})
	if !ok {
		return trf("web_dashboard_saved_but_s", strings.ToLower(said[:1])+said[1:])
	}
	return ""
}

// dashboardPanelSummary is the line on the shut card: how the dashboard is shown, or Off, and whether
// it stands in for the clock.
func dashboardPanelSummary(mode config.DashboardMode, idle bool) []string {
	if mode == config.DashboardOff {
		return []string{tr("web_off")}
	}
	out := []string{opt(mode.Label())}
	if idle {
		out = append(out, tr("web_dashboard_sum_in_place_of_clock"))
	}
	return out
}
