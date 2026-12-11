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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ownRules puts the rules for an add-on of the owner's own in a test's hands: lan is whether an address
// counts as the owner's network, and nothing counts as the device itself, as every test server is on
// loopback. The client is made new, so no connection of another test's is used again unchecked.
func ownRules(t *testing.T, lan func(netip.Addr) bool) {
	t.Helper()
	restoreLAN, restoreSelf, restoreClock, restoreTransport := ownLAN, ownSelf, clockSet, ownClient.Transport
	t.Cleanup(func() {
		ownLAN, ownSelf, clockSet, ownClient.Transport = restoreLAN, restoreSelf, restoreClock, restoreTransport
	})
	ownLAN = lan
	ownSelf = func(net.IP) bool { return false }
	clockSet = func() bool { return true }
	ownClient.Transport = ownTransport{
		secure: &publicTransport{own: true, dial: ownDial(false)},
		plain:  &http.Transport{DialContext: ownDial(true)},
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
	home    = netip.MustParseAddr("127.0.0.1")
	notHome = netip.MustParseAddr("127.0.0.2")
	onlyAt  = func(a netip.Addr) func(netip.Addr) bool { return func(ip netip.Addr) bool { return ip == a } }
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
	b, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10)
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
	_, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10)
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
	_, err := FetchOwn(context.Background(), "http://localhost:"+port+"/entry.json", 1<<10)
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
	_, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10)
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
	if b, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10); err != nil || string(b) != "real" {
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
		if b, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10); err != nil || string(b) != "entry" {
			t.Errorf("https on %s: %q, %v", name, b, err)
		}
	}
	stranger := issue(t, "stranger").serveWith(t, says("entry"))
	if _, err := FetchOwn(context.Background(), stranger.URL+"/entry.json", 1<<10); err == nil {
		t.Error("a certificate nothing vouches for was trusted")
	}

	plain := serveOn(t, "127.0.0.1", says("plain"))
	down := own.serveWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/entry.json", http.StatusFound)
	}))
	if _, err := FetchOwn(context.Background(), down.URL+"/entry.json", 1<<10); !errors.Is(err, ErrOwnRefused) {
		t.Errorf("https redirected to http: err = %v, want ErrOwnRefused", err)
	}
}

// The device itself is never fetched from, over either scheme.
func TestOwnNeverFetchesFromTheDeviceItself(t *testing.T) {
	ownRules(t, func(netip.Addr) bool { return true })
	ownSelf = func(ip net.IP) bool { return ip.IsLoopback() }
	srv := serveOn(t, "127.0.0.1", says("x"))
	if _, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1<<10); !errors.Is(err, ErrOwnRefused) {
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
	if !ownSelf(net.ParseIP("127.0.0.1")) || !ownSelf(net.ParseIP("::1")) || !ownSelf(nil) {
		t.Error("loopback is not taken for the device itself")
	}
}

// An entry larger than the bound is refused, not read.
func TestOwnEntryTooLargeIsRefused(t *testing.T) {
	ownRules(t, onlyAt(home))
	srv := serveOn(t, "127.0.0.1", says(strings.Repeat("x", 2000)))
	if _, err := FetchOwn(context.Background(), srv.URL+"/entry.json", 1000); err == nil {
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
