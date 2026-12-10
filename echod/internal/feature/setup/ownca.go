package setup

import (
	"errors"
	"fmt"
	"html"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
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

// ownCAPasteMost is the most the textarea takes, in characters: twice ownca.MaxPEM, so that the browser
// never cuts a paste short of the length ownca.Check refuses, and a paste too long is told it is, rather
// than, cut, that it is not a certificate. It only bounds what the form can carry (maxOwnCABody).
const ownCAPasteMost = 2 * ownca.MaxPEM

// ownCAWarnWithin is how long before the saved authority expires the card says so, while there is still
// time to save its renewed certificate.
const ownCAWarnWithin = 30 * 24 * time.Hour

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
	// Posted with the body limit of its own (maxOwnCABody), which takes whatever the textarea does.
	fmt.Fprint(w, `<form method="post" action="/setup/save?big=ownca">`)
	hidden(w, token, "ownca")
	fmt.Fprintf(w, `<label for="ownca">%s</label>
	 <textarea id="ownca" name="pem" rows="6" maxlength="%d" autocomplete="off" spellcheck="false" placeholder="-----BEGIN CERTIFICATE-----"></textarea>
	 <p class="note">%s</p>
	 <p><button type="submit">%s</button></p></form>`, tr("web_ownca_label"), ownCAPasteMost, tr("web_ownca_note"), tr("web_save"))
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
// saved already, pasted again, changes nothing and restarts nothing, unless the daemon is not trusting
// it (ownca.Save says when), when the restart is what has it trusted. done is the code for what the page
// says was done (doneSaid): that it is restarting, or that nothing changed.
func saveOwnCA(r *http.Request) (problem, done string) {
	a, changed, err := ownca.Save(r.PostFormValue("pem"), time.Now())
	if err != nil {
		return ownCAProblem(err), ""
	}
	if !changed {
		return "", "ca-unchanged"
	}
	slog.Warn("setup page: a certificate authority of your own was saved; restarting to trust it", "sha384", a.SHA384)
	restartForOwnCA("certificate authority saved")
	return "", "ca-saved"
}

// removeOwnCA forgets the authority, and restarts to stop trusting it. With none saved (a second tab,
// a form sent twice) there is nothing to restart for. Once the certificate is gone the restart follows,
// even if its bundle could not be cleared: the next start clears that (ownca.Trust), so the page says it
// is removed, which it is, and the bundle's fault is only logged. done is as saveOwnCA's.
func removeOwnCA(*http.Request) (problem, done string) {
	changed, err := ownca.Remove()
	if changed {
		if err != nil {
			slog.Warn("setup page: the certificate authority's bundle was not cleared; the restart clears it", "err", err)
		}
		slog.Warn("setup page: the certificate authority of your own was removed; restarting without it")
		restartForOwnCA("certificate authority removed")
		return "", "ca-removed"
	}
	if err != nil {
		return trf("web_ownca_not_removed_s", err.Error()), ""
	}
	return "", "ca-none"
}

// ownCARefusals are the keys of what the page says for each of ownca.Check's refusals; one with a %s
// is given the refusal's Detail (a date, a block's type, a size).
var ownCARefusals = map[ownca.Refusal]string{
	ownca.RefusedEmpty:              "web_ownca_refused_empty",
	ownca.RefusedTooLong:            "web_ownca_refused_too_long_s",
	ownca.RefusedPrivateKey:         "web_ownca_refused_private_key",
	ownca.RefusedMoreThanOne:        "web_ownca_refused_more_than_one",
	ownca.RefusedNotPEM:             "web_ownca_refused_not_pem",
	ownca.RefusedNotCertificate:     "web_ownca_refused_not_certificate_s",
	ownca.RefusedUnparsable:         "web_ownca_refused_unparsable_s",
	ownca.RefusedNotCA:              "web_ownca_refused_not_ca",
	ownca.RefusedNoCertSign:         "web_ownca_refused_no_cert_sign",
	ownca.RefusedClockNotSet:        "web_ownca_refused_clock_not_set",
	ownca.RefusedExpired:            "web_ownca_refused_expired_s",
	ownca.RefusedNotYetValid:        "web_ownca_refused_not_yet_valid_s",
	ownca.RefusedNoBasicConstraints: "web_ownca_refused_no_constraints",
}

// ownCAProblem is what the page says when a save fails: why the certificate was refused, in the page's
// language, or that it could not be kept, with the storage's own words (as the page passes those on).
func ownCAProblem(err error) string {
	var r *ownca.RefusedError
	if !errors.As(err, &r) {
		return trf("web_ownca_not_saved_s", err.Error())
	}
	key, ok := ownCARefusals[r.Why]
	switch {
	case !ok:
		return trf("web_ownca_not_saved_s", err.Error())
	case strings.HasSuffix(key, "_s"):
		return trf(key, r.Detail)
	}
	return tr(key)
}

// restartForOwnCA restarts the daemon once the page has answered (ownCAAnswered): the daemon, not the
// device, as a rename does. A call or a camera talk in progress is waited out first, as a reset waits
// (firstrun.Reset), up to update.CallWait. A variable for the tests.
var restartForOwnCA = func(why string) {
	safe.Go("restart for the certificate authority", func() {
		time.Sleep(ownCAAnswered)
		update.WaitWhile(ownCAInCall)
		update.Restart(why)
	})
}

// ownCAAnswered is how long the restart waits for the page's answer to reach the browser. A variable for
// the tests.
var ownCAAnswered = 3 * time.Second

// ownCAInCall reports a call or a camera talk in progress, which a restart would cut off.
var ownCAInCall = func() bool { return phone.Get().Busy() || talkback.Get().Busy() }
