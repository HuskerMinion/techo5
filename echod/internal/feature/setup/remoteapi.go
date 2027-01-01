package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/remote"
)

// The remote API's key, on the Privacy tab. The API is turned on and off on the device's screen or in
// Home Assistant, as the other doors are; the key is made here, behind the press on the device, and shown
// once.

func init() { routes["/setup/remote-key"] = (*Feature).remoteKey }

// remoteSection says whether the API is on and offers a key.
func remoteSection(w http.ResponseWriter, token string) {
	state := tr("web_remoteapi_state_off")
	if config.Get().Remote.On {
		state = "<strong>" + tr("web_remoteapi_state_on") + "</strong>"
	}
	key := tr("web_remoteapi_no_key")
	button, class := tr("web_remoteapi_make_key"), ""
	if remote.HasKey() {
		key = tr("web_remoteapi_key_made")
		button, class = tr("web_remoteapi_make_new_key"), ` class="danger"` // it ends the key every script here holds
	}
	sectionOpen(w, "remote", tr("web_remoteapi_title"), remoteSummary(config.Get().Remote.On, remote.HasKey())...)
	fmt.Fprintf(w, `<p style="margin:0">%s %s</p>
	 <p class="note">%s</p>
	 <form method="post" action="/setup/remote-key"><input type="hidden" name="token" value="%s">
	  <div class="btns"><button type="submit"%s>%s</button></div></form>`,
		trf("web_remoteapi_state_s", state), key, tr("web_remoteapi_note"), html.EscapeString(token), class, button)
	sectionClose(w)
}

// remoteSummary is the line on the shut card: on or off, and whether a key has been made. The key is
// never kept to say.
func remoteSummary(on, hasKey bool) []string {
	if !on {
		return []string{tr("web_off")}
	}
	if hasKey {
		return []string{tr("web_on"), tr("web_remoteapi_sum_key_made")}
	}
	return []string{tr("web_on"), tr("web_remoteapi_sum_no_key")}
}

// remoteKey makes a key and shows it, once.
func (f *Feature) remoteKey(w http.ResponseWriter, r *http.Request) {
	token, in := f.session(r)
	if !in {
		notLetIn(w)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, tr("web_remoteapi_post_to_make"), http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil || !sameToken(r.PostFormValue("token"), token) {
		http.Error(w, tr("web_remoteapi_not_from_page"), http.StatusForbidden)
		return
	}
	f.used()
	key, err := remote.Get().NewKey()
	if err != nil {
		http.Redirect(w, r, back("remote", "problem", trf("web_remoteapi_key_not_saved_s", err.Error())), http.StatusSeeOther)
		return
	}
	slog.Info("setup page: a remote api key was made")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	head(w)
	fmt.Fprintf(w, `<div class="wrap"><h1>%s</h1><p class="sub">%s</p>
	 <fieldset><legend>%s</legend>
	 <p><code style="font-size:1.1rem;word-break:break-all">%s</code></p>
	 <p class="note">%s</p>
	 <p><a href="/setup?tab=privacy">%s</a></p></fieldset></div>`,
		html.EscapeString(deviceName()), tr("web_remoteapi_key_page_sub"), tr("web_remoteapi_the_key"), html.EscapeString(key),
		tr("web_remoteapi_copy_now"), tr("web_back_to_setup"))
}
