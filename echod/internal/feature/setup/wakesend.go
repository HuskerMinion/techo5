package setup

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/detect"
)

// Send wake clips to a trainer on the home network (feature/detect, clipsend.go): where, the address,
// the token the receiver asks for, and which kinds of clip. The token is a secret: this page only ever
// says one is kept. Clips are only ever sent to an address on the home network; the address is checked
// here and again before each send.

// wakeSendAsk is the most saving an address, or testing it, waits for the trainer's name to be found.
const wakeSendAsk = 15 * time.Second

// What the page asks of the sender; a test replaces them, since there is no recorder to run.
var (
	setWakeSend = func(ctx context.Context, w config.WakeSend) error { return detect.Get().SetSend(ctx, w) }
	pingTrainer = func(ctx context.Context, w config.WakeSend) (string, error) {
		return detect.Get().Sender().Ping(ctx, w)
	}
	wakeClipsKept   = func() bool { return detect.Get().KeepOn() }
	setKeepClips    = func(on bool) error { return detect.Get().SetKeepClips(on) }
	wakeClipsUnsent = func() (int, string) { return detect.Get().Sender().Unsent() }
	wakeCertSeen    = func() string { return detect.Get().Sender().Untrusted() }
	trustCert       = func(ctx context.Context, fp string) error { return detect.Get().Trust(ctx, fp) }
)

func init() {
	saves["wakeclips"] = saveWakeSend
	saves["wakeclips-test"] = testWakeSend
	saves["wakeclips-trust"] = trustWakeCert
	saves["wakeclips-keep"] = saveKeepWake
}

// wakeClipsSummary is the line on the shut card: whether clips are kept, and where they go; Off when
// neither. The token is never said.
func wakeClipsSummary(keeping bool, cur config.WakeSend) []string {
	// Nothing is sent without clips kept, so a trainer set while keeping is off is still Off.
	if !keeping {
		return []string{tr("web_off")}
	}
	out := []string{tr("web_wakesend_keeping_clips")}
	if cur.On() {
		out = append(out, trf("web_wakesend_sent_to_s", sendLabel(cur.Target)))
	} else {
		out = append(out, tr("web_wakesend_not_sent"))
	}
	return out
}

// sendLabel is what a target is called on the page: Off and Custom in the page's words, the trainers by
// their own names (config.SendLabel, which is also what Home Assistant's select says).
func sendLabel(t string) string {
	switch t {
	case config.SendOff:
		return tr("web_off")
	case config.SendCustom:
		return tr("web_wakesend_custom")
	}
	return config.SendLabel(t)
}

// wakeSendPlaceholder is what the address field shows before one is typed.
const wakeSendPlaceholder = "http://192.168.1.20:8765"

func wakeClipsSendSection(w http.ResponseWriter, token string) {
	cur := config.Get().Wake.Send
	keeping := wakeClipsKept()
	sectionOpen(w, "wakeclips", tr("web_wakesend_title"), wakeClipsSummary(keeping, cur)...)
	on, off := "", ` selected`
	if keeping {
		on, off = ` selected`, ""
	}
	fmt.Fprintf(w, `<p style="margin:0">%s</p>
	 <form method="post" action="/setup/save">`, tr("web_wakesend_about"))
	hidden(w, token, "wakeclips-keep")
	fmt.Fprintf(w, `<label for="wckeep">%s</label>
	 <select id="wckeep" name="keep"><option value="on"%s>%s</option><option value="off"%s>%s</option></select>
	 <p class="note">%s</p>
	 <p><label><input type="checkbox" name="confirm" value="yes" style="width:auto"> %s</label></p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_wakesend_keep_clips"), on, tr("web_on"), off, tr("web_off"),
		tr("web_wakesend_keep_note"), tr("web_wakesend_confirm_delete"), tr("web_save"))
	fmt.Fprintf(w, `<p style="margin-bottom:0">%s</p>
	 <form method="post" action="/setup/save"`+busy(busyTrainer)+`>`, tr("web_wakesend_nothing_sent_unless"))
	hidden(w, token, "wakeclips")
	fmt.Fprintf(w, `<label for="wcto">%s</label><select id="wcto" name="target">`, tr("web_wakesend_send_to"))
	for _, t := range config.SendTargets {
		sel := ""
		if t == cur.Target {
			sel = " selected"
		}
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, html.EscapeString(t), sel, html.EscapeString(sendLabel(t)))
	}
	keyNote := tr("web_wakesend_token_for")
	if cur.Token != "" {
		keyNote = tr("web_wakesend_token_replace")
	}
	fmt.Fprintf(w, `</select>
	 <label for="wcurl">%s</label>
	 <input id="wcurl" name="url" value="%s" placeholder="%s" autocomplete="off">
	 <p class="note">%s</p>
	 %s
	 <p class="note">%s %s</p>
	 <p style="margin-bottom:.2em">%s</p>`,
		tr("web_wakesend_address"), html.EscapeString(cur.URL), wakeSendPlaceholder, tr("web_wakesend_address_note"),
		secretField("wctoken", tr("web_wakesend_token"), "bearer", cur.Token != "", "forgettoken"), keyNote,
		tr("web_wakesend_token_stays"), tr("web_wakesend_kinds"))
	for _, k := range config.SendKinds {
		on := ""
		if cur.Sends(k) {
			on = " checked"
		}
		fmt.Fprintf(w, `<label style="display:inline-block;margin-right:1em"><input type="checkbox" name="kind" value="%s" style="width:auto"%s> %s</label>`,
			k, on, html.EscapeString(sendKindName(k)))
	}
	fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))

	if cur.On() {
		fmt.Fprint(w, `<form method="post" action="/setup/save"`+busy(busyTrainer)+`>`)
		hidden(w, token, "wakeclips-test")
		fmt.Fprintf(w, `<p><button type="submit" class="quiet">%s</button>
		 <span class="note">%s</span></p></form>`, tr("web_wakesend_test"), tr("web_wakesend_test_note"))
		if fp := wakeCertSeen(); fp != "" && strings.HasPrefix(cur.URL, "https://") {
			fmt.Fprint(w, `<form method="post" action="/setup/save">`)
			hidden(w, token, "wakeclips-trust")
			fmt.Fprintf(w, `<input type="hidden" name="fingerprint" value="%s">
			 <p class="note">%s</p>
			 <p><button type="submit">%s</button></p></form>`, html.EscapeString(fp),
				trf("web_wakesend_cert_untrusted_s", html.EscapeString(fp)), tr("web_wakesend_trust_cert"))
		}
		wakeSendState(w)
	}
	sectionClose(w)
}

// wakeSendState says what sending is doing.
func wakeSendState(w http.ResponseWriter) {
	n, status := wakeClipsUnsent()
	if !wakeClipsKept() {
		if n == 0 {
			fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_wakesend_off_nothing"))
			return
		}
		fmt.Fprintf(w, `<p class="note">%s`, trf("web_wakesend_off_takes_waiting_d", n))
		if status != "" {
			fmt.Fprint(w, " "+trf("web_wakesend_last_problem_s", html.EscapeString(status)))
		}
		fmt.Fprint(w, `</p>`)
		return
	}
	fmt.Fprintf(w, `<p class="note">%s`, trf("web_wakesend_clips_waiting_d", n))
	if status != "" {
		fmt.Fprint(w, " "+trf("web_wakesend_last_problem_s", html.EscapeString(status)))
	}
	fmt.Fprint(w, `</p>`)
}

func sendKindName(k string) string {
	switch k {
	case "nearmiss":
		return tr("web_wakesend_kind_near_misses")
	case "mistake":
		return tr("web_wakesend_kind_mistakes")
	case "noise":
		return tr("web_wakesend_kind_noise")
	}
	return tr("web_wakesend_kind_wakes")
}

// saveWakeSend keeps where clips go, once the address is one on the home network.
func saveWakeSend(r *http.Request) string {
	cur := config.Get().Wake.Send
	next := config.WakeSend{Target: r.PostFormValue("target"), Token: cur.Token, Since: cur.Since}
	if next.Target != config.SendOff && !slices.Contains(config.SendTargets, next.Target) {
		return tr("web_wakesend_choose_from_list")
	}
	next.URL = strings.TrimSpace(r.PostFormValue("url"))
	if next.Target != config.SendOff && next.URL == "" {
		return tr("web_wakesend_enter_address")
	}
	// The address as it is kept, so it is compared as it will be saved. One that does not pass is left as
	// typed for the save to say why, or, with nothing sent, kept so that it is not typed again.
	if u, err := detect.CheckSendURL(next.URL); err == nil {
		next.URL = u
	}
	for _, k := range config.SendKinds {
		if !slices.Contains(r.PostForm["kind"], k) {
			next.Skip = append(next.Skip, k)
		}
	}
	token := strings.TrimSpace(r.PostFormValue("bearer"))
	if strings.ContainsAny(token, " \r\n\t") || len(token) > 500 {
		return tr("web_wakesend_token_one_word")
	}
	switch {
	case r.PostFormValue("forgettoken") == "yes":
		next.Token = ""
	case token != "":
		next.Token = token
	case sameAddress(cur.URL, next.URL):
		// kept
	case cur.Token != "" && next.Target != config.SendTater && next.Target != config.SendOff:
		// A kept token goes only to the address it was given for: say so, rather than drop it unseen and
		// have the trainer refuse every clip.
		return tr("web_wakesend_paste_token_again")
	default:
		next.Token = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), wakeSendAsk)
	defer cancel()
	if err := setWakeSend(ctx, next); err != nil {
		return err.Error()
	}
	host := ""
	if u, err := url.Parse(next.URL); err == nil {
		host = u.Host
	}
	slog.Info("setup page: sending wake clips was set", "target", next.Target, "host", host)
	return ""
}

func sameAddress(a, b string) bool {
	return a != "" && strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

// saveKeepWake turns Keep wake clips on or off. Off deletes every clip on the device, so it is refused
// unless the box that says so is ticked, and then nothing changes.
func saveKeepWake(r *http.Request) string {
	on := r.PostFormValue("keep") == "on"
	if !on && wakeClipsKept() && r.PostFormValue("confirm") != "yes" {
		return tr("web_wakesend_tick_to_turn_off")
	}
	if on == wakeClipsKept() {
		return ""
	}
	if err := setKeepClips(on); err != nil {
		return err.Error()
	}
	slog.Info("setup page: keep wake clips was set", "on", on)
	return ""
}

// trustWakeCert pins the certificate the last Test was shown, once the trainer shows it again.
func trustWakeCert(r *http.Request) string {
	ctx, cancel := context.WithTimeout(context.Background(), wakeSendAsk)
	defer cancel()
	if err := trustCert(ctx, strings.TrimSpace(r.PostFormValue("fingerprint"))); err != nil {
		return err.Error()
	}
	return ""
}

// testWakeSend asks the saved address whether a trainer is there. What it found is the page's answer
// when it is a refusal; a trainer that answered is "The trainer answered."
func testWakeSend(r *http.Request) string {
	cur := config.Get().Wake.Send
	if !cur.On() {
		return tr("web_wakesend_save_first")
	}
	ctx, cancel := context.WithTimeout(context.Background(), wakeSendAsk)
	defer cancel()
	if _, err := pingTrainer(ctx, cur); err != nil {
		return err.Error()
	}
	return ""
}
