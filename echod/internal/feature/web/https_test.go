package web

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func init() {
	doorOn = func() bool { return false }
	doorOutput = func(string, ...string) (string, error) { return "", io.ErrClosedPipe }
} // the tests never change the firewall they run on

// leafForIP is a certificate whose name is an address.
func leafForIP(t *testing.T, ip string) (*tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: ip},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IPAddresses: []net.IP{net.ParseIP(ip)}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

// leafFor is a certificate for the names, made for the tests, and the pool that trusts it.
func leafFor(t *testing.T, names ...string) (*tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: names[0]},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		DNSNames: names, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

func withCert(t *testing.T, c *tls.Certificate) {
	t.Helper()
	old := HTTPSCert
	HTTPSCert = func() *tls.Certificate { return c }
	tlsState.set(true, "") // the port is serving behind an open door
	t.Cleanup(func() { HTTPSCert = old; tlsState.set(false, "") })
}

func plainServe() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "plain "+r.URL.Path) })
}

func get(h http.Handler, method, host, target string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.Host = host
	r.RemoteAddr = "192.0.2.7:4000"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// A certificate in force sends the setup page's paths to HTTPS, and nothing else: the announcements,
// the cameras and the screenshot stay as they are for the devices and Home Assistant that use them.
func TestSetupPathsRedirectAndOthersDoNot(t *testing.T) {
	c, _ := leafFor(t, "kitchen.example.test")
	withCert(t, c)
	h := httpsRedirect(plainServe())

	for _, p := range []string{"/setup", "/setup/", "/setup/save?x=1", "/setup/wait?tab=network"} {
		w := get(h, "GET", "kitchen.example.test:8181", p)
		if w.Code != http.StatusTemporaryRedirect {
			t.Errorf("%s: %d, want a 307", p, w.Code)
			continue
		}
		if want := "https://kitchen.example.test:8443" + p; w.Header().Get("Location") != want {
			t.Errorf("%s: sent to %q, want %q", p, w.Header().Get("Location"), want)
		}
	}
	for _, p := range []string{"/", "/announce", "/camera.jpg", "/camera.mjpg", "/screen.png", "/setup-not", "/onvif/device_service", "/dlna/device.xml"} {
		for _, m := range []string{"GET", "POST"} {
			if w := get(h, m, "kitchen.example.test:8181", p); w.Code != 200 || !strings.HasPrefix(w.Body.String(), "plain ") {
				t.Errorf("%s %s: %d %q, want it served as before", m, p, w.Code, w.Body.String())
			}
		}
	}
	// A POST to a setup path is redirected as well, with a code that is never cached.
	if w := get(h, "POST", "kitchen.example.test:8181", "/setup/save"); w.Code != http.StatusTemporaryRedirect {
		t.Errorf("POST /setup/save: %d", w.Code)
	}
}

// A request is redirected only to the host it asked for, and only when the certificate covers that host
// (an exact name, an address among its names, or a wildcard match). Anything else is served plain.
func TestRedirectOnlyToACoveredHost(t *testing.T) {
	c, _ := leafFor(t, "kitchen.example.test", "*.lan.example.test")
	withCert(t, c)
	h := httpsRedirect(plainServe())
	for host, want := range map[string]string{
		"kitchen.example.test:8181": "https://kitchen.example.test:8443/setup", // covered name
		"den.lan.example.test":      "https://den.lan.example.test:8443/setup", // wildcard match, the same host
		"198.51.100.4:8181":         "",                                        // an address a DNS-only certificate lacks
		"evil.example.net":          "",                                        // a name it does not cover
		"a.b.lan.example.test":      "",                                        // a wildcard covers one label
		"":                          "",
	} {
		w := get(h, "GET", host, "/setup")
		got := w.Header().Get("Location")
		if got != want || (want == "") != (w.Code == 200) {
			t.Errorf("Host %q: %d sent to %q, want %q", host, w.Code, got, want)
		}
	}
	// A certificate with an address among its names covers that address.
	ipc, _ := leafForIP(t, "198.51.100.4")
	withCert(t, ipc)
	if w := get(h, "GET", "198.51.100.4:8181", "/setup"); w.Header().Get("Location") != "https://198.51.100.4:8443/setup" {
		t.Errorf("an address in the certificate: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := get(h, "GET", "198.51.100.5:8181", "/setup"); w.Code != 200 {
		t.Errorf("another address: %d", w.Code)
	}
}

// Without a certificate in force (none, expired, switched off: all of them nil here) nothing is
// redirected: the page is as it has always been.
func TestNoCertificateNoRedirect(t *testing.T) {
	withCert(t, nil)
	if w := get(httpsRedirect(plainServe()), "GET", "kitchen.example.test", "/setup"); w.Code != 200 || w.Body.String() != "plain /setup" {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
	// And the fallback is at once: the redirect is decided at each request, not once.
	c, _ := leafFor(t, "kitchen.example.test")
	cur := c
	tlsState.set(true, "")
	defer tlsState.set(false, "")
	old := HTTPSCert
	HTTPSCert = func() *tls.Certificate { return cur }
	defer func() { HTTPSCert = old }()
	h := httpsRedirect(plainServe())
	if w := get(h, "GET", "kitchen.example.test", "/setup"); w.Code != http.StatusTemporaryRedirect {
		t.Fatalf("with one: %d", w.Code)
	}
	cur = nil
	if w := get(h, "GET", "kitchen.example.test", "/setup"); w.Code != 200 {
		t.Errorf("after it expired: %d", w.Code)
	}
}

// A request that arrived over TLS is not redirected again, and one from away over the tailnet is not
// sent to a port that is not open to it.
func TestNoLoopAndNoRedirectOverTheTailnet(t *testing.T) {
	c, _ := leafFor(t, "kitchen.example.test")
	withCert(t, c)
	h := httpsRedirect(plainServe())
	r := httptest.NewRequest("GET", "https://kitchen.example.test:8443/setup", nil)
	r.TLS = &tls.ConnectionState{}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("over TLS: %d", w.Code)
	}

	oldUp, oldNets := TailscaleUp, LocalNets
	TailscaleUp = func() bool { return true }
	LocalNets = func() (bool, []netip.Prefix) { return true, nil }
	defer func() { TailscaleUp, LocalNets = oldUp, oldNets }()
	r = httptest.NewRequest("GET", "/setup", nil)
	r.RemoteAddr = "100.64.1.2:5000"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("over the tailnet: %d", w.Code)
	}
}

// The TLS port serves the pages with the certificate, at TLS 1.2 and up, and is closed again when the
// certificate is no longer in force.
func TestTLSPortServesAndFallsBack(t *testing.T) {
	c, pool := leafFor(t, "kitchen.example.test")
	var cur atomic.Pointer[tls.Certificate]
	cur.Store(c)
	old := HTTPSCert
	HTTPSCert = func() *tls.Certificate { return cur.Load() }
	defer func() { HTTPSCert = old }()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &Feature{poke: make(chan struct{}, 1), listenTLS: func() (net.Listener, error) { return ln, nil }}
	mux := http.NewServeMux()
	mux.HandleFunc("/setup", func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil {
			t.Error("no TLS on the request")
		}
		_, _ = io.WriteString(w, "secure")
	})
	f.serveTLS(true, mux, f.tlsListener)
	if f.tlsSrv == nil {
		t.Fatal("the TLS server is not open with a certificate in force")
	}
	defer f.closeTLS()

	client := func(max uint16) *http.Client {
		return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs: pool, ServerName: "kitchen.example.test", MaxVersion: max}}}
	}
	resp, err := client(0).Get("https://" + ln.Addr().String() + "/setup")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "secure" || resp.TLS.Version < tls.VersionTLS12 {
		t.Errorf("served %q over %x", b, resp.TLS.Version)
	}
	// TLS 1.1 and below are refused.
	if _, err := client(tls.VersionTLS11).Get("https://" + ln.Addr().String() + "/setup"); err == nil {
		t.Error("TLS 1.1 was accepted")
	}
	// Expired: the next look closes it, and the port is free again; so is it while the page is shut.
	cur.Store(nil)
	f.serveTLS(true, mux, f.tlsListener)
	if f.tlsSrv != nil {
		t.Error("the TLS server stayed open without a certificate")
	}
	if _, err := client(0).Get("https://" + ln.Addr().String() + "/setup"); err == nil {
		t.Error("answered over TLS after the certificate was gone")
	}
	cur.Store(c)
	f.serveTLS(false, mux, f.tlsListener) // nothing switched on: not opened (and its listener is closed above)
	if f.tlsSrv != nil {
		t.Error("opened while no page is on")
	}
}

// A certificate that cannot be handed out refuses the handshake rather than serving a wrong one.
func TestHandshakeWithoutCertificateFails(t *testing.T) {
	old := HTTPSCert
	HTTPSCert = func() *tls.Certificate { return nil }
	defer func() { HTTPSCert = old }()
	if _, err := tlsConfig().GetCertificate(nil); err == nil {
		t.Error("a certificate was given with none in force")
	}
	if tlsConfig().MinVersion != tls.VersionTLS12 {
		t.Error("TLS below 1.2 is allowed")
	}
}

// The run loop wires the redirect in front of the pages, and the plain port keeps serving the rest.
func TestRunLoopRedirectsOnlySetupPaths(t *testing.T) {
	c, _ := leafFor(t, "kitchen.example.test")
	withCert(t, c)
	f := &Feature{poke: make(chan struct{}, 1), pages: []page{
		{path: "/setup", open: func() bool { return true }, h: func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "page") }},
		{path: "/announce", open: func() bool { return true }, h: func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "heard") }},
	}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.listenTLS = func() (net.Listener, error) { return tlsLn, nil }
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); _ = f.run(ctx, func() (net.Listener, error) { return ln, nil }) }()
	defer func() { cancel(); <-ended }()

	nofollow := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var resp *http.Response
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequest("GET", "http://"+ln.Addr().String()+"/setup", nil)
		req.Host = "kitchen.example.test:8181"
		if resp, err = nofollow.Do(req); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil || resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("/setup on the plain port: %v %v", resp, err)
	}
	resp.Body.Close()
	resp, err = nofollow.Get("http://" + ln.Addr().String() + "/announce")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "heard" {
		t.Errorf("/announce on the plain port: %d %q", resp.StatusCode, b)
	}
}

// The firewall for the TLS port is opened with the listener and shut with it, for IPv4 and IPv6, in a
// chain of its own, and what a daemon that went down left is cleared as it opens.
func TestTLSPortFirewallFollowsTheListener(t *testing.T) {
	oldRun, oldOn := doorRun, doorOn
	defer func() { doorRun, doorOn = oldRun, oldOn }()
	doorOn = func() bool { return true }
	var calls []string
	has := map[string]bool{} // rules and jumps "present", for -C
	doorRun = func(tool string, args ...string) error {
		line := tool + " " + strings.Join(args, " ")
		calls = append(calls, line)
		key := tool + " " + strings.Join(args[1:], " ")
		switch args[0] {
		case "-C":
			if has[key] {
				return nil
			}
			return http.ErrNotSupported
		case "-A":
			has[tool+" "+strings.Join(append([]string{args[1]}, args[2:]...), " ")] = true
		case "-I":
			has[tool+" INPUT -i wlan0 -j TECHO5-WEBTLS"] = true
		case "-F":
			for k := range has {
				if strings.HasPrefix(k, tool+" TECHO5-WEBTLS ") {
					delete(has, k)
				}
			}
		case "-D":
			if !has[key] {
				return http.ErrNotSupported
			}
			delete(has, key)
		}
		return nil
	}
	c, _ := leafFor(t, "kitchen.example.test")
	var cur atomic.Pointer[tls.Certificate]
	cur.Store(c)
	old := HTTPSCert
	HTTPSCert = func() *tls.Certificate { return cur.Load() }
	defer func() { HTTPSCert = old }()
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	f := &Feature{poke: make(chan struct{}, 1), listenTLS: func() (net.Listener, error) { return ln, nil }}
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	all := strings.Join(calls, "\n")
	for _, tool := range []string{"iptables-legacy", "ip6tables-legacy"} {
		for _, want := range []string{
			tool + " -w -N TECHO5-WEBTLS" /* never: -w is added by the real runner */, tool + " -A TECHO5-WEBTLS -p tcp --dport 8443 -j ACCEPT",
			tool + " -I INPUT 1 -i wlan0 -j TECHO5-WEBTLS",
		} {
			want = strings.Replace(want, " -w", "", 1)
			if !strings.Contains(all, want) {
				t.Errorf("open: no %q in\n%s", want, all)
			}
		}
	}
	// Again while it is up: nothing added twice.
	before := len(has)
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	if len(has) != before {
		t.Errorf("a second look changed the rules: %d to %d", before, len(has))
	}
	// Closed with the listener: the jump, the rule and the chain go.
	cur.Store(nil)
	calls = nil
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	all = strings.Join(calls, "\n")
	for _, tool := range []string{"iptables-legacy", "ip6tables-legacy"} {
		for _, want := range []string{tool + " -D INPUT -i wlan0 -j TECHO5-WEBTLS", tool + " -F TECHO5-WEBTLS", tool + " -X TECHO5-WEBTLS"} {
			if !strings.Contains(all, want) {
				t.Errorf("close: no %q in\n%s", want, all)
			}
		}
	}
	if len(has) != 0 {
		t.Errorf("rules left open: %v", has)
	}
}

// With the page kept to the tailnet and the device on one, the home network's request for a setup path
// is a 404 on both ports, before any redirect: it never learns the certificate's names from a Location.
func TestTailnetOnlyAnswersBeforeTheRedirect(t *testing.T) {
	c, _ := leafFor(t, "kitchen.example.test")
	withCert(t, c)
	tailnetOnlyEnv(t, true, true, "100.64.0.9")

	lan := func(h http.Handler, tlsPort bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/setup", nil)
		r.Host = "kitchen.example.test"
		r.RemoteAddr = "192.0.2.7:4000"
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(&net.TCPAddr{IP: net.ParseIP("192.0.2.50"), Port: 8181})))
		if tlsPort {
			r.TLS = &tls.ConnectionState{}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	// The chain as run() builds it for the plain port, and the TLS port's.
	for name, w := range map[string]*httptest.ResponseRecorder{
		"8181": lan(tailnetGate(httpsRedirect(plainServe())), false),
		"8443": lan(tailnetGate(plainServe()), true),
	} {
		if w.Code != http.StatusNotFound || w.Header().Get("Location") != "" {
			t.Errorf("%s: %d, Location %q; want a 404 with none", name, w.Code, w.Header().Get("Location"))
		}
	}
	// Over the tailnet's own address the page is reached (no redirect either: it is encrypted already).
	r := httptest.NewRequest("GET", "/setup", nil)
	r.RemoteAddr = "100.64.0.2:4000"
	r.Host = "100.64.0.9:8181" // by address, as the tailnet-only page is reached
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(&net.TCPAddr{IP: net.ParseIP("100.64.0.9"), Port: 8181})))
	w := httptest.NewRecorder()
	tailnetGate(httpsRedirect(plainServe())).ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("over the tailnet: %d", w.Code)
	}
}

// The redirect is sent only while the TLS port is really serving behind an open door: a port an add-on
// holds or a firewall that could not be changed leaves the page plain HTTP, and says why.
func TestNoRedirectUnlessTheTLSPortIsReallyThere(t *testing.T) {
	c, _ := leafFor(t, "kitchen.example.test")
	old := HTTPSCert
	HTTPSCert = func() *tls.Certificate { return c }
	oldRun, oldOn := doorRun, doorOn
	defer func() { HTTPSCert, doorRun, doorOn = old, oldRun, oldOn; tlsState.set(false, "") }()
	h := httpsRedirect(plainServe())
	code := func() int { return get(h, "GET", "kitchen.example.test", "/setup").Code }

	// The port cannot be bound (an add-on has it).
	f := &Feature{poke: make(chan struct{}, 1), listenTLS: func() (net.Listener, error) { return nil, io.ErrClosedPipe }}
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	if code() != 200 || TLSProblem() != TLSPortInUse {
		t.Errorf("bind failure: %d, problem %q", code(), TLSProblem())
	}

	// The firewall cannot be changed (no iptables-legacy).
	doorOn = func() bool { return true }
	doorRun = func(tool string, args ...string) error { return io.ErrClosedPipe }
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	f = &Feature{poke: make(chan struct{}, 1), listenTLS: func() (net.Listener, error) { return ln, nil }}
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	if code() != 200 || TLSProblem() != TLSFirewall {
		t.Errorf("door failure: %d, problem %q", code(), TLSProblem())
	}
	f.closeTLS()

	// Both fine: redirected, no problem.
	doorRun = func(string, ...string) error { return nil }
	ln, _ = net.Listen("tcp", "127.0.0.1:0")
	f = &Feature{poke: make(chan struct{}, 1), listenTLS: func() (net.Listener, error) { return ln, nil }}
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	if code() != http.StatusTemporaryRedirect || TLSProblem() != "" {
		t.Errorf("both fine: %d, problem %q", code(), TLSProblem())
	}
	// Closed again: not redirected.
	f.closeTLS()
	if code() != 200 {
		t.Errorf("after close: %d", code())
	}
	// A door that fails later (the listener is up) stops the redirect at the next look.
	ln, _ = net.Listen("tcp", "127.0.0.1:0")
	f = &Feature{poke: make(chan struct{}, 1), listenTLS: func() (net.Listener, error) { return ln, nil }}
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	doorRun = func(string, ...string) error { return io.ErrClosedPipe }
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	if code() != 200 || TLSProblem() != TLSFirewall {
		t.Errorf("door lost: %d %q", code(), TLSProblem())
	}
	f.closeTLS()
}

// A door left open by a daemon that went down is shut at the first look with nothing to serve, once.
func TestLeftOverDoorIsShutAtStart(t *testing.T) {
	oldRun, oldOn := doorRun, doorOn
	defer func() { doorRun, doorOn = oldRun, oldOn }()
	doorOn = func() bool { return true }
	old := HTTPSCert
	HTTPSCert = func() *tls.Certificate { return nil }
	defer func() { HTTPSCert = old }()
	var calls []string
	doorRun = func(tool string, args ...string) error {
		calls = append(calls, tool+" "+strings.Join(args, " "))
		return nil
	}
	f := &Feature{poke: make(chan struct{}, 1)}
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	all := strings.Join(calls, "\n")
	for _, tool := range doorTools {
		for _, want := range []string{tool + " -D INPUT -i wlan0 -j TECHO5-WEBTLS", tool + " -F TECHO5-WEBTLS", tool + " -X TECHO5-WEBTLS"} {
			if !strings.Contains(all, want) {
				t.Errorf("no %q at start", want)
			}
		}
	}
	n := len(calls)
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	if len(calls) != n {
		t.Error("the shut door is shut again at every look")
	}
}

// The TLS server's error lines are logged once a minute with a count, never one for each connection.
func TestTLSErrorLogIsRateLimited(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	var logged []string
	l := &rateLogged{every: time.Minute, now: func() time.Time { return now }}
	l.out = func(msg string, n int) { logged = append(logged, msg) }
	for i := 0; i < 1000; i++ {
		l.Write([]byte("http: TLS handshake error from 192.0.2.7: EOF\n"))
	}
	if len(logged) != 1 {
		t.Fatalf("%d lines for 1000 errors in one minute", len(logged))
	}
	now = now.Add(61 * time.Second)
	l.Write([]byte("http: TLS handshake error\n"))
	if len(logged) != 2 || l.suppressed != 0 {
		t.Errorf("after a minute: %d lines, %d left out", len(logged), l.suppressed)
	}
}

// fakeTables is a little iptables: INPUT's rules and the guard chain's, per tool, enough of the commands
// the doors use. failA names an "-A" spec (as a joined string) that is to fail.
type fakeTables struct {
	input  map[string][]string // tool -> "-A INPUT ..." lines
	chains map[string][]string // tool+" "+chain -> rule specs
	failA  string
	failS  bool // iptables -S fails, as with the xtables lock held
	calls  []string
}

func newFakeTables() *fakeTables {
	return &fakeTables{input: map[string][]string{}, chains: map[string][]string{}}
}

func (f *fakeTables) install(t *testing.T) {
	oldRun, oldOut := doorRun, doorOutput
	t.Cleanup(func() { doorRun, doorOutput = oldRun, oldOut })
	doorRun = func(tool string, args ...string) error {
		f.calls = append(f.calls, tool+" "+strings.Join(args, " "))
		spec := strings.Join(args[1:], " ")
		switch args[0] {
		case "-N":
			if _, ok := f.chains[tool+" "+args[1]]; ok {
				return io.ErrClosedPipe
			}
			f.chains[tool+" "+args[1]] = []string{}
		case "-F":
			if _, ok := f.chains[tool+" "+args[1]]; ok {
				f.chains[tool+" "+args[1]] = []string{}
			}
		case "-X":
			delete(f.chains, tool+" "+args[1])
		case "-L":
			if _, ok := f.chains[tool+" "+args[1]]; !ok {
				return io.ErrClosedPipe
			}
		case "-A":
			if f.failA != "" && strings.Contains(spec, f.failA) {
				return io.ErrClosedPipe
			}
			if args[1] == "INPUT" {
				f.input[tool] = append(f.input[tool], "-A INPUT "+strings.Join(args[2:], " "))
			} else {
				f.chains[tool+" "+args[1]] = append(f.chains[tool+" "+args[1]], strings.Join(args[2:], " "))
			}
		case "-I": // -I INPUT <n> spec
			n := 0
			fmt.Sscan(args[2], &n)
			r := "-A INPUT " + strings.Join(args[3:], " ")
			in := f.input[tool]
			if n < 1 || n > len(in)+1 {
				n = len(in) + 1
			}
			f.input[tool] = append(in[:n-1:n-1], append([]string{r}, in[n-1:]...)...)
		case "-C":
			if args[1] == "INPUT" {
				for _, r := range f.input[tool] {
					if r == "-A INPUT "+strings.Join(args[2:], " ") {
						return nil
					}
				}
			} else if rs, ok := f.chains[tool+" "+args[1]]; ok {
				for _, r := range rs {
					if r == strings.Join(args[2:], " ") {
						return nil
					}
				}
			}
			return io.ErrClosedPipe
		case "-D":
			if args[1] != "INPUT" {
				return io.ErrClosedPipe
			}
			in := f.input[tool]
			if n := 0; len(args) == 3 && func() bool { _, err := fmt.Sscan(args[2], &n); return err == nil }() {
				if n < 1 || n > len(in) {
					return io.ErrClosedPipe
				}
				f.input[tool] = append(in[:n-1:n-1], in[n:]...)
				return nil
			}
			want := "-A INPUT " + strings.Join(args[2:], " ")
			for i, r := range in {
				if r == want {
					f.input[tool] = append(in[:i:i], in[i+1:]...)
					return nil
				}
			}
			return io.ErrClosedPipe
		}
		return nil
	}
	doorOutput = func(tool string, args ...string) (string, error) {
		if f.failS {
			return "", io.ErrClosedPipe
		}
		return "-P INPUT ACCEPT\n" + strings.Join(f.input[tool], "\n") + "\n", nil
	}
}

func (f *fakeTables) first(tool string) string {
	if len(f.input[tool]) == 0 {
		return ""
	}
	return f.input[tool][0]
}

// The tailnet guard drops what is addressed to the device's own tailnet address from any interface but
// the tailnet's and the device's own, for IPv4 and IPv6, takes itself away with the tailnet, and stays
// the first rule of INPUT whatever another door inserts above it.
func TestTailnetGuardRules(t *testing.T) {
	oldOn, oldAddrs := doorOn, guardAddrs
	defer func() { doorOn, guardAddrs = oldOn, oldAddrs }()
	doorOn = func() bool { return true }
	addrs := []netip.Addr{netip.MustParseAddr("100.64.0.9"), netip.MustParseAddr("fd7a:115c:a1e0::9")}
	guardAddrs = func() []netip.Addr { return addrs }
	ft := newFakeTables()
	ft.install(t)
	jump := "-A INPUT -j TECHO5-TSGUARD"
	f := &Feature{poke: make(chan struct{}, 1)}
	f.guardTailnet()
	all := strings.Join(ft.calls, "\n")
	for _, want := range []string{
		"iptables-legacy -A TECHO5-TSGUARD -d 100.64.0.9/32 -i tailscale+ -j RETURN",
		"iptables-legacy -A TECHO5-TSGUARD -d 100.64.0.9/32 -i netbird+ -j RETURN",
		"iptables-legacy -A TECHO5-TSGUARD -d 100.64.0.9/32 -i lo -j RETURN",
		"iptables-legacy -A TECHO5-TSGUARD -d 100.64.0.9/32 -j DROP",
		"ip6tables-legacy -A TECHO5-TSGUARD -d fd7a:115c:a1e0::9/128 -j DROP",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(all, "100.64.0.0/10") {
		t.Error("the whole tailnet range is dropped")
	}
	for _, tool := range doorTools {
		if ft.first(tool) != jump {
			t.Errorf("%s: the guard is not first: %v", tool, ft.input[tool])
		}
	}
	// In place: nothing is redone.
	ft.calls = nil
	f.guardTailnet()
	for _, c := range ft.calls {
		if strings.Contains(c, " -A ") || strings.Contains(c, " -N ") || strings.Contains(c, " -I ") {
			t.Errorf("redone while in place: %q", c)
		}
	}
	// Another door inserts its jump at 1, above the guard: the next round puts the guard back first,
	// with one copy only.
	for _, tool := range doorTools {
		ft.input[tool] = append([]string{"-A INPUT -i wlan0 -j TECHO5-WEBTLS"}, ft.input[tool]...)
	}
	f.guardTailnet()
	for _, tool := range doorTools {
		n := 0
		for _, r := range ft.input[tool] {
			if r == jump {
				n++
			}
		}
		if ft.first(tool) != jump || n != 1 || len(ft.input[tool]) != 2 {
			t.Errorf("%s after another door: %v", tool, ft.input[tool])
		}
	}
	// INPUT unreadable for many rounds: a copy goes on top each round, but no more than guardBlindMax,
	// and the first readable round leaves one ([ring]'s check).
	ft.failS = true
	for i := 0; i < guardBlindMax+10; i++ {
		f.guardTailnet()
	}
	for _, tool := range doorTools {
		if ft.first(tool) != jump || len(ft.input[tool]) > 2+guardBlindMax {
			t.Errorf("%s while unreadable: %d rules", tool, len(ft.input[tool]))
		}
	}
	// At the cap, a flushed INPUT is noticed (by -C) and the jump goes back.
	ft.input["iptables-legacy"] = nil
	f.guardTailnet()
	if ft.first("iptables-legacy") != jump {
		t.Errorf("flushed at the cap: the jump was not put back: %v", ft.input["iptables-legacy"])
	}
	ft.failS = false
	f.guardTailnet()
	for _, tool := range doorTools {
		n := 0
		for _, r := range ft.input[tool] {
			if r == jump {
				n++
			}
		}
		if ft.first(tool) != jump || n != 1 || blindTops[tool] != 0 {
			t.Errorf("%s after a readable round: %v", tool, ft.input[tool])
		}
	}
	// A flushed INPUT gets the jump back.
	ft.input["iptables-legacy"] = nil
	f.guardTailnet()
	if ft.first("iptables-legacy") != jump {
		t.Error("the jump was not put back")
	}
	// With the tailnet gone, the chain and the jump go.
	addrs = nil
	f.guardTailnet()
	for _, tool := range doorTools {
		for _, r := range ft.input[tool] {
			if r == jump {
				t.Errorf("%s after the tailnet went: %v", tool, ft.input[tool])
			}
		}
	}
	if _, ok := ft.chains["iptables-legacy TECHO5-TSGUARD"]; ok {
		t.Error("the chain stayed")
	}
}

// A let-through rule that fails means no drop and no jump, and the guard is not counted as built, so the
// next round makes it again (and a drop that cut off the tailnet's own traffic is never left).
func TestTailnetGuardIsNotKeptWhenARuleFails(t *testing.T) {
	oldOn, oldAddrs := doorOn, guardAddrs
	defer func() { doorOn, guardAddrs = oldOn, oldAddrs }()
	doorOn = func() bool { return true }
	guardAddrs = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("100.64.0.9")} }
	ft := newFakeTables()
	ft.install(t)
	ft.failA = "-i netbird+ -j RETURN"
	f := &Feature{poke: make(chan struct{}, 1)}
	was := []netip.Addr{netip.MustParseAddr("100.64.0.9")}
	guarded.Store(&was) // as from an earlier round: a failed build takes it back
	oldTA := TailnetAddrs
	TailnetAddrs = func() []netip.Addr { return guardAddrs() }
	defer func() { guarded.Store(nil); TailnetAddrs = oldTA }()
	f.guardTailnet()
	if f.guard[0].built {
		t.Error("counted as built")
	}
	if GuardUp() {
		t.Error("the tailnet is trusted with the guard half built")
	}
	if strings.Contains(strings.Join(ft.calls, "\n"), "-j DROP") {
		t.Error("a drop was added after a let-through failed")
	}
	if len(ft.input["iptables-legacy"]) != 0 {
		t.Errorf("a jump was left: %v", ft.input["iptables-legacy"])
	}
	if _, ok := ft.chains["iptables-legacy TECHO5-TSGUARD"]; ok {
		t.Error("a half-built chain was left")
	}
	// The next round builds it.
	ft.failA = ""
	f.guardTailnet()
	if !f.guard[0].built || ft.first("iptables-legacy") != "-A INPUT -j TECHO5-TSGUARD" {
		t.Errorf("not retried: built %v input %v", f.guard[0].built, ft.input["iptables-legacy"])
	}
	if !GuardUp() {
		t.Error("the guard is in but the tailnet is not trusted")
	}
	// The tailnet goes: no addresses, nothing to guard, nothing trusted.
	guardAddrs = func() []netip.Addr { return nil }
	f.guardTailnet()
	if GuardUp() {
		t.Error("the tailnet is trusted with no tailnet addresses")
	}
}

// A TLS server that stops by itself is not "still up": the redirect stops and the next round starts it
// again.
func TestTLSServerThatStopsIsRestarted(t *testing.T) {
	c, _ := leafFor(t, "kitchen.example.test")
	old := HTTPSCert
	HTTPSCert = func() *tls.Certificate { return c }
	defer func() { HTTPSCert = old; tlsState.set(false, "") }()
	n := 0
	f := &Feature{poke: make(chan struct{}, 1), listenTLS: func() (net.Listener, error) {
		n++
		if n == 1 {
			return brokenListener{}, nil
		}
		return net.Listen("tcp", "127.0.0.1:0")
	}}
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	deadline := time.Now().Add(5 * time.Second)
	for f.tlsDead.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if tlsState.ready.Load() || TLSProblem() == "" {
		t.Errorf("after the server stopped: ready %v problem %q", tlsState.ready.Load(), TLSProblem())
	}
	f.serveTLS(true, http.NewServeMux(), f.tlsListener)
	if n != 2 || f.tlsSrv == nil || !tlsState.ready.Load() || TLSProblem() != "" {
		t.Errorf("not started again: listens %d ready %v problem %q", n, tlsState.ready.Load(), TLSProblem())
	}
	f.closeTLS()
}

type brokenListener struct{}

func (brokenListener) Accept() (net.Conn, error) { return nil, errors.New("boom") }
func (brokenListener) Close() error              { return nil }
func (brokenListener) Addr() net.Addr            { return &net.TCPAddr{} }

// With no IPv6 firewall (no ip6tables-legacy), IPv4 is still guarded and trusted and its rules are not
// made again each round; the IPv6 address is never trusted, and its failure is said once.
func TestTailnetGuardWithoutIPv6(t *testing.T) {
	oldOn, oldAddrs, oldTA, oldLog := doorOn, guardAddrs, TailnetAddrs, slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer func() {
		doorOn, guardAddrs, TailnetAddrs = oldOn, oldAddrs, oldTA
		guarded.Store(nil)
		slog.SetDefault(oldLog)
	}()
	doorOn = func() bool { return true }
	v4, v6 := netip.MustParseAddr("100.64.0.9"), netip.MustParseAddr("fd7a:115c:a1e0::9")
	guardAddrs = func() []netip.Addr { return []netip.Addr{v4, v6} }
	TailnetAddrs = guardAddrs
	ft := newFakeTables()
	ft.install(t)
	run := doorRun
	doorRun = func(tool string, args ...string) error {
		if tool == "ip6tables-legacy" {
			return io.ErrClosedPipe
		}
		return run(tool, args...)
	}
	f := &Feature{poke: make(chan struct{}, 1)}
	f.guardTailnet()
	if !Guarded(v4) || Guarded(v6) {
		t.Fatalf("guarded v4 %v v6 %v, want only v4", Guarded(v4), Guarded(v6))
	}
	if GuardUp() {
		t.Error("GuardUp with the IPv6 address unguarded")
	}
	for range 3 {
		ft.calls = nil
		f.guardTailnet()
		for _, c := range ft.calls {
			if strings.HasPrefix(c, "iptables-legacy ") && (strings.Contains(c, " -A ") || strings.Contains(c, " -N ") ||
				strings.Contains(c, " -F ") || strings.Contains(c, " -X ")) {
				t.Errorf("IPv4 redone while in place: %q", c)
			}
		}
		if !Guarded(v4) || Guarded(v6) {
			t.Errorf("a later round guarded v4 %v v6 %v, want only v4", Guarded(v4), Guarded(v6))
		}
	}
	if n := strings.Count(buf.String(), "tailnet guard: not put in"); n != 1 {
		t.Errorf("the IPv6 failure was said %d times in 4 rounds, want 1:\n%s", n, buf.String())
	}
	if !TailnetTrusted("100.64.0.9:443") || TailnetTrusted("[fd7a:115c:a1e0::9]:443") {
		t.Error("trust does not follow the guard")
	}
}

// HTTPS turned off over the TLS port is answered in full: the server is shut down, not closed, so the
// response in flight (the setup page's redirect to the plain port) reaches the browser.
func TestTLSPortClosesAfterTheResponseInFlight(t *testing.T) {
	c, pool := leafFor(t, "kitchen.example.test")
	var cur atomic.Pointer[tls.Certificate]
	cur.Store(c)
	old := HTTPSCert
	HTTPSCert = func() *tls.Certificate { return cur.Load() }
	defer func() { HTTPSCert = old; tlsState.set(false, "") }()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &Feature{poke: make(chan struct{}, 1), listenTLS: func() (net.Listener, error) { return ln, nil }}
	started, proceed := make(chan struct{}), make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/setup/save", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-proceed
		_, _ = io.WriteString(w, "answered")
	})
	f.serveTLS(true, mux, f.tlsListener)
	defer f.closeTLS()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: pool, ServerName: "kitchen.example.test"}}}
	type result struct {
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := client.Post("https://"+ln.Addr().String()+"/setup/save", "text/plain", nil)
		if err != nil {
			got <- result{err: err}
			return
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		got <- result{string(b), err}
	}()
	<-started
	cur.Store(nil) // HTTPS turned off while the request is being answered
	closed := make(chan struct{})
	go func() { f.serveTLS(true, mux, f.tlsListener); close(closed) }()
	time.Sleep(100 * time.Millisecond)
	close(proceed)
	r := <-got
	<-closed
	if r.err != nil || r.body != "answered" {
		t.Errorf("the response in flight: %q, %v", r.body, r.err)
	}
	if f.tlsSrv != nil || f.tlsDead.Load() != nil {
		t.Errorf("after the shutdown: server %v, dead %v", f.tlsSrv, f.tlsDead.Load())
	}
}

// A guard chain emptied under its jump (iptables -F) is built again at the next round. Where INPUT cannot
// be read, the jump is put back first without knowing where it was, and the chain is not flushed.
func TestTailnetGuardRebuildsAFlushedChain(t *testing.T) {
	oldOn, oldAddrs := doorOn, guardAddrs
	defer func() { doorOn, guardAddrs = oldOn, oldAddrs; guarded.Store(nil) }()
	doorOn = func() bool { return true }
	guardAddrs = func() []netip.Addr {
		return []netip.Addr{netip.MustParseAddr("100.64.0.9"), netip.MustParseAddr("fd7a:115c:a1e0::9")}
	}
	ft := newFakeTables()
	ft.install(t)
	f := &Feature{poke: make(chan struct{}, 1)}
	f.guardTailnet()
	drop4, drop6 := "-d 100.64.0.9/32 -j DROP", "-d fd7a:115c:a1e0::9/128 -j DROP"
	has := func(tool, rule string) bool { return slices.Contains(ft.chains[tool+" TECHO5-TSGUARD"], rule) }
	if !has("iptables-legacy", drop4) || !has("ip6tables-legacy", drop6) {
		t.Fatalf("not built: %v", ft.chains)
	}
	ft.chains["iptables-legacy TECHO5-TSGUARD"] = []string{} // iptables -F TECHO5-TSGUARD
	ft.calls = nil
	f.guardTailnet()
	if !has("iptables-legacy", drop4) {
		t.Errorf("the flushed chain was not built again: %v", ft.chains["iptables-legacy TECHO5-TSGUARD"])
	}
	for _, c := range ft.calls {
		if strings.HasPrefix(c, "ip6tables-legacy -A") {
			t.Errorf("the IPv6 guard, in place, was redone: %q", c)
		}
	}
	// INPUT unreadable: the jump is put first again, and the chain is left in place, not flushed.
	doorOutput = func(string, ...string) (string, error) { return "", io.ErrClosedPipe }
	ft.calls = nil
	f.guardTailnet()
	first := false
	for _, c := range ft.calls {
		if c == "iptables-legacy -I INPUT 1 -j TECHO5-TSGUARD" {
			first = true
		}
		if strings.HasPrefix(c, "iptables-legacy -F") {
			t.Errorf("the chain was flushed for a read that failed: %q", c)
		}
	}
	if !first || ft.first("iptables-legacy") != "-A INPUT -j TECHO5-TSGUARD" || !has("iptables-legacy", drop4) {
		t.Errorf("the jump not put first with INPUT unreadable: %v", ft.calls)
	}
	if !Guarded(netip.MustParseAddr("100.64.0.9")) {
		t.Error("the IPv4 address stopped counting as guarded for a read that failed")
	}
}
