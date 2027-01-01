package web

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

// tailnetOnlyEnv is a house on 192.0.2.0/24 and 2001:db8::/64, with a tailnet connected and this device's
// own addresses on it, and the setting as asked; remote says whether Remote setup (or the page kept to
// the tailnet) lets the tailnet reach the page.
func tailnetOnlyEnv(t *testing.T, setting, up bool, mine ...string) {
	t.Helper()
	wl, wr, ws, wu, wn, wa, wg := LocalNets, RemoteSetup, SetupTailnetOnly, TailscaleUp, NetbirdUp, TailnetAddrs, Guarded
	t.Cleanup(func() {
		LocalNets, RemoteSetup, SetupTailnetOnly, TailscaleUp, NetbirdUp, TailnetAddrs, Guarded = wl, wr, ws, wu, wn, wa, wg
	})
	Guarded = func(netip.Addr) bool { return true } // the tailnet guard is in: tests of its own say what happens until it is
	LocalNets = func() (bool, []netip.Prefix) {
		return true, []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("2001:db8::/64")}
	}
	SetupTailnetOnly = func() bool { return setting }
	TailscaleUp = func() bool { return up }
	NetbirdUp = func() bool { return false }
	TailnetAddrs = func() []netip.Addr {
		var out []netip.Addr
		for _, a := range mine {
			out = append(out, netip.MustParseAddr(a))
		}
		return out
	}
	RemoteSetup = func() bool { return TailnetOnlyActive() } // as feature/setup's Remote, page open
}

func gateCode(h http.Handler, from, local, host, path string) int {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.RemoteAddr = from
	if host != "" {
		r.Host = host
	}
	if local != "" {
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(mustTCP(local))))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func mustTCP(s string) *net.TCPAddr {
	a, err := net.ResolveTCPAddr("tcp", s)
	if err != nil {
		panic(err)
	}
	return a
}

var teapot = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) })

// Off, nothing changes: the home network reaches the setup page, the tailnet does not (it needs Remote
// setup, which is off here).
func TestTailnetOnlyOffChangesNothing(t *testing.T) {
	tailnetOnlyEnv(t, false, true, "100.64.0.9", "fd7a:115c:a1e0::9")
	RemoteSetup = func() bool { return false }
	h := tailnetGate(teapot)
	for _, c := range []struct {
		from, local, path string
		want              int
	}{
		{"192.0.2.20:5000", "192.0.2.5:8181", "/setup", http.StatusTeapot},
		{"192.0.2.20:5000", "192.0.2.5:8181", "/setup/save", http.StatusTeapot},
		{"[2001:db8::7]:5000", "[2001:db8::5]:8181", "/setup", http.StatusTeapot},
		{"100.64.0.2:5000", "100.64.0.9:8181", "/setup", http.StatusNotFound},
	} {
		if got := gateCode(h, c.from, c.local, "198.51.100.1:8181", c.path); got != c.want {
			t.Errorf("%s %s: %d, want %d", c.from, c.path, got, c.want)
		}
	}
}

// On, with a tailnet: the setup page's paths answer 404 to the home network (IPv4 and IPv6, and a
// tailnet-range house), and are served over the tailnet, IPv4 and IPv6, by the address asked for.
func TestTailnetOnlyClosesTheSetupPageToTheHome(t *testing.T) {
	tailnetOnlyEnv(t, true, true, "100.64.0.9", "fd7a:115c:a1e0::9")
	h := tailnetGate(teapot)
	for _, c := range []struct {
		name, from, local, host, path string
		want                          int
	}{
		{"lan v4", "192.0.2.20:5000", "192.0.2.5:8181", "192.0.2.5:8181", "/setup", http.StatusNotFound},
		{"lan v4 sub", "192.0.2.20:5000", "192.0.2.5:8181", "192.0.2.5:8181", "/setup/save", http.StatusNotFound},
		{"lan v4 unclean", "192.0.2.20:5000", "192.0.2.5:8181", "192.0.2.5:8181", "/a/../setup", http.StatusNotFound},
		{"lan v6", "[2001:db8::7]:5000", "[2001:db8::5]:8181", "[2001:db8::5]:8181", "/setup", http.StatusNotFound},
		{"link-local v6", "[fe80::7%wlan0]:5000", "[fe80::5]:8181", "[fe80::5]:8181", "/setup", http.StatusNotFound},
		{"lan, a tailnet host header", "192.0.2.20:5000", "192.0.2.5:8181", "100.64.0.9:8181", "/setup", http.StatusNotFound},
		{"a tailnet-looking source that reached a LAN address is the home network", "100.64.0.3:5000", "192.0.2.5:8181", "192.0.2.5:8181", "/setup", http.StatusNotFound},
		{"tailnet v4", "100.64.0.2:5000", "100.64.0.9:8181", "100.64.0.9:8181", "/setup", http.StatusTeapot},
		{"tailnet v4 sub", "100.64.0.2:5000", "100.64.0.9:8181", "100.64.0.9:8181", "/setup/save", http.StatusTeapot},
		{"tailnet v6", "[fd7a:115c:a1e0::2]:5000", "[fd7a:115c:a1e0::9]:8181", "[fd7a:115c:a1e0::9]:8181", "/setup", http.StatusTeapot},
		{"tailnet by a name (rebinding)", "100.64.0.2:5000", "100.64.0.9:8181", "evil.example:8181", "/setup", http.StatusNotFound},
		{"the device itself", "127.0.0.1:5000", "127.0.0.1:8181", "127.0.0.1:8181", "/setup", http.StatusTeapot},
		{"the device itself v6", "[::1]:5000", "[::1]:8181", "[::1]:8181", "/setup", http.StatusTeapot},
	} {
		if got := gateCode(h, c.from, c.local, c.host, c.path); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// Everything that is not the setup page's keeps answering the home network, whether or not the setting is
// on, and stays closed to the tailnet.
func TestTailnetOnlyLeavesTheOtherPathsAlone(t *testing.T) {
	tailnetOnlyEnv(t, true, true, "100.64.0.9")
	h := tailnetGate(teapot)
	for _, p := range []string{"/announce", "/camera.jpg", "/camera.mjpg", "/screen.png", "/intercom", "/setupx", "/"} {
		if got := gateCode(h, "192.0.2.20:5000", "192.0.2.5:8181", "192.0.2.5:8181", p); got != http.StatusTeapot {
			t.Errorf("home %s: %d", p, got)
		}
		if got := gateCode(h, "100.64.0.2:5000", "100.64.0.9:8181", "100.64.0.9:8181", p); got != http.StatusNotFound {
			t.Errorf("tailnet %s: %d, still the house's", p, got)
		}
	}
}

// No lockout: with no tailnet connected, no address of this device's on it, or the setting off, the home
// network keeps the page.
func TestTailnetOnlyNeverLocksOut(t *testing.T) {
	for _, c := range []struct {
		name         string
		setting, up  bool
		mine         []string
		nbUp         bool
		wantActive   bool
		wantHomeCode int
	}{
		{"setting off", false, true, []string{"100.64.0.9"}, false, false, http.StatusTeapot},
		{"tailnet down", true, false, []string{"100.64.0.9"}, false, false, http.StatusTeapot},
		{"connected but no address of ours", true, true, nil, false, false, http.StatusTeapot},
		{"no tailnet at all", true, false, nil, false, false, http.StatusTeapot},
		{"netbird up", true, false, []string{"100.64.0.9"}, true, true, http.StatusNotFound},
		{"tailscale up", true, true, []string{"100.64.0.9"}, false, true, http.StatusNotFound},
	} {
		tailnetOnlyEnv(t, c.setting, c.up, c.mine...)
		NetbirdUp = func() bool { return c.nbUp }
		if got := TailnetOnlyActive(); got != c.wantActive {
			t.Errorf("%s: active %v", c.name, got)
		}
		h := tailnetGate(teapot)
		if got := gateCode(h, "192.0.2.20:5000", "192.0.2.5:8181", "192.0.2.5:8181", "/setup"); got != c.wantHomeCode {
			t.Errorf("%s: home got %d, want %d", c.name, got, c.wantHomeCode)
		}
	}
}

func TestTailnetOnlyAddrPrefersV4(t *testing.T) {
	tailnetOnlyEnv(t, true, true, "fd7a:115c:a1e0::9", "100.64.0.9")
	if got := TailnetOnlyAddr(); got != "100.64.0.9" {
		t.Errorf("addr %q", got)
	}
	tailnetOnlyEnv(t, true, true, "fd7a:115c:a1e0::9")
	if got := TailnetOnlyAddr(); got != "[fd7a:115c:a1e0::9]" {
		t.Errorf("addr %q", got)
	}
	tailnetOnlyEnv(t, true, false, "100.64.0.9")
	if got := TailnetOnlyAddr(); got != "" {
		t.Errorf("addr %q with no tailnet", got)
	}
}

// Loopback is the device itself, unless the request says a proxy forwarded it.
func TestTailnetOnlyRefusesForwardedLoopback(t *testing.T) {
	tailnetOnlyEnv(t, true, true, "100.64.0.9")
	h := tailnetGate(teapot)
	for hdr, want := range map[string]int{"": http.StatusTeapot, "X-Forwarded-For": 404, "X-Real-IP": 404, "Forwarded": 404} {
		r := httptest.NewRequest(http.MethodGet, "/setup", nil)
		r.RemoteAddr = "127.0.0.1:5000"
		if hdr != "" {
			r.Header.Set(hdr, "192.0.2.20")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("loopback with %q: %d, want %d", hdr, w.Code, want)
		}
	}
}

// Every way of spelling the setup page's path is 404 from the LAN while it is closed to it.
func TestTailnetOnlyPathForms(t *testing.T) {
	tailnetOnlyEnv(t, true, true, "100.64.0.9")
	h := tailnetGate(teapot)
	for _, c := range []struct{ method, target string }{
		{"GET", "//setup"}, {"GET", "/./setup"}, {"GET", "/setup/../setup"}, {"GET", "/setup/"},
		{"GET", "/%73etup"}, {"GET", "/%73etup/save"}, {"HEAD", "/setup"}, {"OPTIONS", "/setup"}, {"POST", "/setup/save"},
	} {
		r := httptest.NewRequest(c.method, "http://192.0.2.5:8181"+c.target, nil)
		r.RemoteAddr = "192.0.2.20:5000"
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, net.Addr(mustTCP("192.0.2.5:8181"))))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d, want 404", c.method, c.target, w.Code)
		}
	}
}

// Until the tailnet guard is in, nothing takes a connection to the tailnet address at its word: the page
// kept to the tailnet stays open to the home network as with no tailnet, and a connection to the
// tailnet address is not trusted as the tailnet's (a host on the Wi-Fi could have sent it there).
func TestNothingTrustsTheTailnetUntilTheGuardIsIn(t *testing.T) {
	tailnetOnlyEnv(t, true, true, "100.64.0.9")
	Guarded = func(netip.Addr) bool { return false }
	if TailnetOnlyActive() {
		t.Error("the page is kept to the tailnet with the guard not in")
	}
	if TailnetTrusted("100.64.0.9:8181") {
		t.Error("a connection to the tailnet address is trusted with the guard not in")
	}
	Guarded = func(a netip.Addr) bool { return a == netip.MustParseAddr("100.64.0.9") }
	if !TailnetOnlyActive() || !TailnetTrusted("100.64.0.9:8181") {
		t.Error("with the guard in, the tailnet is not trusted")
	}
	// The tailnet's address changes: the new one is not trusted until the guard is built for it.
	TailnetAddrs = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("100.64.0.10")} }
	if TailnetOnlyActive() || TailnetTrusted("100.64.0.10:8181") {
		t.Error("a new tailnet address is trusted before the guard is built for it")
	}
	if TailnetTrusted("192.0.2.50:8181") {
		t.Error("a home network address is trusted as the tailnet")
	}
}
