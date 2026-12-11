package setup

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"html"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// ownCATest keeps the authority in a folder of the test's own and counts the restarts asked for.
func ownCATest(t *testing.T) *[]string {
	t.Helper()
	dir, bundles, restart := ownca.Dir, ownca.BundleDir, restartForOwnCA
	t.Cleanup(func() { ownca.Dir, ownca.BundleDir, restartForOwnCA = dir, bundles, restart })
	ownca.Dir = filepath.Join(t.TempDir(), "own-ca")
	ownca.BundleDir = filepath.Join(t.TempDir(), "run")
	var restarts []string
	restartForOwnCA = func(why string) { restarts = append(restarts, why) }
	return &restarts
}

// testCA is a certificate authority's certificate as PEM, and its key as PEM.
func testCA(t *testing.T, ca bool) (cert, key string) {
	t.Helper()
	return testCAUntil(t, ca, time.Now().AddDate(1, 0, 0))
}

// testCAUntil is testCA, expiring at until.
func testCAUntil(t *testing.T, ca bool, until time.Time) (cert, key string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Home CA <b>", Organization: []string{"Home"}},
		NotBefore: until.AddDate(-2, 0, 0), NotAfter: until,
		BasicConstraintsValid: true, IsCA: ca, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	kd, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}))
}

// The authority is saved and removed on the Network tab, shown with its subject and SHA-384, and each
// change restarts the daemon to take effect. What is refused is said, saves nothing and restarts nothing.
func TestOwnCertificateAuthorityOnTheNetworkTab(t *testing.T) {
	restarts := ownCATest(t)
	f, c := in(t)
	cert, key := testCA(t, true)
	leaf, _ := testCA(t, false)

	for name, bad := range map[string]string{
		"not PEM":            "hello",
		"a private key":      cert + key,
		"not an authority":   leaf,
		"two certificates":   cert + cert,
		"nothing pasted":     "",
		"the key on its own": key,
	} {
		to := post(t, f, c, url.Values{"what": {"ownca"}, "pem": {bad}})
		if to.Query().Get("problem") == "" {
			t.Errorf("%s: taken", name)
		}
		if strings.Contains(to.String(), "PRIVATE") {
			t.Errorf("%s: the key came back in the address", name)
		}
	}
	if len(*restarts) != 0 {
		t.Errorf("refusals restarted: %v", *restarts)
	}
	if _, err := ownca.Saved(); err == nil {
		t.Fatal("a refused certificate was saved")
	}
	// A refused form is put back on the page, except what was pasted: a key may be in it.
	back := post(t, f, c, url.Values{"what": {"ownca"}, "pem": {cert + key}})
	if body := get(f, back.RequestURI(), c).Body.String(); !strings.Contains(body, `id="refill"`) || strings.Contains(body, "PRIVATE KEY-----") {
		t.Error("the refused form is not given back, or is with the private key pasted in it")
	}

	to := post(t, f, c, url.Values{"what": {"ownca"}, "pem": {cert}})
	if p := to.Query().Get("problem"); p != "" {
		t.Fatalf("a good authority was refused: %s", p)
	}
	if to.Query().Get("tab") != "network" || to.Query().Get("saved") != "ca-saved" {
		t.Errorf("came back to %s", to)
	}
	if len(*restarts) != 1 {
		t.Errorf("restarts after saving: %v", *restarts)
	}
	a, err := ownca.Saved()
	if err != nil {
		t.Fatal(err)
	}
	body := get(f, "/setup?tab=network&open=ownca", c).Body.String()
	// The subject is the certificate's to say: escaped wherever the page shows it. RFC 2253 writes the
	// name's < as \<, so an unescaped one shows as <b\>.
	for _, want := range []string{"<strong>" + html.EscapeString(a.Subject) + "</strong>", a.SHA384, `value="ownca-remove"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not show %q", want)
		}
	}
	if strings.Contains(body, `<b\>`) {
		t.Error("the subject is written into the page unescaped")
	}

	to = post(t, f, c, url.Values{"what": {"ownca-remove"}})
	if p := to.Query().Get("problem"); p != "" || to.Query().Get("saved") != "ca-removed" {
		t.Errorf("removing: %s", to)
	}
	if _, err := ownca.Saved(); err == nil {
		t.Error("still saved after Remove")
	}
	if len(*restarts) != 2 {
		t.Errorf("restarts after removing: %v", *restarts)
	}
	if body := get(f, "/setup?tab=network", c).Body.String(); strings.Contains(body, `value="ownca-remove"`) {
		t.Error("Remove is offered with nothing saved")
	}
}

// Saving the authority saved already, or removing with none saved, changes nothing, so the daemon is not
// restarted for it, and the page says that nothing changed rather than that it is restarting.
func TestNoChangeToTheAuthorityRestartsNothing(t *testing.T) {
	restarts := ownCATest(t)
	t.Setenv("SSL_CERT_DIR", "")
	f, c := in(t)
	cert, _ := testCA(t, true)
	restarting := []string{tr("web_ownca_done_saved"), tr("web_ownca_done_removed")}
	says := func(to *url.URL, want string) {
		t.Helper()
		body := get(f, to.RequestURI(), c).Body.String()
		if !strings.Contains(body, html.EscapeString(tr(want))) {
			t.Errorf("%s: the page does not say %q", to, tr(want))
		}
		for _, r := range restarting {
			if strings.Contains(body, html.EscapeString(r)) {
				t.Errorf("%s: the page says %q, with nothing restarting", to, r)
			}
		}
	}

	to := post(t, f, c, url.Values{"what": {"ownca-remove"}})
	if p := to.Query().Get("problem"); p != "" || to.Query().Get("saved") != "ca-none" {
		t.Errorf("removing with none saved: %s", to)
	}
	says(to, "web_ownca_done_none")
	if len(*restarts) != 0 {
		t.Errorf("removing with none saved restarted: %v", *restarts)
	}

	if to := post(t, f, c, url.Values{"what": {"ownca"}, "pem": {cert}}); to.Query().Get("problem") != "" {
		t.Fatalf("saving: %s", to)
	}
	if len(*restarts) != 1 {
		t.Fatalf("restarts after saving: %v", *restarts)
	}
	// The restart, which has it trusted.
	if err := ownca.Trust(); err != nil {
		t.Fatal(err)
	}
	to = post(t, f, c, url.Values{"what": {"ownca"}, "pem": {cert}})
	if p := to.Query().Get("problem"); p != "" || to.Query().Get("saved") != "ca-unchanged" {
		t.Errorf("saving the same again: %s", to)
	}
	says(to, "web_ownca_done_unchanged")
	if len(*restarts) != 1 {
		t.Errorf("saving the same again restarted: %v", *restarts)
	}
}

// The authority saved already, but not trusted (the start's ownca.Trust failed), pasted again restarts
// the daemon to trust it, and the page says it is restarting, not that nothing changed.
func TestTheSavedAuthorityNotTrustedRestartsWhenSavedAgain(t *testing.T) {
	restarts := ownCATest(t)
	t.Setenv("SSL_CERT_DIR", "")
	f, c := in(t)
	cert, _ := testCA(t, true)
	if to := post(t, f, c, url.Values{"what": {"ownca"}, "pem": {cert}}); to.Query().Get("saved") != "ca-saved" {
		t.Fatalf("saving: %s", to)
	}
	// No ownca.Trust: the restart's failed, and this process does not trust it.
	to := post(t, f, c, url.Values{"what": {"ownca"}, "pem": {cert}})
	if p := to.Query().Get("problem"); p != "" || to.Query().Get("saved") != "ca-saved" {
		t.Errorf("saving it again, not trusted: %s", to)
	}
	if len(*restarts) != 2 {
		t.Errorf("restarts: %v, want one for each save", *restarts)
	}
}

// A paste too long is refused for being too long, rather than for the form being too big or, cut short
// by the browser, for not being a certificate: the textarea takes well past ownca.MaxPEM, and the form,
// posted where the page posts it, takes whatever the textarea does, even with every character of it sent
// as the most bytes one can be.
func TestAPasteTooLongIsSaidSo(t *testing.T) {
	ownCATest(t)
	f, c := in(t)
	body := get(f, "/setup?tab=network&open=ownca", c).Body.String()
	form := regexp.MustCompile(`<form method="post" action="([^"]*)">\s*<input type="hidden" name="token" value="[^"]*">\s*<input type="hidden" name="what" value="ownca">`).FindStringSubmatch(body)
	textarea := regexp.MustCompile(`<textarea id="ownca"[^>]*maxlength="(\d+)"`).FindStringSubmatch(body)
	if form == nil || textarea == nil {
		t.Fatal("the page has no form for the authority with a textarea, or its textarea has no maxlength")
	}
	if most, _ := strconv.Atoi(textarea[1]); most < 2*ownca.MaxPEM {
		t.Errorf("the textarea takes %d characters, too few past ownca.MaxPEM (%d) to be sure a paste too long is not cut short", most, ownca.MaxPEM)
	}
	for name, paste := range map[string]string{
		"one over": strings.Repeat("/", ownca.MaxPEM+1),
		"as long as the textarea takes, every character three bytes": strings.Repeat("€", ownCAPasteMost),
		"as long as the textarea takes, every character a line":      "-" + strings.Repeat("\r\n", ownCAPasteMost-2) + "-",
	} {
		v := url.Values{"what": {"ownca"}, "pem": {paste}, "token": {c.Value}}
		r := httptest.NewRequest(http.MethodPost, html.UnescapeString(form[1]), strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(c)
		w := httptest.NewRecorder()
		f.serve(w, r)
		if w.Code != http.StatusSeeOther {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
			continue
		}
		to, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		if p := to.Query().Get("problem"); !strings.Contains(p, "longer than one certificate") {
			t.Errorf("%s: %q", name, p)
		}
	}
}

// The card says when the saved authority expires within ownCAWarnWithin, as a warning, and once it has
// expired, as a fault; further off, it says neither.
func TestTheCardSaysWhenTheAuthorityExpires(t *testing.T) {
	ownCATest(t)
	f, c := in(t)
	if err := os.MkdirAll(ownca.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const soon, expired = `<p class="note warn">It expires on `, `<p class="bad">It expired on `
	for _, tc := range []struct {
		name               string
		until              time.Time
		wantSoon, wantGone bool
	}{
		{"in force for long", time.Now().Add(ownCAWarnWithin + 7*24*time.Hour), false, false},
		{"expiring soon", time.Now().Add(ownCAWarnWithin - 7*24*time.Hour), true, false},
		{"expired", time.Now().AddDate(0, 0, -3), false, true},
	} {
		cert, _ := testCAUntil(t, true, tc.until)
		if err := os.WriteFile(filepath.Join(ownca.Dir, "ca.pem"), []byte(cert), 0o644); err != nil {
			t.Fatal(err)
		}
		body := get(f, "/setup?tab=network&open=ownca", c).Body.String()
		if got := strings.Contains(body, soon); got != tc.wantSoon {
			t.Errorf("%s: the warning that it expires soon is there: %v", tc.name, got)
		}
		if got := strings.Contains(body, expired); got != tc.wantGone {
			t.Errorf("%s: the note that it has expired is there: %v", tc.name, got)
		}
	}
}

// Every refusal of ownca.Check has words on the page, in every language the page is written in, with
// what it names (a date, a block's type) kept; a fault of the storage is said as that, with its own words.
func TestEveryOwnCARefusalIsSaidInThePagesLanguage(t *testing.T) {
	details := map[ownca.Refusal]string{
		ownca.RefusedEmpty: "", ownca.RefusedTooLong: "4", ownca.RefusedPrivateKey: "", ownca.RefusedMoreThanOne: "",
		ownca.RefusedNotPEM: "", ownca.RefusedNotCertificate: "PUBLIC KEY", ownca.RefusedUnparsable: "x509: malformed certificate",
		ownca.RefusedNotCA: "", ownca.RefusedNoCertSign: "", ownca.RefusedClockNotSet: "",
		ownca.RefusedExpired: "2025-03-01", ownca.RefusedNotYetValid: "2027-01-31", ownca.RefusedNoBasicConstraints: "",
	}
	if len(ownCARefusals) != len(details) {
		t.Errorf("%d refusals have words, %d are tried here", len(ownCARefusals), len(details))
	}
	// The one after the last there is: a new refusal is added to details and given words.
	if _, ok := ownCARefusals[ownca.RefusedNoBasicConstraints+1]; ok {
		t.Error("a refusal after RefusedNoBasicConstraints has words but is not tried here")
	}
	english := map[ownca.Refusal]string{}
	t.Cleanup(func() { _ = config.Set().Screen().Language("") }) // the tests after this one are in English
	for _, lang := range []string{"en", "ca", "ca-valencia", "es", "fr", "gl", "it", "nl", "ja", "de", "ro", "tr", "pl"} {
		inLanguage(t, lang)
		for why, detail := range details {
			key, ok := ownCARefusals[why]
			if !ok {
				t.Errorf("refusal %d: no words on the page", why)
				continue
			}
			got := ownCAProblem(&ownca.RefusedError{Why: why, Detail: detail})
			switch {
			case got == "" || strings.Contains(got, "%!"):
				t.Errorf("%s/%s: %q", lang, key, got)
			case !strings.Contains(got, detail):
				t.Errorf("%s/%s: %q does not say %q", lang, key, got, detail)
			case lang == "en":
				english[why] = got
			case got == english[why]:
				t.Errorf("%s/%s: still English: %q", lang, key, got)
			}
			if strings.HasSuffix(key, "_s") != (detail != "") {
				t.Errorf("%s: says a detail (%q) or not as the refusal has one", key, detail)
			}
		}
		if got := ownCAProblem(os.ErrPermission); !strings.Contains(got, "permission denied") || got == os.ErrPermission.Error() {
			t.Errorf("%s: a fault of the storage is said as %q", lang, got)
		}
	}
}

// A paste refused on a page in another language is refused in that language.
func TestARefusalIsInThePagesLanguage(t *testing.T) {
	ownCATest(t)
	f, c := in(t)
	if err := config.Set().Screen().Language("de"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = config.Set().Screen().Language("") })
	leaf, _ := testCA(t, false)
	to := post(t, f, c, url.Values{"what": {"ownca"}, "pem": {leaf}})
	if p := to.Query().Get("problem"); p != locale.Text("de", "web_ownca_refused_not_ca") {
		t.Errorf("a server's certificate, on a German page: %q", p)
	}
}

// The restart for a saved or removed authority waits out a call or a camera talk, as a reset does, rather
// than cutting it off; once it ends the daemon restarts.
func TestTheRestartForTheAuthorityWaitsOutACall(t *testing.T) {
	wasAnswered, wasCall := ownCAAnswered, ownCAInCall
	wasWait, wasPoll := update.CallWait, update.CallPoll
	t.Cleanup(func() {
		ownCAAnswered, ownCAInCall = wasAnswered, wasCall
		update.CallWait, update.CallPoll = wasWait, wasPoll
	})
	ownCAAnswered = 0
	update.CallWait, update.CallPoll = time.Second, time.Millisecond
	var busy atomic.Bool
	busy.Store(true)
	ownCAInCall = func() bool { return busy.Load() }
	// A restart another test asked for is not this one's.
	select {
	case <-update.Wanted():
	default:
	}

	restartForOwnCA("certificate authority saved")
	// Held while the call is up.
	select {
	case why := <-update.Wanted():
		t.Fatalf("it restarted (%s) while a call was in progress", why)
	case <-time.After(30 * time.Millisecond):
	}
	// Released once the call ends.
	busy.Store(false)
	select {
	case why := <-update.Wanted():
		if why != "certificate authority saved" {
			t.Errorf("restarted for %q", why)
		}
	case <-time.After(time.Second):
		t.Fatal("it did not restart after the call ended")
	}
}
