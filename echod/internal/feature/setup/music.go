package setup

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"rsc.io/qr"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/sendspin"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	"github.com/HuskerMinion/techo5/echod/internal/lib/musicassistant"
)

// musicSection is the Music Assistant server the voice assistant asks for songs, artists, albums and
// playlists (config.MusicAssistant). The token is never shown: it is written, or left alone.
func musicSection(ctx context.Context, w http.ResponseWriter, token string) {
	m := config.Get().MusicAssistant
	var addrs []string
	for _, ip := range metrics.Addresses() {
		addrs = append(addrs, ip.String())
	}
	sectionOpen(w, "music", "Music Assistant", musicSummary(m, sendspin.Get().Delay())...)
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "music")
	var a musicAnswer
	if m.Set() {
		// Asked through a lookup (lookup.go), so a Music Assistant that is slow or down does not hold
		// the tab up on every draw.
		got, ok := musicLookup.get(waitFor(ctx, w), lookupKey(m.URL, m.Token), func(ctx context.Context) musicAnswer { return askMusic(ctx, m) })
		if a = got; !ok {
			a = musicAnswer{status: tr("web_music_still_asking"), perr: errors.New(tr("web_music_not_answered_yet"))}
		}
		fmt.Fprintf(w, `<p style="margin-top:0"><b>%s</b> %s</p>`, tr("web_music_now"), html.EscapeString(a.status))
	}
	fmt.Fprintf(w, `<p class="note" style="margin-top:0">%s</p>
	 <label for="maurl">%s</label>
	 <input id="maurl" name="url" type="url" inputmode="url" value="%s" placeholder="http://192.168.1.20:8095" autocomplete="off">
	 %s`,
		trf("web_music_intro_s", html.EscapeString(strings.Join(addrs, ", "))), tr("web_music_address"), html.EscapeString(m.URL),
		secretField("matoken", tr("web_music_token"), "matoken", m.Token != "", "notoken"))
	if m.Set() {
		sourceField(w, m, a.providers, a.perr)
	}
	fmt.Fprintf(w, `<label for="sdelay">%s</label>
	 <input id="sdelay" name="sendspin_delay" type="number" inputmode="numeric" min="0" max="%d" step="1" value="%d">
	 <p class="note">%s</p>`,
		trf("web_music_delay_d", config.MaxSendspinDelayMs), config.MaxSendspinDelayMs, sendspin.Get().Delay(), tr("web_music_delay_note"))
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	pairingToken(w, sendspin.PairingToken())
	sectionClose(w)
}

// pairingToken is the Sendspin pairing token, which pairs Music Assistant with this device: the two then
// know each other, and no one else on the network can pass for either. It is a credential, so it is
// folded away until asked for.
func pairingToken(w http.ResponseWriter, tok string) {
	if tok == "" {
		return
	}
	fmt.Fprintf(w, `<details><summary>%s</summary><div class="body">
	 <p class="note">%s</p>
	 <p><code id="sstok" style="overflow-wrap:anywhere;word-break:break-all">%s</code></p>
	 <p><button type="button" class="quiet" onclick="ssCopy(this)">%s</button></p>
	 <script>
	 // The page is plain HTTP, where a browser may refuse the clipboard: then the token is selected to copy.
	 function ssCopy(b){const k=document.getElementById('sstok');
	  const pick=()=>{const r=document.createRange();r.selectNodeContents(k);const s=getSelection();s.removeAllRanges();s.addRange(r);b.textContent=%s};
	  if(navigator.clipboard&&window.isSecureContext){navigator.clipboard.writeText(k.textContent).then(()=>{b.textContent=%s},pick)}else{pick()}}
	 </script>`, tr("web_music_pair_title"), tr("web_music_pair_note"), html.EscapeString(tok), tr("web_music_copy_token"),
		trJS("web_music_selected_copy_it"), trJS("web_music_copied"))
	if c, err := qr.Encode(tok, qr.M); err == nil {
		c.Scale = 5
		fmt.Fprintf(w, `<p><img alt="%s" width="%d" height="%d" src="data:image/png;base64,%s"></p>`,
			trAttr("web_music_token_qr"), (c.Size+8)*5, (c.Size+8)*5, base64.StdEncoding.EncodeToString(c.PNG()))
	}
	fmt.Fprint(w, `</div></details>`)
}

// musicSummary is the line on the shut card: whether a Music Assistant is set, and the playback delay
// when there is one. What Music Assistant says of itself is asked later, and not waited for here; the
// token is never said.
func musicSummary(m config.MusicAssistant, delayMs int) []string {
	var out []string
	switch {
	case m.URL == "":
		return []string{tr("web_music_sum_not_set_up")}
	case m.Token == "":
		out = append(out, tr("web_music_sum_no_token"))
	default:
		out = append(out, tr("web_music_sum_set_up"))
	}
	if delayMs > 0 {
		out = append(out, trf("web_music_sum_delay_d", delayMs))
	}
	return out
}

// musicAnswer is what Music Assistant said: how it sees this device (musicStatus), and the services it
// has, or why it would not list them.
type musicAnswer struct {
	status    string
	providers []musicassistant.Provider
	perr      error
}

// musicLookup keeps Music Assistant's answer: two questions of up to 4 seconds each.
var musicLookup = &lookup[musicAnswer]{ask: 8 * time.Second}

// askMusic asks Music Assistant both: the services only when it answered at all, since asking one that
// did not would only wait the same time again.
func askMusic(ctx context.Context, m config.MusicAssistant) musicAnswer {
	status, answered := musicStatus(ctx, m)
	a := musicAnswer{status: status, perr: errors.New(tr("web_music_did_not_answer"))}
	if answered {
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		a.providers, a.perr = musicassistant.Client{URL: m.URL, Token: m.Token}.MusicProviders(ctx)
	}
	return a
}

// sourceField is the Music source choice: the services Music Assistant has (askMusic). One it will not
// list is said so, and the saved choice is kept.
func sourceField(w http.ResponseWriter, m config.MusicAssistant, providers []musicassistant.Provider, err error) {
	fmt.Fprintf(w, `<label for="masource">%s</label><select id="masource" name="source">`, tr("web_music_source"))
	option := func(value, label string) {
		sel := ""
		if value == m.Source {
			sel = " selected"
		}
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(value), sel, html.EscapeString(label))
	}
	option("", tr("web_music_source_any"))
	listed := m.Source == ""
	for _, p := range providers {
		option(p.InstanceID, p.Name)
		listed = listed || p.InstanceID == m.Source
	}
	if !listed {
		option(m.Source, trf("web_music_source_saved_s", m.Source))
	}
	fmt.Fprint(w, `</select>`)
	note := tr("web_music_source_note")
	if err != nil {
		note = trf("web_music_source_unlisted_s_s", err.Error(), note)
	}
	fmt.Fprintf(w, `<p class="note">%s</p>`, html.EscapeString(note))
}

// sourceOK is whether a Music source is one that could be a Music Assistant instance id or domain.
func sourceOK(v string) bool {
	if len(v) > 64 {
		return false
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func saveMusic(r *http.Request) string {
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
	// The source is checked before anything is saved, so a refused form saves none of it.
	src, hasSource := "", false
	if _, shown := r.PostForm["source"]; shown { // only a form that showed the choice carries it
		src, hasSource = strings.TrimSpace(r.PostFormValue("source")), true
		if !sourceOK(src) {
			return tr("web_music_not_a_service")
		}
	}
	delay, hasDelay := 0, false
	if v := strings.TrimSpace(r.PostFormValue("sendspin_delay")); v != "" { // only the page's own form carries it
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > config.MaxSendspinDelayMs {
			return trf("web_music_bad_delay_d", config.MaxSendspinDelayMs)
		}
		delay, hasDelay = n, true
	}
	var tok *string
	// Not "token": that is the page's own, which every form carries (hidden).
	switch t := strings.TrimSpace(r.PostFormValue("matoken")); {
	case r.PostFormValue("notoken") == "yes":
		empty := ""
		tok = &empty
	case t != "":
		if strings.ContainsFunc(t, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) {
			return tr("web_music_token_one_word")
		}
		tok = &t
	}
	if err := config.Set().MusicAssistant().Server(addr, tok); err != nil {
		return trf("web_music_could_not_save_s", err.Error())
	}
	if hasDelay && delay != sendspin.Get().Delay() {
		sendspin.Get().SetDelay(delay)
	}
	if hasSource {
		if err := config.Set().MusicAssistant().SetSource(src); err != nil {
			return trf("web_music_could_not_save_source_s", err.Error())
		}
	}
	musicLookup.forget() // the next draw asks the server as it is now saved
	slog.Info("setup page: music assistant set", "url", addr, "token", tok != nil, "source", config.Get().MusicAssistant.Source)
	return ""
}

// musicStatus is how the music library sees this device right now: whether it answers, and whether
// this device is connected to it as a player, which is what everything it plays here needs. answered
// is whether the server was reached at all.
func musicStatus(ctx context.Context, m config.MusicAssistant) (status string, answered bool) {
	player, err := media.LibraryPlayerIDs()
	if err != nil {
		return tr("web_music_no_player_id"), true // the server was not asked
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	st, err := musicassistant.Client{URL: m.URL, Token: m.Token}.Player(ctx, player...)
	switch {
	case err != nil && strings.Contains(err.Error(), "refused the token"):
		return tr("web_music_token_refused"), true
	case err != nil && strings.Contains(err.Error(), "did not answer"):
		return trf("web_music_not_reachable_s", err.Error()), false
	case err != nil:
		return err.Error(), true
	case !st.Available:
		return tr("web_music_not_a_player"), true
	case st.State == "playing":
		return tr("web_music_playing"), true
	}
	return tr("web_music_connected"), true
}
