package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ownRules puts the rules for an add-on of the owner's own in a test's hands: lan is whether an address
// counts as the owner's network, and nothing counts as the device itself, as every test server is on
// loopback. The client is made new, so no connection of another test's is used again unchecked.
func ownRules(t *testing.T, lan func(netip.Addr) bool) {
	t.Helper()
	restoreLAN, restoreSelf, restoreClock, restoreTransport := ownLAN, ownSelf, clockSet, ownClient.Transport
	// A dial net/http started for a request that has already failed can still be running when the test
	// ends, reading ownLAN and ownSelf; the rules are put back only once no dial of this test's is.
	var dialing sync.RWMutex
	held := func(dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialing.RLock()
			defer dialing.RUnlock()
			return dial(ctx, network, addr)
		}
	}
	plain := &http.Transport{DialContext: held(ownDial(true))}
	t.Cleanup(func() {
		plain.CloseIdleConnections()
		dialing.Lock()
		defer dialing.Unlock()
		ownLAN, ownSelf, clockSet, ownClient.Transport = restoreLAN, restoreSelf, restoreClock, restoreTransport
	})
	ownLAN = lan
	ownSelf = func(net.IP) bool { return false }
	clockSet = func() bool { return true }
	ownClient.Transport = ownTransport{
		secure: &publicTransport{own: true, dial: held(ownDial(false))},
		plain:  plain,
	}
}

// serveOn is a plain http server on a loopback address of the test's choosing, so two servers can stand
// for two hosts: one on the owner's network and one that is not.
func serveOn(t *testing.T, ip string, h http.Handler) *httptest.Server {
	t.Helper()
	l, err := net.Listen("tcp", ip+":0")
	if err != nil {
		t.Skipf("cannot listen on %s: %v", ip, err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func says(body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
}

var (
	home   = netip.MustParseAddr("127.0.0.1")
	onlyAt = func(a netip.Addr) func(netip.Addr) bool { return func(ip netip.Addr) bool { return ip == a } }
)

func TestOwnAddress(t *testing.T) {
	for _, ok := range []string{
		"https://github.com/someone/thing/releases/download/v1/entry.json",
		"http://198.51.100.20:8000/entry.json",
		"http://laptop.local/entry.json?x=1",
		"  https://example.com/e.json  ",
	} {
		if _, err := OwnAddress(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "ftp://example.com/e.json", "file:///etc/passwd", "example.com/e.json", "https:///e.json",
		"https://user:pw@example.com/e.json", "https://example.com/e.json#x", "https://exa mple.com/e.json",
		"https://example.com/e\n.json", "https://example.com/" + strings.Repeat("a", MaxOwnAddress),
	} {
		if _, err := OwnAddress(bad); err == nil {
			t.Errorf("%q was taken as an address", bad)
		}
	}
}

// Plain http is fetched from an address on the owner's network.
func TestOwnPlainHTTPOnTheOwnNetworkIsFetched(t *testing.T) {
	ownRules(t, onlyAt(home))
	srv := serveOn(t, "127.0.0.1", says(`{"id":"x"}`))
	b, _, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10)
	if err != nil || string(b) != `{"id":"x"}` {
		t.Fatalf("got %q, %v", b, err)
	}
}

// Plain http to an address that is not on the owner's network is refused as the connection is made, so
// the server is never spoken to.
func TestOwnPlainHTTPElsewhereIsRefused(t *testing.T) {
	ownRules(t, onlyAt(home))
	asked := false
	srv := serveOn(t, "127.0.0.2", http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	_, _, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10)
	if !errors.Is(err, ErrOwnRefused) {
		t.Fatalf("err = %v, want ErrOwnRefused", err)
	}
	if asked {
		t.Error("the server was asked all the same")
	}
}

// What decides is the address connected to, not the name: a name that resolves off the owner's network
// is refused however home-like it reads.
func TestOwnPlainHTTPIsDecidedByTheAddressResolved(t *testing.T) {
	ownRules(t, func(netip.Addr) bool { return false })
	srv := serveOn(t, "127.0.0.1", says("x"))
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	_, _, err := FetchOwn(context.Background(), "http://localhost:"+port+"/entry.json", 1<<10)
	if !errors.Is(err, ErrOwnRefused) {
		t.Fatalf("err = %v, want ErrOwnRefused", err)
	}
}

// A redirect from the owner's network to plain http elsewhere is refused: every hop is a connection,
// and every connection is checked.
func TestOwnRedirectOffTheOwnNetworkIsRefused(t *testing.T) {
	ownRules(t, onlyAt(home))
	asked := false
	away := serveOn(t, "127.0.0.2", http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	srv := serveOn(t, "127.0.0.1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, away.URL+"/entry.json", http.StatusFound)
	}))
	_, _, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10)
	if !errors.Is(err, ErrOwnRefused) {
		t.Fatalf("err = %v, want ErrOwnRefused", err)
	}
	if asked {
		t.Error("the redirect was followed")
	}
}

// A redirect that stays on the owner's network is followed.
func TestOwnRedirectOnTheOwnNetworkIsFollowed(t *testing.T) {
	ownRules(t, onlyAt(home))
	var srv *httptest.Server
	srv = serveOn(t, "127.0.0.1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/entry.json" {
			http.Redirect(w, r, srv.URL+"/real.json", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("real"))
	}))
	if b, _, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10); err != nil || string(b) != "real" {
		t.Fatalf("got %q, %v", b, err)
	}
}

// Over https the entry is trusted on the image's roots and on the owner's own certificate authority,
// and https never goes on over plain http, even to the owner's network.
func TestOwnHTTPSTrustsTheOwnAuthorityAndNeverGoesOnOverHTTP(t *testing.T) {
	public, own := issue(t, "public"), issue(t, "own")
	trustBoth(t, public, own)
	ownRules(t, func(netip.Addr) bool { return true })

	for name, ca := range map[string]issued{"the image's roots": public, "the owner's authority": own} {
		srv := ca.serveWith(t, says("entry"))
		if b, _, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10); err != nil || string(b) != "entry" {
			t.Errorf("https on %s: %q, %v", name, b, err)
		}
	}
	stranger := issue(t, "stranger").serveWith(t, says("entry"))
	if _, _, err := FetchOwn(context.Background(), stranger.URL+"/entry.json", 1<<10); err == nil {
		t.Error("a certificate nothing vouches for was trusted")
	}

	plain := serveOn(t, "127.0.0.1", says("plain"))
	down := own.serveWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/entry.json", http.StatusFound)
	}))
	if _, _, err := FetchOwn(context.Background(), down.URL+"/entry.json", 1<<10); !errors.Is(err, ErrOwnRefused) {
		t.Errorf("https redirected to http: err = %v, want ErrOwnRefused", err)
	}
}

// The device itself is never fetched from, over either scheme.
func TestOwnNeverFetchesFromTheDeviceItself(t *testing.T) {
	ownRules(t, func(netip.Addr) bool { return true })
	ownSelf = func(ip net.IP) bool { return ip.IsLoopback() }
	srv := serveOn(t, "127.0.0.1", says("x"))
	if _, _, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10); !errors.Is(err, ErrOwnRefused) {
		t.Fatalf("err = %v, want ErrOwnRefused", err)
	}
}

// The rules as the device has them: private, tailnet and link-local addresses are the owner's network,
// and nothing public, nor loopback, is.
func TestOwnLANRanges(t *testing.T) {
	for _, a := range []string{"192.168.1.20", "10.0.0.5", "172.16.3.4", "100.64.0.9", "169.254.10.1", "fe80::1", "fd00::5", "::ffff:192.168.1.20"} {
		if !ownLAN(netip.MustParseAddr(a)) {
			t.Errorf("%s is not taken for the owner's network", a)
		}
	}
	for _, a := range []string{"8.8.8.8", "127.0.0.1", "::1", "0.0.0.0", "224.0.0.251", "2001:db8::1", "172.32.0.1", "100.128.0.1"} {
		if ownLAN(netip.MustParseAddr(a)) {
			t.Errorf("%s is taken for the owner's network", a)
		}
	}
	if !ownSelf(net.ParseIP("127.0.0.1")) || !ownSelf(net.ParseIP("::1")) || !ownSelf(nil) || !ownSelf(net.ParseIP("0.1.2.3")) ||
		!ownSelf(net.ParseIP("::ffff:127.0.0.1")) || !ownSelf(net.ParseIP("0.0.0.0")) || !ownSelf(net.ParseIP("::")) {
		t.Error("loopback is not taken for the device itself")
	}
}

// An entry larger than the bound is refused, not read.
func TestOwnEntryTooLargeIsRefused(t *testing.T) {
	ownRules(t, onlyAt(home))
	srv := serveOn(t, "127.0.0.1", says(strings.Repeat("x", 2000)))
	if _, _, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1000); err == nil {
		t.Fatal("an entry over the bound was read")
	}
}

// A file is downloaded through the same rules and proved by its hash; one that is refused is refused
// at once, without the tries a broken link gets.
func TestOwnDownloadChecksTheHashAndTheAddress(t *testing.T) {
	ownRules(t, onlyAt(home))
	body := []byte("the add-on's program")
	sum := sha256.Sum256(body)
	srv := serveOn(t, "127.0.0.1", says(string(body)))
	away := serveOn(t, "127.0.0.2", says(string(body)))
	dir := t.TempDir()

	good := Binary{URL: srv.URL + "/prog", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))}
	to := filepath.Join(dir, "prog")
	if err := DownloadOwn(context.Background(), good, to, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(to); string(b) != string(body) {
		t.Fatalf("downloaded %q", b)
	}

	bad := good
	bad.SHA256 = strings.Repeat("0", 64)
	if err := DownloadOwn(context.Background(), bad, filepath.Join(dir, "bad"), nil); err == nil {
		t.Error("a file with another hash was kept")
	}
	if _, err := os.Stat(filepath.Join(dir, "bad")); err == nil {
		t.Error("the file with another hash is in place")
	}

	elsewhere := good
	elsewhere.URL = away.URL + "/prog"
	if err := DownloadOwn(context.Background(), elsewhere, filepath.Join(dir, "away"), nil); !errors.Is(err, ErrOwnRefused) {
		t.Errorf("plain http off the owner's network: err = %v, want ErrOwnRefused", err)
	}
}

// An address is shown and logged without its query, where a token would be, and without a login; one
// with neither is shown as it is.
func TestMaskAddress(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.net/mine/entry.json":                  "https://example.net/mine/entry.json",
		"https://example.net/mine/entry.json?token=s3cret&x=1": "https://example.net/mine/entry.json?…",
		"https://example.net/mine/entry.json?":                 "https://example.net/mine/entry.json?…",
		"https://user:s3cret@example.net/entry.json?token=abc": "https://example.net/entry.json?…",
		"http://laptop.local:8000/entry.json#s3cret":           "http://laptop.local:8000/entry.json",
		"https://exa mple.net/entry.json?token=s3cret":         "https://exa mple.net/entry.json?…",
		"https://user:s3cret@exa mple.net/entry.json?t=1":      "https://exa mple.net/entry.json?…",
		"https://user:s3cret@exa mple.net/entry.json":          "https://exa mple.net/entry.json",
	} {
		got := MaskAddress(in)
		if got != want {
			t.Errorf("MaskAddress(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(got, "s3cret") {
			t.Errorf("MaskAddress(%q) shows the secret: %q", in, got)
		}
	}
}

// No error of a fetch for an add-on of the owner's own says the query of the address, the one typed or
// the one a redirect led to: not a refusal, a status, a size, a hash nor a connection that failed.
func TestOwnErrorsNeverSayTheQuery(t *testing.T) {
	ownRules(t, onlyAt(home))
	const secret = "s3cret-token"
	gone := serveOn(t, "127.0.0.1", http.NotFoundHandler())
	away := serveOn(t, "127.0.0.2", says("x"))
	redirects := serveOn(t, "127.0.0.1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, away.URL+"/entry.json?sig="+secret, http.StatusFound)
	}))
	big := serveOn(t, "127.0.0.1", says(strings.Repeat("x", 2000)))
	closed := serveOn(t, "127.0.0.1", says("x"))
	closedURL := closed.URL
	closed.Close()

	var errs []error
	for _, base := range []string{gone.URL, away.URL, redirects.URL, big.URL, closedURL} {
		_, _, err := FetchOwn(context.Background(), base+"/entry.json?token="+secret, 1000)
		if err == nil {
			t.Fatalf("%s was fetched", base)
		}
		errs = append(errs, err)
		b := Binary{URL: base + "/prog?token=" + secret, SHA256: strings.Repeat("0", 64), Size: 1}
		if base == closedURL {
			continue // a download tries a dead server again for minutes; the fetch above covers it
		}
		err = DownloadOwn(context.Background(), b, filepath.Join(t.TempDir(), "prog"), nil)
		if err == nil {
			t.Fatalf("%s was downloaded", b.URL)
		}
		errs = append(errs, err)
	}
	for _, err := range errs {
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "token=") || strings.Contains(err.Error(), "sig=") {
			t.Errorf("an error says the query: %v", err)
		}
		// One that names an address says there was a query, by its mark.
		if strings.Contains(err.Error(), "http://") && !strings.Contains(err.Error(), "?…") {
			t.Errorf("an error does not say there was a query: %v", err)
		}
	}
	// The updater's own files are public, and their addresses are said whole, as they were.
	_, err := get(context.Background(), gone.URL+"/manifest.json?channel=beta", 1000)
	if err == nil || !strings.Contains(err.Error(), "channel=beta") {
		t.Errorf("the updater's own error: %v", err)
	}
}

// Whether an entry came over plain http is said by the last hop, not the address typed: an entry the
// owner's network hands on to an https address came over https, from wherever that is, and is held to
// https downloads (catalog.ParseEntry).
func TestOwnPlainIsTheLastHops(t *testing.T) {
	public, own := issue(t, "public"), issue(t, "own")
	trustBoth(t, public, own)
	ownRules(t, onlyAt(home))
	secure := public.serveWith(t, says("entry"))
	plain := serveOn(t, "127.0.0.1", says("entry"))
	hop := serveOn(t, "127.0.0.1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, secure.URL+"/entry.json", http.StatusFound)
	}))
	for name, c := range map[string]struct {
		url   string
		plain bool
	}{
		"plain http on the owner's network": {plain.URL + "/entry.json", true},
		"https":                             {secure.URL + "/entry.json", false},
		"plain http handing on to https":    {hop.URL + "/entry.json", false},
	} {
		b, got, err := FetchOwn(context.Background(), c.url, 1<<10)
		if err != nil || string(b) != "entry" || got != c.plain {
			t.Errorf("%s: %q, plain %v, %v; want plain %v", name, b, got, err, c.plain)
		}
	}
}

// A redirect from plain http to https is refused before any TLS while the clock is not set, as the
// first address on https is (ErrClock).
func TestOwnRedirectToHTTPSNeedsClock(t *testing.T) {
	ownRules(t, func(netip.Addr) bool { return true })
	clockSet = func() bool { return false }
	srv := serveOn(t, "127.0.0.1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.net/entry.json", http.StatusFound)
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := FetchOwn(ctx, srv.URL+"/entry.json", 1<<16); !errors.Is(err, ErrClock) {
		t.Errorf("redirect to https with no clock: err = %v, want ErrClock", err)
	}
}

// The address in an error carries no login, whoever's server it is.
func TestSaidHidesALogin(t *testing.T) {
	ctx := context.Background()
	if got := said(ctx, "https://me:secret@198.51.100.7/x?a=1"); strings.Contains(got, "secret") || strings.Contains(got, "me@") {
		t.Errorf("said shows the login: %q", got)
	}
	if got := said(ctx, "https://example.com/x?a=1"); got != "https://example.com/x?a=1" {
		t.Errorf("an address with no login was changed: %q", got)
	}
	err := saidErr(ctx, &url.Error{Op: "Get", URL: "https://me:secret@198.51.100.7/x", Err: errors.New("down")})
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("the error shows the login: %v", err)
	}
}
