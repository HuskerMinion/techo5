package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/talkback"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
)

// talkBackSection is where each camera is talked to (feature/talkback): an RTSP address per camera on
// the list, and the login they share. A camera on the Reolink recorder above needs nothing here. The
// password is never shown: it is written, or left alone.
func talkBackSection(w http.ResponseWriter, token string) {
	if !talkback.Available() {
		return
	}
	c := config.Get()
	sectionOpen(w, "talkback", tr("web_talkback_title"), talkBackSummary(c)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "talkback")
	state := tr("web_talkback_note_off")
	if c.Security.TalkBack {
		state = tr("web_talkback_note_on")
	}
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, state)

	var found []string
	for _, cam := range c.Home.Reolink.Cameras {
		found = append(found, html.EscapeString(cam.Name))
	}
	if len(found) > 0 {
		fmt.Fprintf(w, `<p class="note">%s</p>`, trf("web_talkback_from_recorder_s", strings.Join(found, ", ")))
	}

	fmt.Fprintf(w, `<label for="tbuser">%s</label>
	 <input id="tbuser" name="user" value="%s" placeholder="admin" autocomplete="off">
	 %s`,
		tr("web_talkback_user"), html.EscapeString(c.TalkBack.User),
		secretField("tbpass", tr("web_talkback_password"), "pass", c.TalkBack.Pass != "", "nopass"))

	cams := talkBackCameras()
	for i, cam := range cams {
		fmt.Fprintf(w, `<label for="tbaddr%d">%s</label>
		 <input type="hidden" name="entity" value="%s">
		 <input id="tbaddr%d" name="addr" value="%s" placeholder="rtsp://192.168.1.40:554/h264Preview_01_main" autocomplete="off">`,
			i, html.EscapeString(cam.Name), html.EscapeString(cam.Entity), i, html.EscapeString(c.TalkBack.Cameras[cam.Entity]))
		switch {
		case home.IsGo2RTC(cam.Entity):
			// Its picture is go2rtc's own: a field for it would be read by nothing. The empty field keeps
			// the form's fields in step, one of each a camera.
			if video.CanRTSP() {
				fmt.Fprint(w, `<input type="hidden" name="pic" value="">`)
			}
		case video.CanRTSP():
			fmt.Fprintf(w, `<label for="tbpic%d">%s</label>
			 <input id="tbpic%d" name="pic" value="%s" placeholder="rtsp://192.168.1.40:554/h264Preview_01_sub" autocomplete="off">`,
				i, trf("web_talkback_s_picture", html.EscapeString(cam.Name)), i, html.EscapeString(c.TalkBack.Pictures[cam.Entity]))
		}
	}
	if len(cams) == 0 {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_talkback_no_cameras"))
	}
	fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_talkback_address_note"))
	if video.CanRTSP() {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_talkback_picture_note"))
	}
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
}

// talkBackCameras are the cameras on the list that are given an address here: not the device's own, and
// not the Reolink recorder's, which have theirs.
func talkBackCameras() []config.Camera {
	var out []config.Camera
	for _, cam := range home.Get().Cameras() {
		if cam.Entity == home.LocalCamera {
			continue
		}
		if _, _, _, ok := home.ReolinkRTSP(cam.Entity); ok {
			continue
		}
		out = append(out, cam)
	}
	return out
}

func saveTalkBack(r *http.Request) string {
	user := strings.TrimSpace(r.PostFormValue("user"))
	pass := r.PostFormValue("pass")
	if len(user) > 128 || len(pass) > 128 {
		return tr("web_talkback_login_too_long")
	}
	control := func(c rune) bool { return c < 0x20 || c == 0x7f }
	if strings.ContainsFunc(user+pass, control) || strings.ContainsAny(user, `"\`) {
		return tr("web_talkback_login_one_line")
	}
	known := map[string]bool{}
	for _, cam := range talkBackCameras() {
		known[cam.Entity] = true
	}
	ents, addrs, pics := r.PostForm["entity"], r.PostForm["addr"], r.PostForm["pic"]
	if len(ents) != len(addrs) || (len(pics) != 0 && len(pics) != len(ents)) {
		return tr("web_talkback_form_incomplete")
	}
	kept, pictures := map[string]string{}, map[string]string{}
	for e, a := range config.Get().TalkBack.Pictures {
		if _, _, _, onRecorder := home.ReolinkRTSP(e); !known[e] && !onRecorder {
			pictures[e] = a
		}
	}
	// A camera no longer on the list keeps its address, for when it comes back; one now on the Reolink
	// recorder has the recorder's.
	for e, a := range config.Get().TalkBack.Cameras {
		if _, _, _, onRecorder := home.ReolinkRTSP(e); !known[e] && !onRecorder {
			kept[e] = a
		}
	}
	for i, e := range ents {
		if !known[e] {
			if strings.TrimSpace(addrs[i]) != "" || (len(pics) != 0 && strings.TrimSpace(pics[i]) != "") {
				// Home Assistant's list is not to hand (it is offline, or the camera has left it):
				// saying so beats dropping the address that was typed.
				return tr("web_talkback_list_unavailable")
			}
			continue
		}
		if len(pics) != 0 {
			p := strings.TrimSpace(pics[i])
			if why := rtspAddress(p); why != "" {
				return why
			}
			if p != "" {
				pictures[e] = p
			}
		}
		a := strings.TrimSpace(addrs[i])
		if why := rtspAddress(a); why != "" {
			return why
		}
		if a != "" {
			kept[e] = a
		}
	}
	// Left empty, the saved password stays; the box takes it away, and wins over one typed beside it.
	var p *string
	switch {
	case r.PostFormValue("nopass") == "yes":
		none := ""
		p = &none
	case pass != "":
		p = &pass
	}
	save := func() error { return config.Set().TalkBack().Save(user, p, kept) }
	if len(pics) != 0 {
		save = func() error { return config.Set().TalkBack().SaveWithPictures(user, p, kept, pictures) }
	}
	if err := save(); err != nil {
		return trf("web_talkback_save_failed_s", err.Error())
	}
	slog.Info("setup page: talk back set", "cameras", len(kept), "password", p != nil)
	return ""
}

// rtspAddress says what is wrong with a camera's address as typed: nothing for one that will do, or for
// none at all.
func rtspAddress(a string) string {
	if a == "" {
		return ""
	}
	u, err := url.Parse(a)
	if err != nil || u.Scheme != "rtsp" || u.Hostname() == "" || len(a) > 512 || strings.ContainsAny(a, "\r\n ") {
		return tr("web_talkback_address_like")
	}
	if u.User != nil {
		return tr("web_talkback_login_not_in_address")
	}
	return ""
}

// talkBackSummary is the line on the shut card: the switch, and whether a login is kept for the cameras
// that need one. The password is never said.
func talkBackSummary(c config.Config) []string {
	if !c.Security.TalkBack {
		return []string{tr("web_off")}
	}
	if c.TalkBack.Pass == "" {
		return []string{tr("web_on")}
	}
	return []string{tr("web_on"), tr("web_talkback_login_set")}
}
