package setup

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/lavalink"
)

func init() { saves["lavalink"] = saveLavalink }

// lavalinkLookup keeps the server's answer, so that one that is slow or down does not hold the tab up.
var lavalinkLookup = &lookup[string]{ask: 8 * time.Second}

// lavalinkSection is the Lavalink server the voice assistant plays songs through (config.Lavalink).
// The password is never shown: it is written, or left alone.
func lavalinkSection(ctx context.Context, w http.ResponseWriter, token string) {
	l := config.Get().Lavalink
	summary := tr("web_music_sum_not_set_up")
	if l.Set() {
		summary = tr("web_music_sum_set_up")
	}
	sectionOpen(w, "lavalink", "Lavalink", summary)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "lavalink")
	if l.Set() {
		status, ok := lavalinkLookup.get(waitFor(ctx, w), lookupKey(l.URL, l.Password), func(ctx context.Context) string {
			if err := (lavalink.Client{URL: l.URL, Password: l.Password}).Check(ctx); err != nil {
				return trf("web_lavalink_failed_s", err.Error())
			}
			return tr("web_lavalink_ok")
		})
		if !ok {
			status = tr("web_music_still_asking")
		}
		fmt.Fprintf(w, `<p style="margin-top:0"><b>%s</b> %s</p>`, tr("web_music_now"), html.EscapeString(status))
	}
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>
	 <label for="llurl">%s</label>
	 <input id="llurl" name="url" type="url" inputmode="url" value="%s" placeholder="http://192.168.1.20:2333" autocomplete="off">
	 %s`,
		tr("web_lavalink_intro"), tr("web_music_address"), html.EscapeString(l.URL),
		secretField("llpass", tr("web_cameras_password"), "llpass", l.Password != "", "nopass"))
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	sectionClose(w)
}

// saveLavalink keeps the form, refusing what could not work.
func saveLavalink(r *http.Request) string {
	addr := strings.TrimRight(strings.TrimSpace(r.PostFormValue("url")), "/")
	if addr != "" {
		u, err := url.Parse(addr)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return tr("web_music_bad_address")
		}
		if u.User != nil {
			return tr("web_music_address_has_user")
		}
	}
	var password *string
	switch p := r.PostFormValue("llpass"); {
	case r.PostFormValue("nopass") == "yes", addr != config.Get().Lavalink.URL && p == "":
		// Also for another server: the password was for the one before, and is not sent on.
		empty := ""
		password = &empty
	case p != "":
		if strings.ContainsFunc(p, unicode.IsControl) {
			return tr("web_music_token_one_word")
		}
		password = &p
	}
	if err := config.Set().Lavalink().Server(addr, password); err != nil {
		return trf("web_music_could_not_save_s", err.Error())
	}
	return ""
}
