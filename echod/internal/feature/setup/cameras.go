package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/doorbell"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// haCamerasSection is which of Home Assistant's cameras the device lists (the home_cameras action):
// None, All, or These. It says plainly which ones that is right now. A device never told lists All.
func haCamerasSection(w http.ResponseWriter, token string) {
	h := config.Get().Home
	mode, list := "these", h.Cameras
	switch {
	case h.NoHACameras():
		mode = "none"
	case h.AllHACameras():
		mode = "all"
		list = nil
		for _, c := range home.Get().Cameras() {
			if isHACamera(c.Entity) {
				list = append(list, c)
			}
		}
	}
	var names []string
	for _, c := range list {
		names = append(names, html.EscapeString(c.Name))
	}
	sectionOpen(w, "hacameras", tr("web_cameras_ha_title"), haCamerasSummary(mode, list)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "hacameras")
	var now string
	switch {
	case mode == "none":
		now = tr("web_cameras_lists_none")
	case mode == "all" && len(names) == 0:
		now = tr("web_cameras_lists_all_none_yet")
	case mode == "all":
		now = trf("web_cameras_lists_all_d_s", len(names), strings.Join(names, ", "))
	default:
		now = trf("web_cameras_lists_these_d_s", len(names), strings.Join(names, ", "))
	}
	fmt.Fprintf(w, `<p style="margin:0">%s</p>`, now)
	var lines []string
	for _, c := range list {
		lines = append(lines, c.Entity+"="+c.Name)
	}
	text := strings.Join(lines, "\n")
	fmt.Fprintf(w, `<p><label><input type="radio" name="mode" value="none"%s> %s</label>
	 <label><input type="radio" name="mode" value="all"%s> %s</label>
	 <label><input type="radio" name="mode" value="these"%s> %s</label></p>
	 <input type="hidden" name="was_mode" value="%s">
	 <div class="theseonly"><textarea id="hacams" name="list" rows="4" maxlength="4000" placeholder="camera.front_door=Front door">%s</textarea></div>
	 <input type="hidden" name="was_list" value="%s">
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		checkedIf(mode == "none"), tr("web_cameras_mode_none"), checkedIf(mode == "all"), tr("web_cameras_mode_all"),
		checkedIf(mode == "these"), tr("web_cameras_mode_these"), mode,
		html.EscapeString(text), html.EscapeString(text), tr("web_cameras_ha_note"), tr("web_save"))
	sectionClose(w)
}

// haCamerasSummary is the line on the shut card: None, All and how many that is now, or the cameras
// listed by name.
func haCamerasSummary(mode string, list []config.Camera) []string {
	switch mode {
	case "none":
		return []string{tr("web_cameras_none")}
	case "all":
		if len(list) == 0 {
			return []string{tr("web_cameras_all")}
		}
		return []string{tr("web_cameras_all"), trf(plural(len(list), "web_cameras_d_camera_now", "web_cameras_d_cameras_now"), len(list))}
	}
	var names []string
	for _, c := range list {
		name := c.Name
		if name == "" {
			name = c.Entity
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return []string{tr("web_cameras_none_picked")}
	}
	return []string{strings.Join(names, ", ")}
}

// isHACamera is whether a camera on the list is one of Home Assistant's: not the device's own, a
// Reolink recorder's or go2rtc's.
func isHACamera(entity string) bool {
	if entity == home.LocalCamera || home.IsGo2RTC(entity) {
		return false
	}
	_, _, _, onRecorder := home.ReolinkRTSP(entity)
	return !onRecorder
}

// cameraLines reads the These box: a camera a line (commas work too), as home_cameras reads its list.
func cameraLines(s string) ([]config.Camera, bool) {
	return home.ParseCameras(strings.NewReplacer("\r\n", ",", "\r", ",", "\n", ",").Replace(s))
}

func saveHACameras(r *http.Request) string {
	mode := r.PostFormValue("mode")
	cams, listNone := cameraLines(r.PostFormValue("list"))
	if was, _ := cameraLines(r.PostFormValue("was_list")); mode == r.PostFormValue("was_mode") && (mode != "these" || slices.Equal(cams, was)) {
		return "" // nothing changed
	}
	none := false
	switch mode {
	case "none":
		cams, none = nil, true
	case "all":
		cams = nil
	case "these":
		if listNone || len(cams) == 0 {
			return tr("web_cameras_list_at_least_one")
		}
	default:
		return tr("web_cameras_choose_mode")
	}
	if err := home.SetCameras(cams, none); err != nil {
		return trf("web_cameras_save_failed_s", err.Error())
	}
	slog.Info("setup page: Home Assistant cameras set", "mode", mode, "count", len(cams))
	return ""
}

// reolinkSection is a Reolink NVR, Home Hub or camera read directly (feature/home/reolink.go). The
// password is never shown: it is written, or left alone.
func reolinkSection(w http.ResponseWriter, token string) {
	r := config.Get().Home.Reolink
	sectionOpen(w, "reolink", tr("web_cameras_reolink_title"), reolinkSummary(r)...)
	// Saving logs in to the recorder and lists its cameras before it answers (home.SetReolink).
	fmt.Fprintf(w, `<form method="post" action="/setup/save"%s>`, busy(busyReolink))
	hidden(w, token, "reolink")
	if r.Base != "" {
		var names []string
		for _, c := range r.Cameras {
			names = append(names, html.EscapeString(c.Name))
		}
		fmt.Fprintf(w, `<p style="margin:0">%s</p>`, trf("web_cameras_reolink_set_up_d_s", len(r.Cameras), strings.Join(names, ", ")))
	}
	host := strings.TrimPrefix(strings.TrimPrefix(r.Base, "https://"), "http://")
	fmt.Fprintf(w, `<label for="rlhost">%s</label>
	 <input id="rlhost" name="host" value="%s" placeholder="192.168.1.30" autocomplete="off">
	 <label for="rluser">%s</label>
	 <input id="rluser" name="user" value="%s" placeholder="admin" autocomplete="off">
	 %s
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`,
		tr("web_cameras_reolink_address"), html.EscapeString(host), tr("web_cameras_user"), html.EscapeString(r.User),
		secretField("rlpass", tr("web_cameras_password"), "pass", r.Pass != "", "nopass"), tr("web_cameras_reolink_note"), tr("web_save"))
	sectionClose(w)
}

// reolinkSummary is the line on the shut card: how many cameras the recorder has, and whether the
// password is missing. The password is never said.
func reolinkSummary(r config.Reolink) []string {
	if r.Base == "" {
		return []string{tr("web_cameras_not_set_up")}
	}
	out := []string{trf(plural(len(r.Cameras), "web_cameras_d_camera", "web_cameras_d_cameras"), len(r.Cameras))}
	if r.Pass == "" {
		out = append(out, tr("web_cameras_no_password"))
	}
	return out
}

func saveReolink(r *http.Request) string {
	host := strings.TrimSpace(r.PostFormValue("host"))
	user := strings.TrimSpace(r.PostFormValue("user"))
	if strings.ContainsAny(host+user+r.PostFormValue("pass"), "\r\n") {
		return tr("web_cameras_one_line_each")
	}
	if host != "" && user == "" {
		user = "admin"
	}
	if r.PostFormValue("nopass") == "yes" {
		return removeReolinkPassword()
	}
	n, err := home.SetReolink(host, user, r.PostFormValue("pass"))
	if err != nil {
		return trf("web_cameras_set_up_failed_s", err.Error())
	}
	doorbell.Get().Poke() // its address and login are the recorder's
	slog.Info("setup page: Reolink cameras set", "cameras", n)
	return ""
}

// removeReolinkPassword takes the recorder's saved password away and leaves the rest as it is saved:
// the address, the user and the cameras found. Nothing else on the form is taken with it, since a new
// address or user is only kept once the recorder has answered to it, and it will not answer to no
// password. The box wins over a password typed beside it, as it does for the other secrets.
func removeReolinkPassword() string {
	cur := config.Get().Home.Reolink
	if cur.Pass == "" {
		return ""
	}
	cur.Pass = ""
	if err := config.Set().Home().Reolink(cur); err != nil {
		return trf("web_cameras_remove_password_failed_s", err.Error())
	}
	home.Get().Changed.Emit(struct{}{})
	doorbell.Get().Poke()
	slog.Info("setup page: the Reolink password was removed")
	return ""
}
