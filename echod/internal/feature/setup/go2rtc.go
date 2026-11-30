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
	"github.com/HuskerMinion/techo5/echod/internal/lib/go2rtc"
)

func init() { saves["go2rtc"] = saveGo2RTC }

// go2rtcSection is a go2rtc server whose streams are cameras (feature/home/go2rtc.go). A password in its
// address is never shown again: the address is shown without it.
func go2rtcSection(w http.ResponseWriter, token string) {
	g := config.Get().Home.Go2RTC
	sectionOpen(w, "go2rtc", tr("web_go2rtc_title"), go2rtcSummary(g)...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "go2rtc")
	shown := ""
	if g.Base != "" {
		var names []string
		for _, c := range g.Cameras {
			names = append(names, html.EscapeString(c.Name))
		}
		fmt.Fprintf(w, `<p style="margin:0">%s</p>`, trf("web_go2rtc_set_up_d_s", len(g.Cameras), strings.Join(names, ", ")))
		if u, err := url.Parse(g.Base); err == nil {
			u.User = nil
			shown = u.String()
		}
	}
	for i, c := range g.Cameras {
		stream := strings.TrimPrefix(c.Entity, "go2rtc:")
		fmt.Fprintf(w, `<label for="g2n%d">%s</label>
		 <input id="g2n%d" name="name" value="%s" placeholder="%s" maxlength="60" autocomplete="off">
		 <input type="hidden" name="stream" value="%s">`, i, trf("web_go2rtc_name_for_s", html.EscapeString(stream)), i,
			html.EscapeString(c.Name), html.EscapeString(stream), html.EscapeString(c.Entity))
	}
	fmt.Fprintf(w, `<label for="g2r">%s</label>
	 <input id="g2r" name="address" value="%s" placeholder="192.168.x.y:1984" autocomplete="off">
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_go2rtc_address"), html.EscapeString(shown), tr("web_go2rtc_note"), tr("web_save"))
	sectionClose(w)
}

// go2rtcSummary is the line on the shut card: how many streams the server has. Its address, which may
// hold a login, is never said.
func go2rtcSummary(g config.Go2RTC) []string {
	if g.Base == "" {
		return []string{tr("web_go2rtc_not_set_up")}
	}
	return []string{trf(plural(len(g.Cameras), "web_go2rtc_d_stream", "web_go2rtc_d_streams"), len(g.Cameras))}
}

func saveGo2RTC(r *http.Request) string {
	address := strings.TrimSpace(r.PostFormValue("address"))
	if strings.ContainsAny(address, "\r\n") {
		return tr("web_go2rtc_address_one_line")
	}
	// The names first: reading the streams again keeps the names they have.
	named := false
	if streams, names := r.PostForm["stream"], r.PostForm["name"]; len(streams) > 0 {
		if len(streams) != len(names) {
			return tr("web_go2rtc_names_missing")
		}
		given := map[string]string{}
		changed := false
		for _, c := range config.Get().Home.Go2RTC.Cameras {
			for i, e := range streams {
				if e != c.Entity {
					continue
				}
				n := strings.TrimSpace(names[i])
				if strings.ContainsAny(n, "\r\n") {
					return tr("web_go2rtc_name_one_line")
				}
				if n == "" {
					n = strings.TrimPrefix(e, "go2rtc:")
				}
				given[e] = n
				changed = changed || n != c.Name
			}
		}
		if changed {
			if err := home.SetGo2RTCNames(given); err != nil {
				return trf("web_go2rtc_names_failed_s", err.Error())
			}
			slog.Info("setup page: go2rtc stream names set")
			named = true
		}
	}
	// The address shown has no password: saved back unchanged, the one kept is kept. Only for the same
	// server by the same way in: a different scheme (https to http, say) or host:port gets no login, so
	// the password is never sent somewhere it was not given for, or in the clear where it was not.
	if kept := config.Get().Home.Go2RTC.Base; address != "" && kept != "" {
		u, err1 := go2rtc.Base(kept)
		v, err2 := go2rtc.Base(address)
		if err1 == nil && err2 == nil && u.User != nil && v.User == nil && v.Scheme == u.Scheme && v.Host == u.Host {
			v.User = u.User
			address = v.String()
		}
	}
	n, err := home.SetGo2RTC(address)
	if err != nil {
		if named {
			return trf("web_go2rtc_names_saved_read_failed_s", err.Error())
		}
		return trf("web_go2rtc_read_failed_s", err.Error())
	}
	slog.Info("setup page: go2rtc cameras set", "cameras", n)
	return ""
}
