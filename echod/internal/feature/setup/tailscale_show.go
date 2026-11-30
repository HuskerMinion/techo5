//go:build !dot

package setup

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/tailscale"
)

// hasTailnet is whether this device can be on the tailnet at all: whether its image carries Tailscale.
func hasTailnet() bool { return tailscale.Available() }

// tailscaleSection is where the device is given its key for the tailnet, and says where it stands on
// it. The key is used once, to join, and never kept or shown: what stays is the device's own identity
// on the tailnet, which Tailscale keeps.
func tailscaleSection(w http.ResponseWriter, token string) {
	if !hasTailnet() {
		return
	}
	st := tailscale.Get().State()
	where := tr("web_tailscale_not_on_tailnet")
	switch {
	case st.State == "Running" && st.Name != "" && st.Control != "":
		where = trf("web_tailscale_on_as_s_s_through_s", html.EscapeString(st.Name), html.EscapeString(st.IP), html.EscapeString(st.Control))
	case st.State == "Running" && st.Name != "":
		where = trf("web_tailscale_on_as_s_s", html.EscapeString(st.Name), html.EscapeString(st.IP))
	case st.On && st.Problem != "":
		where = html.EscapeString(st.Problem)
	case st.On:
		where = tr("web_tailscale_starting_sentence")
	}
	tailscaleForm(w, token, where, tailscaleSummary(st)...)
}

// tailscaleSummary is the line on the shut card: where the device stands on the tailnet, in a word or
// two and its name there. No key is kept to say.
func tailscaleSummary(st tailscale.Status) []string {
	switch {
	case st.State == "Running" && st.Name != "":
		return []string{trf("web_tailscale_on_as_s", st.Name)}
	case st.On && st.Problem != "":
		return []string{tr("web_on"), tr("web_tailscale_not_connected")}
	case st.On:
		return []string{tr("web_tailscale_starting")}
	}
	return []string{tr("web_off")}
}

// tailscaleForm is the section's form, with where the device stands said above it (as HTML) and on its
// shut card (summary). Joining holds the request until the tailnet has answered, so the form says it is
// at work (script.go).
func tailscaleForm(w http.ResponseWriter, token, where string, summary ...string) {
	sectionOpen(w, "tailscale", "Tailscale", summary...)
	fmt.Fprintf(w, `<form method="post" action="/setup/save"%s>`, busy(busyTailscale))
	hidden(w, token, "tailscale")
	fmt.Fprintf(w, `<p class="note">%s</p>
	 %s
	 <label for="tscontrol">%s</label>
	 <input id="tscontrol" name="control" type="url" inputmode="url" autocomplete="off" maxlength="253" placeholder="https://headscale.example.com">
	 <p class="note">%s</p>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, where,
		onceField("tskey", tr("web_tailscale_auth_key"), "key", `required placeholder="tskey-auth-..."`),
		tr("web_tailscale_headscale_server"), tr("web_tailscale_key_note"), tr("web_tailscale_headscale_note"), tr("web_tailscale_join"))
	sectionClose(w)
}

// saveTailscale joins the tailnet with the key typed, at the Headscale typed if one is.
func saveTailscale(r *http.Request) string {
	key := strings.TrimSpace(r.PostFormValue("key"))
	if key == "" {
		return tr("web_tailscale_type_key_first")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := tailscale.Get().Login(ctx, key, r.PostFormValue("control")); err != nil {
		return trf("web_tailscale_join_failed_s", err.Error())
	}
	return ""
}

// statusTailnet writes, for the Status tab, where the device stands on the tailnet when it is meant to
// be on one; nothing when it is not turned on.
func statusTailnet(w http.ResponseWriter) {
	if hasTailnet() {
		st := tailscale.Get().State()
		switch {
		case st.State == "Running" && st.Name != "":
			statusLine(w, "ok", "Tailscale", trf("web_tailscale_status_on_as_s", html.EscapeString(st.Name)))
		case st.On && st.Problem != "":
			statusLine(w, "bad", "Tailscale", trf("web_tailscale_status_problem_s", html.EscapeString(st.Problem))+" "+tr("web_tailscale_status_network_has_it"))
		case st.On:
			statusLine(w, "", "Tailscale", tr("web_tailscale_status_starting"))
		}
	}
}

// statusLine writes one line of the list: a dot (ok, bad, or plain for something that is neither), what
// it is about, and what is so. said is trusted HTML, made here from escaped parts.
func statusLine(w http.ResponseWriter, dot, about, said string) {
	fmt.Fprintf(w, `<p class="st"><span class="dot %s"></span><span><strong>%s</strong> %s</span></p>`,
		dot, html.EscapeString(about), said)
}
