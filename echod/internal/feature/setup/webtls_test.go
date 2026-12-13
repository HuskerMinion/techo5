package setup

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/lib/webtls"
)

func httpsTest(t *testing.T) {
	t.Helper()
	dir, k := webtls.Dir, keyed
	t.Cleanup(func() { webtls.Dir, keyed = dir, k })
	webtls.Dir = filepath.Join(t.TempDir(), "web-tls")
	keyed = func() bool { return true }
}

// serverPair is a certificate for the names and its key, as PEM.
func serverPair(t *testing.T, until time.Time, names ...string) (cert, key string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: names[0]},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: until, DNSNames: names,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	kd, _ := x509.MarshalPKCS8PrivateKey(k)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}))
}

// overTLS makes a request look as if it came over TLS.
func overTLS(r *http.Request) { r.TLS = &tls.ConnectionState{} }

// sessionFor is the session c as the browser sends it with r: under the HTTPS cookie's name over TLS,
// as a browser let in over HTTPS holds it (the tests let one session in and use it both ways).
func sessionFor(r *http.Request, c *http.Cookie) *http.Cookie {
	return &http.Cookie{Name: cookieFor(r), Value: c.Value}
}

// postVia is post with the request changed first (where it came from).
func postVia(t *testing.T, f *Feature, c *http.Cookie, via func(*http.Request), v url.Values) *url.URL {
	t.Helper()
	v.Set("token", c.Value)
	r := httptest.NewRequest(http.MethodPost, "/setup/save", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	via(r)
	r.AddCookie(sessionFor(r, c))
	w := httptest.NewRecorder()
	f.serve(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("saving %v: %d", v.Get("what"), w.Code)
	}
	to, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return to
}

func getVia(f *Feature, via func(*http.Request), path string, c *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	via(r)
	r.AddCookie(sessionFor(r, c))
	w := httptest.NewRecorder()
	f.serve(w, r)
	return w
}

func action(f *Feature, name string) *esphome.Action {
	for _, a := range f.Actions() {
		if a.Name == name {
			return a
		}
	}
	return nil
}

func call(t *testing.T, args map[string]any) esphome.Call {
	t.Helper()
	c, err := esphome.NewCall(args)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The Network tab takes a certificate and key, checks them, shows what it may (names, fingerprint,
// expiry) and never the key, and a refusal keeps what was in use and does not give the key back.
func TestHTTPSOnTheNetworkTab(t *testing.T) {
	httpsTest(t)
	f, c := in(t)
	cert, key := serverPair(t, time.Now().AddDate(0, 0, 80), "kitchen.example.test")
	_, other := serverPair(t, time.Now().AddDate(0, 0, 80), "x.example.test")

	if body := getVia(f, overTLS, "/setup?tab=network&open=webtls", c).Body.String(); !strings.Contains(body, `name="chain"`) || !strings.Contains(body, `name="key"`) {
		t.Fatal("the card has no boxes for a certificate and a key")
	}
	for name, v := range map[string]url.Values{
		"mismatch": {"what": {"webtls"}, "chain": {cert}, "key": {other}},
		"garbage":  {"what": {"webtls"}, "chain": {"hello"}, "key": {"world"}},
		"no key":   {"what": {"webtls"}, "chain": {cert}},
		"key only": {"what": {"webtls"}, "chain": {key}, "key": {key}},
	} {
		to := postVia(t, f, c, overTLS, v)
		if to.Query().Get("problem") == "" {
			t.Errorf("%s: taken", name)
		}
		if strings.Contains(to.String(), "PRIVATE") {
			t.Errorf("%s: the key came back in the address", name)
		}
		back := getVia(f, overTLS, to.RequestURI(), c).Body.String()
		if strings.Contains(back, "PRIVATE KEY-----") || strings.Contains(back, key[30:80]) {
			t.Errorf("%s: the page gives the key back", name)
		}
	}
	if _, st := webtls.Load(time.Now()); st.State != webtls.StateNone {
		t.Fatalf("a refused pair was kept: %+v", st)
	}

	to := postVia(t, f, c, overTLS, url.Values{"what": {"webtls"}, "chain": {cert}, "key": {key}})
	if p := to.Query().Get("problem"); p != "" {
		t.Fatalf("a good pair was refused: %s", p)
	}
	if to.Query().Get("tab") != "network" || to.Query().Get("saved") != "https-saved" {
		t.Errorf("came back to %s", to)
	}
	if web.HTTPSCert() == nil {
		t.Error("the web port is not given the certificate")
	}
	body := getVia(f, overTLS, "/setup?tab=network&open=webtls", c).Body.String()
	for _, want := range []string{"kitchen.example.test", `value="webtls-off"`, `value="webtls-remove"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the card does not show %q", want)
		}
	}
	if strings.Contains(body, "PRIVATE KEY") || strings.Contains(body, key[40:90]) {
		t.Error("the page shows the key")
	}
	if fi, err := os.Stat(filepath.Join(webtls.Dir, "pair.pem")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the pair file: %v %v", fi, err)
	}

	// Off keeps it and goes back to plain HTTP at once; on brings it back; remove forgets it.
	postVia(t, f, c, overTLS, url.Values{"what": {"webtls-off"}})
	if web.HTTPSCert() != nil {
		t.Error("still served over TLS after the switch was turned off")
	}
	if _, st := webtls.Load(time.Now()); st.State != webtls.StateOff {
		t.Errorf("after off: %+v", st)
	}
	postVia(t, f, c, overTLS, url.Values{"what": {"webtls-on"}})
	if web.HTTPSCert() == nil {
		t.Error("not served after the switch was turned on")
	}
	postVia(t, f, c, overTLS, url.Values{"what": {"webtls-remove"}})
	if web.HTTPSCert() != nil {
		t.Error("served after the certificate was removed")
	}
	if _, err := os.Stat(filepath.Join(webtls.Dir, "pair.pem")); err == nil {
		t.Error("the pair is still on the device after a removal")
	}
}

// Home Assistant's action sets and renews the pair with no page open; a renewal replaces the old pair, a
// refused one keeps it, and removal and the switch work from there too.
func TestHTTPSActionRenewsFromHomeAssistant(t *testing.T) {
	httpsTest(t)
	f := build()
	f.refreshHTTPS()
	set := action(f, "setup_https_certificate")
	if set == nil || action(f, "setup_https_remove") == nil {
		t.Fatal("the actions are not offered")
	}
	cert, key := serverPair(t, time.Now().AddDate(0, 0, 60), "kitchen.example.test")
	if _, err := set.Run(call(t, map[string]any{"certificate": cert, "key": key})); err != nil {
		t.Fatal(err)
	}
	if web.HTTPSCert() == nil || f.https.state.Get() == "no certificate" || !f.https.sw.Get() {
		t.Errorf("not on after the action: %q switch %v", f.https.state.Get(), f.https.sw.Get())
	}
	first := f.https.state.Get()

	// A refused renewal says why, reveals nothing, and leaves the pair in use.
	_, other := serverPair(t, time.Now().AddDate(0, 0, 90), "kitchen.example.test")
	cert2, key2 := serverPair(t, time.Now().AddDate(0, 0, 90), "kitchen.example.test")
	_, err := set.Run(call(t, map[string]any{"certificate": cert2, "key": other}))
	if err == nil || strings.Contains(err.Error(), "PRIVATE") {
		t.Errorf("a mismatched renewal: %v", err)
	}
	if f.https.state.Get() != first {
		t.Error("a refused renewal changed what is in use")
	}
	res, err := set.Run(call(t, map[string]any{"certificate": cert2, "key": key2}))
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := res.(map[string]any); m == nil || m["changed"] != true || strings.Contains(m["expires"].(string), "PRIVATE") {
		t.Errorf("answer %v", res)
	}
	if f.https.state.Get() == first {
		t.Error("the renewal's date is not shown")
	}

	// The switch off works, always; on without a pair does not turn on.
	f.https.sw.OnCommand(false)
	if web.HTTPSCert() != nil || f.https.sw.Get() {
		t.Error("the switch did not turn it off")
	}
	f.https.sw.OnCommand(true)
	if web.HTTPSCert() == nil {
		t.Error("the switch did not turn it back on")
	}
	if _, err := action(f, "setup_https_remove").Run(esphome.Call{}); err != nil {
		t.Fatal(err)
	}
	if web.HTTPSCert() != nil || f.https.state.Get() != "no certificate" {
		t.Errorf("after removal: %q", f.https.state.Get())
	}
	f.https.sw.OnCommand(true)
	if f.https.sw.Get() {
		t.Error("on with no certificate turned on")
	}
}

// The action carries a private key, so it is refused on a link with no key of its own.
func TestHTTPSActionNeedsAKeyedLink(t *testing.T) {
	httpsTest(t)
	keyed = func() bool { return false }
	f := build()
	cert, key := serverPair(t, time.Now().AddDate(0, 0, 60), "kitchen.example.test")
	if _, err := action(f, "setup_https_certificate").Run(call(t, map[string]any{"certificate": cert, "key": key})); err == nil {
		t.Error("taken over an unencrypted link")
	}
	if _, st := webtls.Load(time.Now()); st.State != webtls.StateNone {
		t.Errorf("kept: %+v", st)
	}
}

// An expired certificate falls back to plain HTTP with a state that says so, whatever was set.
func TestHTTPSExpiredFallsBackAndSays(t *testing.T) {
	httpsTest(t)
	f := build()
	cert, key := serverPair(t, time.Now().Add(2*time.Second), "kitchen.example.test")
	if _, _, err := webtls.Save(cert, key, time.Now()); err != nil {
		t.Fatal(err)
	}
	if web.HTTPSCert() == nil {
		t.Fatal("not served while valid")
	}
	time.Sleep(2500 * time.Millisecond)
	if web.HTTPSCert() != nil {
		t.Error("served after it expired")
	}
	f.refreshHTTPS()
	if got := f.https.state.Get(); !strings.Contains(got, "expired") || !strings.Contains(got, "plain HTTP") {
		t.Errorf("state %q", got)
	}
}

// A private key is taken only over TLS, by one of the device's own tailnet addresses, or from the
// device itself. Over plain HTTP from the home network the form is not drawn, a post is refused without
// the key being read or repeated, and the rest of the card still works.
func TestHTTPSKeyIsNotTakenOverPlainHTTP(t *testing.T) {
	httpsTest(t)
	oldAddrs, oldGuard := web.TailnetAddrs, web.Guarded
	web.TailnetAddrs = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("100.64.0.9")} }
	web.Guarded = func(netip.Addr) bool { return true }
	t.Cleanup(func() { web.TailnetAddrs, web.Guarded = oldAddrs, oldGuard })
	f, c := in(t)
	cert, key := serverPair(t, time.Now().AddDate(0, 0, 80), "kitchen.example.test")

	reach := func(remote, local string) func(*http.Request) {
		return func(r *http.Request) {
			r.RemoteAddr = remote
			la := &net.TCPAddr{IP: net.ParseIP(local), Port: 8181}
			*r = *r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(la)))
		}
	}
	lan := reach("192.0.2.7:4000", "192.0.2.50")
	for name, c2 := range map[string]struct {
		via func(*http.Request)
		ok  bool
	}{
		"LAN, plain HTTP":          {lan, false},
		"no address at all":        {func(*http.Request) {}, false},
		"a header says loopback":   {func(r *http.Request) { lan(r); r.Header.Set("X-Forwarded-For", "127.0.0.1") }, false},
		"loopback source, LAN dst": {reach("127.0.0.1:4000", "192.0.2.50"), false},
		"TLS":                      {func(r *http.Request) { lan(r); overTLS(r) }, true},
		"tailnet address reached":  {reach("100.64.0.2:4000", "100.64.0.9"), true},
		"tailnet source, LAN dst":  {reach("100.64.0.2:4000", "192.0.2.50"), false},
		"loopback":                 {reach("127.0.0.1:4000", "127.0.0.1"), true},
		"loopback via a proxy (XFF)": {func(r *http.Request) {
			reach("127.0.0.1:4000", "127.0.0.1")(r)
			r.Header.Set("X-Forwarded-For", "192.0.2.7")
		}, false},
		"loopback via a proxy (Real-IP)": {func(r *http.Request) { reach("127.0.0.1:4000", "127.0.0.1")(r); r.Header.Set("X-Real-IP", "192.0.2.7") }, false},
		"loopback via a proxy (Forwarded)": {func(r *http.Request) {
			reach("127.0.0.1:4000", "127.0.0.1")(r)
			r.Header.Set("Forwarded", "for=192.0.2.7")
		}, false},
	} {
		page := getVia(f, c2.via, "/setup?tab=network&open=webtls", c).Body.String()
		if has := strings.Contains(page, `name="key"`); has != c2.ok {
			t.Errorf("%s: the form is drawn: %v, want %v", name, has, c2.ok)
		}
		if !c2.ok && !strings.Contains(page, tr("web_https_paste_plain")[:30]) {
			t.Errorf("%s: no line saying where to paste it", name)
		}
	}
	for name, c2 := range map[string]struct {
		via func(*http.Request)
		ok  bool
	}{
		"LAN, plain HTTP": {lan, false},
		"TLS":             {func(r *http.Request) { lan(r); overTLS(r) }, true},
		"tailnet":         {reach("100.64.0.2:4000", "100.64.0.9"), true},
		"loopback":        {reach("127.0.0.1:4000", "127.0.0.1"), true},
	} {
		webtls.Remove()
		to := postVia(t, f, c, c2.via, url.Values{"what": {"webtls"}, "chain": {cert}, "key": {key}})
		_, st := webtls.Load(time.Now())
		if c2.ok && (to.Query().Get("problem") != "" || st.State != webtls.StateOn) {
			t.Errorf("%s: refused (%s) or not kept (%v)", name, to.Query().Get("problem"), st.State)
		}
		if !c2.ok {
			if to.Query().Get("problem") == "" || st.State != webtls.StateNone {
				t.Errorf("%s: taken (%v)", name, st.State)
			}
			if strings.Contains(to.String(), "PRIVATE") || strings.Contains(to.String(), key[40:80]) {
				t.Errorf("%s: the key came back in the address", name)
			}
		}
	}
	// What the card does without a key still works over plain HTTP: off, on, remove.
	post(t, f, c, url.Values{"what": {"webtls"}})
	webtls.Save(cert, key, time.Now())
	if body := getVia(f, lan, "/setup?tab=network&open=webtls", c).Body.String(); !strings.Contains(body, `value="webtls-off"`) || !strings.Contains(body, `value="webtls-remove"`) {
		t.Error("off and remove are not on the card over plain HTTP")
	}
	post(t, f, c, url.Values{"what": {"webtls-off"}})
	if _, st := webtls.Load(time.Now()); st.State != webtls.StateOff {
		t.Errorf("off over plain HTTP: %v", st.State)
	}
}

// The sensor and the card say when HTTPS is on but the TLS port is not serving, and the page stays
// plain HTTP meanwhile.
func TestHTTPSStateSaysWhenThePortIsNotServing(t *testing.T) {
	httpsTest(t)
	f := build()
	cert, key := serverPair(t, time.Now().AddDate(0, 0, 80), "kitchen.example.test")
	if _, _, err := webtls.Save(cert, key, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ problem, want string }{
		{web.TLSPortInUse, "port 8443 is in use"}, {web.TLSFirewall, "firewall could not open port 8443"},
	} {
		web.SetTLSProblemForTest(c.problem)
		f.refreshHTTPS()
		if got := f.https.state.Get(); !strings.Contains(got, c.want) || !strings.Contains(got, "plain HTTP") {
			t.Errorf("%s: sensor %q", c.problem, got)
		}
	}
	web.SetTLSProblemForTest("")
	t.Cleanup(func() { web.SetTLSProblemForTest("") })
	f.refreshHTTPS()
	if got := f.https.state.Get(); !strings.HasPrefix(got, "on, expires") {
		t.Errorf("sensor %q", got)
	}
}

// HTTPS turned off or removed over the TLS port sends the browser to the plain web port of the host it
// asked for, since the TLS port closes; a Host that is not a plain name or address keeps the relative
// redirect, and so does the same over plain HTTP.
func TestHTTPSOffOverTLSGoesToThePlainPort(t *testing.T) {
	httpsTest(t)
	f, c := in(t)
	cert, key := serverPair(t, time.Now().AddDate(0, 0, 80), "kitchen.example.test")
	host := func(h string) func(*http.Request) {
		return func(r *http.Request) { overTLS(r); r.Host = h }
	}
	plain := ":" + strconv.Itoa(web.Port)
	for _, tc := range []struct {
		what, host, want string
	}{
		{"webtls-off", "kitchen.example.test:8443", "http://kitchen.example.test" + plain},
		{"webtls-remove", "kitchen.example.test:8443", "http://kitchen.example.test" + plain},
		{"webtls-off", "192.0.2.50:8443", "http://192.0.2.50" + plain},
		{"webtls-off", "[2001:db8::5]:8443", "http://[2001:db8::5]" + plain},
		{"webtls-off", "kitchen.example.test", "http://kitchen.example.test" + plain},
		{"webtls-off", "evil.test/x", ""},
		{"webtls-off", "a b:8443", ""},
		{"webtls-off", "", ""},
	} {
		if _, _, err := webtls.Save(cert, key, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := webtls.SetEnabled(true); err != nil {
			t.Fatal(err)
		}
		to := postVia(t, f, c, host(tc.host), url.Values{"what": {tc.what}})
		at := to.Scheme + "://" + to.Host
		if to.Scheme == "" && to.Host == "" {
			at = "" // a relative redirect: no host taken from the request
		}
		if at != tc.want || to.Path != "/setup" || to.Query().Get("tab") != "network" || to.Query().Get("saved") == "" {
			t.Errorf("%s with Host %q: sent to %s", tc.what, tc.host, to)
		}
	}
	// Over plain HTTP the relative redirect stays.
	webtls.Save(cert, key, time.Now())
	webtls.SetEnabled(true)
	to := postVia(t, f, c, func(*http.Request) {}, url.Values{"what": {"webtls-off"}})
	if to.Host != "" || to.Scheme != "" {
		t.Errorf("over plain HTTP: sent to %s", to)
	}
}
