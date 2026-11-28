//go:build !dot

package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
)

// videoSection is the video player on the Screen tab: the two switches, and the addresses
// DLNA videos were allowed from, which can be forgotten.
func videoSection(w http.ResponseWriter, token string) {
	c := config.Get().Video
	checked := func(on bool) string {
		if on {
			return " checked"
		}
		return ""
	}
	sectionOpen(w, "video", tr("web_video_title"), videoSummary(c, video.Installed())...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "video")
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>`, tr("web_video_note"))
	if !video.Installed() {
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_video_no_player_note"))
	}
	fmt.Fprintf(w, `
	 <p><label><input type="checkbox" name="on" value="yes" style="width:auto"%s> %s</label></p>
	 <p><label><input type="checkbox" name="dlna" value="yes" style="width:auto"%s> %s</label></p>
	 <p class="note">%s</p>`, checked(c.On), tr("web_video_play_videos"), checked(c.DLNA), tr("web_video_dlna"), tr("web_video_dlna_note"))
	now := time.Now()
	var live []config.AllowedAddr
	for _, a := range c.Allowed {
		if c.IsAllowed(a.Addr, now) {
			live = append(live, a)
		}
	}
	if n := len(live); n > 0 {
		fmt.Fprintf(w, `<p class="note">%s</p><ul class="note">`, tr("web_video_allowed"))
		for i := len(live) - 1; i >= 0; i-- { // the most recent first
			fmt.Fprintf(w, `<li>%s</li>`, trf("web_video_s_last_used_s", html.EscapeString(live[i].Addr), live[i].Used.Local().Format("Jan 2, 2006")))
		}
		fmt.Fprintf(w, `</ul><p><label><input type="checkbox" name="forget" value="yes" style="width:auto"> %s</label></p>`,
			trf(plural(n, "web_video_forget_d_address", "web_video_forget_d_addresses"), n))
	}
	vaFields(w)
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
}

// videoSummary is the line on the shut card: whether videos play, and from DLNA too; or that this
// device's software has no player yet.
func videoSummary(c config.Video, installed bool) []string {
	switch {
	case !installed:
		return []string{tr("web_video_no_player_yet")}
	case !c.On:
		return []string{tr("web_off")}
	case c.DLNA:
		return []string{tr("web_on"), tr("web_video_dlna_on")}
	}
	if config.Get().VideoPick.On {
		return []string{tr("web_on"), tr("web_video_va_pick_on")}
	}
	return []string{tr("web_on")}
}

func saveVideo(r *http.Request) string {
	if problem := saveVideoPick(r); problem != "" {
		return problem
	}
	on := func(name string) bool { return r.PostFormValue(name) == "yes" }
	if on("on") != config.Get().Video.On {
		video.SetOn(on("on"))
	}
	if on("dlna") != config.Get().Video.DLNA {
		video.SetDLNA(on("dlna"))
	}
	if on("forget") {
		if err := config.Set().Video().ForgetAllowed(); err != nil {
			return tr("web_video_forget_failed")
		}
	}
	c := config.Get().Video
	if c.On != on("on") || c.DLNA != on("dlna") {
		return tr("web_video_save_failed")
	}
	slog.Info("setup page: video set", "on", c.On, "dlna", c.DLNA, "forgot", on("forget"))
	return ""
}
