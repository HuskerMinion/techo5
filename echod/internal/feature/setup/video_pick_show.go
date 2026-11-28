//go:build !dot && !spot

package setup

import (
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// vaFields is the Video Assistant part of the video card: a search that finds several videos can be
// chosen on this screen, and these three settings are what the device needs to ask its server and to
// be known there (feature/vapick, docs/video-search-pick-plan.md). The device stays dumb about the
// library: address, token, and which player it is there are all it keeps.
func vaFields(w http.ResponseWriter) {
	c := config.Get().VideoPick
	fmt.Fprint(w, `<p class="note" style="margin-top:18px"><strong>`+tr("ui_video_assistant")+`</strong></p>
	 <p class="note">`+tr("web_video_va_note")+`</p>
	 <p><label><input type="checkbox" name="va_on" value="yes" style="width:auto"`+checked(c.On)+`>
	  `+tr("web_video_va_on")+`</label></p>
	 <label for="va_url">`+tr("web_video_va_url")+`</label>
	 <input id="va_url" name="va_url" type="url" inputmode="url" value="`+html.EscapeString(c.URL)+`"
	  placeholder="http://va.local:8099" autocomplete="off">`)
	fmt.Fprint(w, secretField("vatoken", tr("web_video_va_token"), "va_token", c.Token != "", "va_notoken"))
	fmt.Fprint(w, `<label for="va_player">`+tr("web_video_va_player")+`</label>
	 <input id="va_player" name="va_player" type="number" min="1" step="1" style="width:7em"
	  value="`+strconv.Itoa(c.PlayerID)+`">
	 <p class="note">`+tr("web_video_va_player_note")+`</p>`)
}

// saveVideoPick takes the three settings as they were saved. The address is kept as typed, spaces and
// all: the feature trims it when it uses it, so a half-typed address stays visible rather than going
// quietly blank. The token follows the page's one way for secrets: an empty field keeps the saved
// one, the tick takes it away, and what is saved is never written back into the page.
func saveVideoPick(r *http.Request) string {
	on := r.PostFormValue("va_on") == "yes"
	url := strings.TrimSpace(r.PostFormValue("va_url"))
	token := strings.TrimSpace(r.PostFormValue("va_token"))
	saved := config.Get().VideoPick.Token
	if token == "" && r.PostFormValue("va_notoken") == "yes" {
		saved = ""
	}
	if token == "" {
		token = saved
	}
	player, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("va_player")))
	if err != nil || player < 0 {
		player = 0
	}
	if on && (url == "" || token == "" || player <= 0) {
		return "the Video Assistant needs its address, its token and its player number"
	}
	if err := config.Set().VideoPick().Set(on, url, token, player); err != nil {
		return "could not save the Video Assistant settings"
	}
	return ""
}
