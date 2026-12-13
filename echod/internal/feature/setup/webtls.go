package setup

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/lib/webtls"
)

// The setup page over HTTPS (#976), opt-in and off until a certificate and its key are set, on the Network
// tab (below) or by the action setup_https_certificate from Home Assistant, which a script can call to
// renew a 60 to 90 day certificate without anyone opening the page. The storage, the checks and the
// states are lib/webtls's; the serving, the redirect of the setup paths and the fallback to plain HTTP are
// feature/web's (https.go).
//
// What is shown is the subject, the names, the fingerprint and the date it expires: the key is never
// shown, returned or logged, and the box it was pasted in is empty on every page. In Home Assistant:
//   - Setup page HTTPS (a switch): off keeps the certificate and serves plain HTTP at once; on needs one.
//   - Setup page HTTPS state (a sensor): what is being done, and when the certificate expires.
//   - setup_https_certificate (an action, certificate and key as PEM) and setup_https_remove.
//
// The action takes a private key, so it is refused while the Home Assistant link has no key of its own
// (keyed): without one anybody on the network could call it, and read what it carries.

// httpsPasteMost is the most each textarea takes, as ownCAPasteMost is: twice what Check accepts.
const httpsPasteMost = 2 * webtls.MaxChain

// maxHTTPSBody is the certificate form's body (see maxOwnCABody).
const maxHTTPSBody = 9*(httpsPasteMost+2*webtls.MaxKey) + maxBody

// httpsWarnWithin is how long before the certificate expires the card and the sensor say so.
const httpsWarnWithin = 14 * 24 * time.Hour

// httpsWatch is the last state logged, so that a change is said once and a steady one not at all.
var httpsWatch struct {
	sync.Mutex
	last  webtls.State
	known bool
}

// httpsCert is the certificate the web port serves with, or nil: webtls.Load, with a change of state
// logged when it is seen.
func httpsCert() *tls.Certificate {
	c, st := webtls.Load(time.Now())
	noteHTTPS(st)
	return c
}

// noteHTTPS logs a change of state, once, with what the plain-HTTP fallback is.
func noteHTTPS(st webtls.Status) {
	httpsWatch.Lock()
	changed := !httpsWatch.known || httpsWatch.last != st.State
	httpsWatch.last, httpsWatch.known = st.State, true
	httpsWatch.Unlock()
	if !changed {
		return
	}
	switch st.State {
	case webtls.StateNone:
		// The state of every device that never set one: nothing to say.
	case webtls.StateOn:
		slog.Info("setup page over HTTPS: on", "expires", st.Info.NotAfter.UTC().Format(time.DateOnly))
	case webtls.StateOff:
		slog.Info("setup page over HTTPS: switched off, the certificate is kept; serving plain HTTP")
	case webtls.StateExpired:
		slog.Warn("setup page over HTTPS: the certificate expired; serving plain HTTP until a renewed one is set", "expired", st.Info.NotAfter.UTC().Format(time.DateOnly))
	case webtls.StateNotYetValid:
		slog.Warn("setup page over HTTPS: the certificate is not valid yet; serving plain HTTP")
	case webtls.StateClockNotSet:
		slog.Warn("setup page over HTTPS: the clock is not set yet, so the certificate can't be checked; serving plain HTTP until it is")
	case webtls.StateUnusable:
		slog.Warn("setup page over HTTPS: the saved certificate can't be used; serving plain HTTP", "why", st.Err)
	}
}

// httpsEntities are the Home Assistant entities of the feature (buildHTTPS).
type httpsEntities struct {
	sw    *esphome.Switch
	state *esphome.TextSensor
}

func (f *Feature) buildHTTPS() {
	f.https.sw = &esphome.Switch{
		Base: esphome.Base{ObjectID: "setup_https", Name: "Setup page HTTPS", Icon: "mdi:lock", Category: esphome.CategoryConfig},
		OnCommand: func(on bool) {
			if on {
				if _, st := webtls.Load(time.Now()); st.State == webtls.StateNone || st.State == webtls.StateUnusable {
					slog.Warn("setup page over HTTPS: not switched on, there is no certificate set")
					f.refreshHTTPS()
					return
				}
			}
			if err := webtls.SetEnabled(on); err != nil {
				slog.Warn("setup page over HTTPS: the switch could not be kept", "err", err)
			}
			f.refreshHTTPS()
		},
	}
	f.https.state = &esphome.TextSensor{
		Base: esphome.Base{ObjectID: "setup_https_state", Name: "Setup page HTTPS state", Icon: "mdi:lock-clock", Category: esphome.CategoryDiagnostic},
	}
}

// httpsActions are the two actions. Not offered where the Home Assistant link has no key of its own is
// not how it is done: they are listed always, and refuse without one, so that the reason is in the log.
func (f *Feature) Actions() []*esphome.Action {
	return []*esphome.Action{
		{
			Name:        "setup_https_certificate",
			Description: "Set the certificate and private key (PEM) the setup page is served over HTTPS with, in place of any set before",
			Args: []esphome.Arg{
				{Name: "certificate", Type: esphome.ArgString, Description: "The certificate and its intermediates, PEM, the device's own first"},
				{Name: "key", Type: esphome.ArgString, Description: "The certificate's private key, PEM, without a passphrase"},
			},
			Run: func(c esphome.Call) (any, error) {
				if !keyed() {
					slog.Warn("setup page over HTTPS: the certificate action refused; set an API encryption key first")
					return nil, errors.New("set an API encryption key on the Home Assistant link first: this action carries a private key")
				}
				info, changed, err := webtls.Save(c.String("certificate"), c.String("key"), time.Now())
				if err != nil {
					slog.Warn("setup page over HTTPS: the certificate from Home Assistant was refused; what was in use is kept", "why", err.Error())
					return nil, err
				}
				f.httpsSaved(info, changed, "Home Assistant")
				return map[string]any{"changed": changed, "expires": info.NotAfter.UTC().Format(time.DateOnly)}, nil
			},
			Answers: true,
		},
		{
			Name:        "setup_https_remove",
			Description: "Remove the setup page's HTTPS certificate and key: plain HTTP again",
			Run: func(esphome.Call) (any, error) {
				changed, err := webtls.Remove()
				if err != nil {
					return nil, err
				}
				if changed {
					slog.Warn("setup page over HTTPS: the certificate and key were removed from Home Assistant; serving plain HTTP")
				}
				f.refreshHTTPS()
				return nil, nil
			},
		},
	}
}

// httpsSaved is what follows a save: the log, the web port told, the entities brought up to date.
func (f *Feature) httpsSaved(info webtls.Info, changed bool, from string) {
	if changed {
		slog.Warn("setup page over HTTPS: a certificate and key were set", "from", from, "names", strings.Join(info.Names, ","),
			"sha256", info.SHA256, "expires", info.NotAfter.UTC().Format(time.DateOnly))
	}
	f.refreshHTTPS()
}

// refreshHTTPS brings the entities to the state, logs a change, and has the web port look again.
func (f *Feature) refreshHTTPS() {
	f.refreshHTTPSQuiet()
	web.Wake()
}

// refreshHTTPSQuiet is refreshHTTPS without waking the web port: the periodic look.
func (f *Feature) refreshHTTPSQuiet() {
	_, st := webtls.Load(time.Now())
	noteHTTPS(st)
	if f.https.sw != nil {
		on := st.State != webtls.StateNone && st.State != webtls.StateUnusable && st.State != webtls.StateOff
		if f.https.sw.Get() != on {
			f.https.sw.Set(on)
		}
	}
	if f.https.state != nil {
		if s := httpsStateText(st); f.https.state.Get() != s {
			f.https.state.Set(s)
		}
	}
}

// httpsStateText is the sensor's value, in English like the other sensors'.
func httpsStateText(st webtls.Status) string {
	until := st.Info.NotAfter.UTC().Format(time.DateOnly)
	switch st.State {
	case webtls.StateNone:
		return "no certificate"
	case webtls.StateOn:
		switch web.TLSProblem() {
		case web.TLSPortInUse:
			return "on, but port 8443 is in use, serving plain HTTP"
		case web.TLSFirewall:
			return "on, but the firewall could not open port 8443, serving plain HTTP"
		}
		if time.Until(st.Info.NotAfter) < httpsWarnWithin {
			return "on, expires soon (" + until + ")"
		}
		return "on, expires " + until
	case webtls.StateOff:
		return "switched off, expires " + until
	case webtls.StateExpired:
		return "expired " + until + ", serving plain HTTP"
	case webtls.StateNotYetValid:
		return "not valid yet, serving plain HTTP"
	case webtls.StateClockNotSet:
		return "waiting for the clock, serving plain HTTP"
	}
	return "unusable, serving plain HTTP"
}

// httpsSection is the card: where HTTPS stands, and the boxes for a certificate and its key.
func httpsSection(ctx context.Context, w http.ResponseWriter, token string) {
	pasteOK, _ := ctx.Value(keyPasteKey{}).(bool)
	_, st := webtls.Load(time.Now())
	sectionOpen(w, "webtls", tr("web_https_title"), httpsSummary(st))
	fmt.Fprintf(w, `<p style="margin:0">%s</p>`, tr("web_https_about"))
	if st.State != webtls.StateNone && st.State != webtls.StateUnusable {
		until := st.Info.NotAfter.UTC().Format(time.DateOnly)
		fmt.Fprintf(w, `<p>%s</p><p class="note">%s</p>`, trf("web_https_names_s", html.EscapeString(strings.Join(st.Info.Names, ", "))),
			trf("web_https_fingerprint_s_s", st.Info.SHA256, until))
	}
	switch st.State {
	case webtls.StateNone:
		fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_https_state_none"))
	case webtls.StateOn:
		switch web.TLSProblem() {
		case web.TLSPortInUse:
			fmt.Fprintf(w, `<p class="bad">%s</p>`, tr("web_https_problem_port"))
		case web.TLSFirewall:
			fmt.Fprintf(w, `<p class="bad">%s</p>`, tr("web_https_problem_firewall"))
		default:
			fmt.Fprintf(w, `<p>%s</p>`, tr("web_https_state_on"))
		}
		if time.Until(st.Info.NotAfter) < httpsWarnWithin {
			fmt.Fprintf(w, `<p class="note warn">%s</p>`, tr("web_https_expires_soon"))
		}
	case webtls.StateOff:
		fmt.Fprintf(w, `<p>%s</p>`, tr("web_https_state_off"))
	case webtls.StateExpired:
		fmt.Fprintf(w, `<p class="bad">%s</p>`, tr("web_https_state_expired"))
	case webtls.StateNotYetValid:
		fmt.Fprintf(w, `<p class="bad">%s</p>`, tr("web_https_state_not_yet_valid"))
	case webtls.StateClockNotSet:
		fmt.Fprintf(w, `<p class="note warn">%s</p>`, tr("web_https_state_clock"))
	case webtls.StateUnusable:
		fmt.Fprintf(w, `<p class="bad">%s</p>`, trf("web_https_state_unusable_s", html.EscapeString(st.Err)))
	}
	if !pasteOK {
		fmt.Fprintf(w, `<p class="note warn">%s</p>`, tr("web_https_paste_plain"))
	} else {
		fmt.Fprint(w, `<form method="post" action="/setup/save?big=webtls">`)
		hidden(w, token, "webtls")
		fmt.Fprintf(w, `<label for="webtls-chain">%s</label>
	 <textarea id="webtls-chain" name="chain" rows="6" maxlength="%d" autocomplete="off" spellcheck="false" placeholder="-----BEGIN CERTIFICATE-----"></textarea>
	 <label for="webtls-key">%s</label>
	 <textarea id="webtls-key" name="key" rows="4" maxlength="%d" autocomplete="off" spellcheck="false" placeholder="PEM"></textarea>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_https_chain_label"), httpsPasteMost,
			tr("web_https_key_label"), 2*webtls.MaxKey, tr("web_https_note"), tr("web_save"))
	}
	switch st.State {
	case webtls.StateNone, webtls.StateUnusable:
	case webtls.StateOff:
		httpsButton(w, token, "webtls-on", tr("web_https_on_button"), "")
	default:
		httpsButton(w, token, "webtls-off", tr("web_https_off_button"), "")
	}
	if st.State != webtls.StateNone {
		httpsButton(w, token, "webtls-remove", tr("web_remove"), "danger")
	}
	sectionClose(w)
}

func httpsButton(w http.ResponseWriter, token, what, label, class string) {
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, what)
	if class != "" {
		class = ` class="` + class + `"`
	}
	fmt.Fprintf(w, `<p><button type="submit"%s>%s</button></p></form>`, class, label)
}

// httpsSummary is the line on the shut card.
func httpsSummary(st webtls.Status) string {
	switch st.State {
	case webtls.StateNone:
		return tr("web_https_sum_none")
	case webtls.StateOn:
		return tr("web_https_sum_on")
	case webtls.StateOff:
		return tr("web_https_sum_off")
	}
	return tr("web_https_sum_problem")
}

// saveHTTPS keeps the certificate and key pasted in place of any before, and puts HTTPS on with them. A
// pair refused leaves what was in use as it was. done is as saveOwnCA's.
func (f *Feature) saveHTTPS(r *http.Request) (problem, done string) {
	if !keyPasteOK(r) {
		// Refused before the key is looked at, and never repeated: it would cross the network in clear text.
		slog.Warn("setup page over HTTPS: a certificate and key posted over plain HTTP were refused; paste them over HTTPS, over the tailnet, or use the Home Assistant action")
		return tr("web_https_refused_plain"), ""
	}
	info, changed, err := webtls.Save(r.PostFormValue("chain"), r.PostFormValue("key"), time.Now())
	if err != nil {
		slog.Warn("setup page over HTTPS: a certificate from the page was refused; what was in use is kept", "why", err.Error())
		return httpsProblem(err), ""
	}
	f.httpsSaved(info, changed, "the setup page")
	if !changed {
		return "", "https-unchanged"
	}
	return "", "https-saved"
}

// removeHTTPS forgets the pair.
func (f *Feature) removeHTTPS(*http.Request) (problem, done string) {
	changed, err := webtls.Remove()
	if err != nil {
		return trf("web_https_not_removed_s", err.Error()), ""
	}
	if !changed {
		return "", "https-none"
	}
	slog.Warn("setup page over HTTPS: the certificate and key were removed; serving plain HTTP")
	f.refreshHTTPS()
	return "", "https-removed"
}

// switchHTTPS is the on and off buttons.
func (f *Feature) switchHTTPS(on bool) (problem, done string) {
	if err := webtls.SetEnabled(on); err != nil {
		return trf("web_https_not_saved_s", err.Error()), ""
	}
	f.refreshHTTPS()
	if on {
		return "", "https-on"
	}
	return "", "https-off"
}

// overPlain is where the page goes after HTTPS was turned off or removed over the TLS port, which closes
// at that: the same page on the plain web port of the host the browser asked for, since a relative
// redirect would send it back to the port being closed. A Host that is not a plain name or address is
// not put in an address; the relative redirect is kept for it.
func overPlain(asked, to string) string {
	host := asked
	if h, _, err := net.SplitHostPort(asked); err == nil {
		host = h
	} else if strings.HasPrefix(asked, "[") && strings.HasSuffix(asked, "]") {
		host = asked[1 : len(asked)-1]
	}
	if !plainHost(host) {
		return to
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(web.Port)) + to
}

// plainHost is whether h is an IP address (no zone) or a DNS name of letters, digits and hyphens.
func plainHost(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Zone() == ""
	}
	if h == "" || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// httpsRefusals are the keys of what the page says for each refusal; one ending in _s is given the
// refusal's Detail (a date, a block's type, a size).
var httpsRefusals = map[webtls.Refusal]string{
	webtls.RefusedEmpty:          "web_https_refused_empty",
	webtls.RefusedTooLong:        "web_https_refused_too_long_s",
	webtls.RefusedNoKey:          "web_https_refused_no_key",
	webtls.RefusedKeyInChain:     "web_https_refused_key_in_chain",
	webtls.RefusedNotPEM:         "web_https_refused_not_pem",
	webtls.RefusedNotCertificate: "web_https_refused_not_certificate_s",
	webtls.RefusedUnparsable:     "web_https_refused_unparsable_s",
	webtls.RefusedKeyUnreadable:  "web_https_refused_key_unreadable_s",
	webtls.RefusedKeyEncrypted:   "web_https_refused_key_encrypted",
	webtls.RefusedMoreThanOneKey: "web_https_refused_more_than_one_key",
	webtls.RefusedMismatch:       "web_https_refused_mismatch",
	webtls.RefusedClockNotSet:    "web_https_refused_clock_not_set",
	webtls.RefusedExpired:        "web_https_refused_expired_s",
	webtls.RefusedNotYetValid:    "web_https_refused_not_yet_valid_s",
	webtls.RefusedIsCA:           "web_https_refused_is_ca",
	webtls.RefusedNoNames:        "web_https_refused_no_names",
	webtls.RefusedNotServer:      "web_https_refused_not_server",
	webtls.RefusedTooManyCerts:   "web_https_refused_too_many_s",
	webtls.RefusedChainBroken:    "web_https_refused_chain_broken",
}

// httpsProblem is what the page says when a save fails, in the page's language.
func httpsProblem(err error) string {
	var r *webtls.RefusedError
	if !errors.As(err, &r) {
		return trf("web_https_not_saved_s", err.Error())
	}
	key, ok := httpsRefusals[r.Why]
	switch {
	case !ok:
		return trf("web_https_not_saved_s", err.Error())
	case strings.HasSuffix(key, "_s"):
		return trf(key, r.Detail)
	}
	return tr(key)
}

// wireHTTPS hands the web port the certificate to serve with.
func (f *Feature) wireHTTPS() {
	webtls.SweepTemp()
	web.HTTPSCert = httpsCert
}

// keyPasteKey carries, in the request's context, whether the page may take a private key (keyPasteOK).
type keyPasteKey struct{}

// withKeyPaste is the request's context with the answer to keyPasteOK, for the cards drawn from it.
func withKeyPaste(r *http.Request) context.Context {
	return context.WithValue(r.Context(), keyPasteKey{}, keyPasteOK(r))
}

// keyPasteOK is whether a private key may be pasted on this request: it arrived over TLS, or by one of
// this device's own tailnet addresses (an encrypted link; web.ToTailnet, the same test the tailnet-only
// setup page uses), or from the device itself. By the address the connection reached and the one it came
// from, never by a header. A loopback request that carries a proxy's marks (web.Forwarded) is a local
// reverse proxy forwarding the home network's traffic, not the device itself. Anything else is a
// plain-HTTP request across the home network, which would carry the key in clear text.
func keyPasteOK(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	local := ""
	if a, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		local = a.String()
	}
	lip := hostAddr(local)
	if !lip.IsValid() {
		return false
	}
	if web.TailnetTrusted(local) {
		return true
	}
	return lip.IsLoopback() && hostAddr(r.RemoteAddr).IsLoopback() && !web.Forwarded(r)
}

// hostAddr is the address part of a host:port, or the zero Addr.
func hostAddr(hp string) netip.Addr {
	h, _, err := net.SplitHostPort(hp)
	if err != nil {
		h = hp
	}
	a, err := netip.ParseAddr(h)
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}
