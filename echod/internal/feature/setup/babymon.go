package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/babymon"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

func init() {
	saves["babylink"] = saveBabyLink
	saves["babylight"] = saveBabyLight
}

// babySection is the baby monitor (feature/babymon), on the Privacy tab of a device with
// microphones: whether it is on, the link to listen with, and a new link. The switch itself is on the
// device's screen and in Home Assistant, not here: this page never turns a microphone on.
func babySection(w http.ResponseWriter, token string) {
	if !layout.HasMicrophone() {
		return
	}
	s := config.Get().Security
	on := s.Baby && s.BabyKey != ""
	listening := 0
	if on {
		listening = babymon.Get().Count()
	}
	light := babymon.LightName(s.BabyLight)
	if light == babymon.LightNames()[0] {
		light = "" // as it comes: not worth the room on the card's line
	}
	sectionOpen(w, "baby", tr("web_babymon_title"), babySummary(on, listening, light)...)
	if !on {
		fmt.Fprintf(w, `<p style="margin:0">%s</p>`, tr("web_babymon_off_note"))
	} else {
		n := listening
		fmt.Fprintf(w, `<p style="margin:0">%s</p>
		 <p>%s</p>
		 <p><a id="babylink" href="/baby?k=%s" style="word-break:break-all">/baby?k=%s</a></p>
		 <script>var a=document.getElementById('babylink');a.textContent=location.origin+a.getAttribute('href');</script>
		 <form method="post" action="/setup/save">`, trf("web_babymon_on_d_d", n, babymon.Max), tr("web_babymon_open_link"),
			html.EscapeString(s.BabyKey), html.EscapeString(s.BabyKey))
		hidden(w, token, "babylink")
		fmt.Fprintf(w, `<p><button type="submit" class="danger">%s</button></p></form>`, tr("web_babymon_new_link"))
	}
	fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_babymon_note"))
	babyLightForm(w, token, s.BabyLight)
	sectionClose(w)
}

// babySummary is the line on the shut card: Off, or On with how many are listening now and the light
// it shows them by when that is not the light as it comes. The link, whose key is as good as a
// password, is never on it.
func babySummary(on bool, listening int, light string) []string {
	if !on {
		return []string{tr("web_off")}
	}
	out := []string{tr("web_on"), trf("web_babymon_d_listening", listening)}
	if light != "" {
		out = append(out, trf("web_babymon_light_s", light))
	}
	return out
}

// babyLightForm is the Baby monitor light choice, with what Dimmest and Off give up.
func babyLightForm(w http.ResponseWriter, token, now string) {
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "babylight")
	fmt.Fprintf(w, `<label for="babylight">%s</label><select id="babylight" name="babylight">`, tr("web_babymon_light"))
	for _, name := range babymon.LightNames() {
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(name), selected(name == babymon.LightName(now)), html.EscapeString(opt(name)))
	}
	fmt.Fprintf(w, `</select>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_babymon_light_warning"), tr("web_save"))
}

func saveBabyLight(r *http.Request) string {
	if err := babymon.Get().SetLight(r.PostFormValue("babylight")); err != nil {
		return err.Error()
	}
	slog.Info("setup page: baby monitor light", "value", babymon.LightName(config.Get().Security.BabyLight))
	return ""
}

func saveBabyLink(r *http.Request) string {
	if !config.Get().Security.Baby {
		return tr("web_babymon_is_off")
	}
	if err := security.Get().ReplaceBabyKey(); err != nil {
		return err.Error()
	}
	slog.Info("setup page: baby monitor link replaced")
	return ""
}
