package setup

import (
	"errors"
	"fmt"
	"html"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/talkback"
	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// A certificate authority of your own (#918), on the Network tab: one, trusted beside the public ones for
// the device's HTTPS connections (lib/ownca). It is set and removed here and nowhere else: Home Assistant
// has no entity or action for it, a settings file neither carries it nor brings one in, and settings
// sharing does not know it. The updater never trusts it (update/trust.go).
//
// crypto/x509 reads its roots once, so the daemon restarts after a save or a removal, as a rename does.

// ownCAWarnWithin is how long before the saved authority expires the card says so, while there is still
// time to save its renewed certificate.
const ownCAWarnWithin = 30 * 24 * time.Hour

func init() {
	saves["ownca"] = saveOwnCA
	saves["ownca-remove"] = removeOwnCA
}

// ownCASection shows the authority saved, if any, and takes one.
func ownCASection(w http.ResponseWriter, token string) {
	saved, err := ownca.Saved()
	none := errors.Is(err, fs.ErrNotExist)
	sectionOpen(w, "ownca", tr("web_ownca_title"), ownCASummary(saved, err)...)
	fmt.Fprintf(w, `<p style="margin:0">%s</p>`, tr("web_ownca_about"))
	switch {
	case err == nil:
		until := saved.NotAfter.UTC().Format(time.DateOnly)
		fmt.Fprintf(w, `<p>%s</p><p class="note">%s</p>`, trf("web_ownca_trusted_s", html.EscapeString(saved.Subject)),
			trf("web_ownca_fingerprint_s_s", saved.SHA384, until))
		switch left := time.Until(saved.NotAfter); {
		case left < 0:
			fmt.Fprintf(w, `<p class="bad">%s</p>`, trf("web_ownca_expired_s", until))
		case left < ownCAWarnWithin:
			fmt.Fprintf(w, `<p class="note warn">%s</p>`, trf("web_ownca_expires_soon_s", until))
		}
	case !none:
		fmt.Fprintf(w, `<p class="bad">%s</p>`, trf("web_ownca_unreadable_s", html.EscapeString(err.Error())))
	}
	fmt.Fprint(w, `<form method="post" action="/setup/save">`)
	hidden(w, token, "ownca")
	fmt.Fprintf(w, `<label for="ownca">%s</label>
	 <textarea id="ownca" name="pem" rows="6" maxlength="%d" autocomplete="off" spellcheck="false" placeholder="-----BEGIN CERTIFICATE-----"></textarea>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_ownca_label"), ownca.MaxPEM, tr("web_ownca_note"), tr("web_save"))
	if !none {
		fmt.Fprint(w, `<form method="post" action="/setup/save">`)
		hidden(w, token, "ownca-remove")
		fmt.Fprintf(w, `<p><button type="submit" class="danger">%s</button></p></form>`, tr("web_remove"))
	}
	sectionClose(w)
}

// ownCASummary is the line on the shut card: who the saved authority is, or that there is none.
func ownCASummary(saved ownca.Authority, err error) []string {
	switch {
	case err == nil:
		return []string{saved.Subject}
	case errors.Is(err, fs.ErrNotExist):
		return []string{tr("web_ownca_sum_none")}
	}
	return []string{tr("web_ownca_sum_unreadable")}
}

// saveOwnCA keeps the authority pasted, in place of any before it, and restarts to trust it. The one
// saved already, pasted again, changes nothing and restarts nothing.
func saveOwnCA(r *http.Request) string {
	a, changed, err := ownca.Save(r.PostFormValue("pem"), time.Now())
	if err != nil {
		return err.Error()
	}
	if !changed {
		return ""
	}
	slog.Warn("setup page: a certificate authority of your own was saved; restarting to trust it", "sha384", a.SHA384)
	restartForOwnCA("certificate authority saved")
	return ""
}

// removeOwnCA forgets the authority, and restarts to stop trusting it. With none saved (a second tab,
// a form sent twice) there is nothing to restart for. Once the certificate is gone the restart follows,
// even if its bundle could not be cleared: the next start clears that (ownca.Trust).
func removeOwnCA(*http.Request) string {
	changed, err := ownca.Remove()
	if changed {
		slog.Warn("setup page: the certificate authority of your own was removed; restarting without it")
		restartForOwnCA("certificate authority removed")
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// restartForOwnCA restarts the daemon once the page has answered: the daemon, not the device, as a rename
// does. A call or a camera talk in progress is waited out first, as a reset waits (firstrun.Reset), up
// to update.CallWait. A variable for the tests.
var restartForOwnCA = func(why string) {
	safe.Go("restart for the certificate authority", func() {
		time.Sleep(3 * time.Second)
		update.WaitWhile(ownCAInCall)
		update.Restart(why)
	})
}

// ownCAInCall reports a call or a camera talk in progress, which a restart would cut off.
var ownCAInCall = func() bool { return phone.Get().Busy() || talkback.Get().Busy() }
