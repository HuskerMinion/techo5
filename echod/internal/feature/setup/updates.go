package setup

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firmware"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// updatesSection is the device's own software: what runs, what is offered, a button to install it, and
// installing by itself overnight - for a device with no Home Assistant to offer updates on.
func updatesSection(w http.ResponseWriter, token string) {
	fw := firmware.Get()
	installing, _ := fw.Installing()
	sectionOpen(w, "updates", tr("web_updates_title"), updatesSummary(layout.Version, fw.Offered(), installing, fw.AutoInstall())...)
	fmt.Fprintf(w, `<p style="margin:0">%s`, trf("web_updates_running_s", html.EscapeString(layout.Version)))
	if on, at := fw.Installing(); on {
		fmt.Fprintf(w, ` %s</p>
		 <p class="note">%s</p>
		 <script>setTimeout(()=>location.reload(),3000)</script>`,
			trf("web_updates_installing_s_s", html.EscapeString(fw.Offered()), fmt.Sprintf(`<span id="upat">%d%%</span>`, int(at*100))),
			tr("web_updates_installing_note"))
		sectionClose(w)
		return
	}
	if why := fw.SourceErr(); why != "" {
		fmt.Fprintf(w, `</p><div class="banner bad">%s</div><p style="margin:0">`, html.EscapeString(why))
	}
	if why := fw.Failed(); why != "" {
		fmt.Fprintf(w, `</p><div class="banner bad">%s</div><p style="margin:0">`, trf("web_updates_install_failed_s", html.EscapeString(why)))
		if firmware.VerifierBlocked(why) {
			// A panel's app turned down by Android's verifier: Meta's on a Portal, Play Protect elsewhere.
			fmt.Fprintf(w, `</p><p class="note">%s</p><p style="margin:0">`, tr("web_updates_verifier_blocked"))
		}
	}
	if v := fw.Offered(); v != "" {
		fmt.Fprintf(w, ` %s</p>`, trf("web_updates_ready_s", html.EscapeString(v)))
		fmt.Fprintf(w, `<form method="post" action="/setup/save"%s>`, busy(busyInstall))
		hidden(w, token, "update-install")
		fmt.Fprintf(w, `<p><button type="submit">%s</button></p>
		 <p class="note">%s</p></form>`, tr("web_updates_install_now"), tr("web_updates_install_note"))
	} else {
		fmt.Fprintf(w, ` %s</p>`, tr("web_updates_nothing_newer"))
		fmt.Fprintf(w, `<form method="post" action="/setup/save"%s>`, busy(busyCheck))
		hidden(w, token, "update-check")
		fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_updates_check_now"))
	}
	if update.Published() {
		// The channel is Home Assistant's choice and not on this page, so what is said here is that it
		// does not apply while a source is set.
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "update-source")
		fmt.Fprintf(w, `<p><label for="source">%s</label>
		 <input id="source" name="source" type="url" inputmode="url" value="%s" placeholder="http://nas.local/techo5/" autocomplete="off"></p>
		 <p class="note">%s</p>`, tr("web_updates_source"), html.EscapeString(config.Get().Update.Source), tr("web_updates_source_help"))
		if config.Get().Update.Source != "" {
			fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_updates_source_channel"))
		}
		fmt.Fprintf(w, `<p><button type="submit">%s</button></p></form>`, tr("web_save"))
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "update-auto")
	checked := ""
	if fw.AutoInstall() {
		checked = " checked"
	}
	fmt.Fprintf(w, `<p><label><input type="checkbox" name="auto" value="yes"%s style="width:auto"> %s</label></p>
	 <p><button type="submit">%s</button></p></form>`, checked, tr("web_updates_auto"), tr("web_save"))
	sectionClose(w)
}

// updatesSummary is the line on the shut card: the version running, what is offered or installing, and
// whether updates install by themselves at night.
func updatesSummary(version, offered string, installing, auto bool) []string {
	out := []string{version}
	switch {
	case installing && offered != "":
		out = append(out, trf("web_updates_sum_installing_s", offered))
	case installing:
		out = append(out, tr("web_updates_sum_installing"))
	case offered != "":
		out = append(out, trf("web_updates_sum_ready_s", offered))
	}
	if auto {
		out = append(out, tr("web_updates_sum_auto"))
	}
	return out
}

func saveUpdates(what string, auto bool) string {
	fw := firmware.Get()
	switch what {
	case "update-install":
		if fw.Offered() == "" {
			return tr("web_updates_none_to_install")
		}
		slog.Info("setup page: installing the offered update", "version", fw.Offered())
		safe.Go("update install from the setup page", func() { fw.Install(context.Background()) })
	case "update-check":
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := fw.CheckNow(ctx); err != nil {
			return trf("web_updates_check_failed_s", err.Error())
		}
	case "update-auto":
		fw.SetAutoInstall(auto)
	}
	return ""
}

// saveUpdateSource keeps where the device looks for its updates instead of GitHub (empty: GitHub), and
// asks for a check so the answer is on the page. What is wrong with an address is said as words.
func saveUpdateSource(typed string) string {
	if !update.Published() {
		return ""
	}
	if _, err := config.NormalizeSource(typed); err != nil {
		return trf("web_updates_source_bad_s", err.Error())
	}
	if err := config.Set().Update().Source(typed); err != nil {
		return trf("web_updates_source_bad_s", err.Error())
	}
	slog.Info("setup page: the update source changed", "set", update.Source() != "")
	firmware.Get().SourceChanged()
	safe.Go("update check after the source changed", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		firmware.Get().Check(ctx)
	})
	return ""
}
