package web

import (
	"net"
	"net/http"
	"net/netip"
	"path"
	"strings"
)

// RemoteSetup is whether the setup page may be reached from away over the tailnet now (feature/setup's
// Remote setup): the one exception to tailnetGate, and only for the page's own paths.
var RemoteSetup = func() bool { return false }

// remoteSetupRequest is whether a request from away is the setup page's while Remote setup is
// on. It has to ask for the device by its address: a name could be a site of somebody else's pointed at
// the device (DNS rebinding), with its script on the page once a browser was let in.
func remoteSetupRequest(r *http.Request) bool {
	return setupPath(r.URL.Path) && hostIsAddress(r.Host) && RemoteSetup()
}

// setupPath is whether a path is the setup page's own.
func setupPath(p string) bool { return p == "/setup" || strings.HasPrefix(p, "/setup/") }

// hostIsAddress is whether a Host header is an IP address, with or without a port. None at all is not:
// every browser sends one.
func hostIsAddress(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host, _, _ = strings.Cut(strings.Trim(host, "[]"), "%")
	return net.ParseIP(host) != nil
}

// SetupTailnetOnly is whether the setup page is kept to the tailnet (feature/setup's "Setup page over
// the tailnet only", off by default): the setting alone, which counts only while TailnetOnlyActive.
var SetupTailnetOnly = func() bool { return false }

// TailnetOnlyActive is whether the setup page is closed to the home network now: the setting is on, and
// the device is connected to a tailnet it can be reached on by an address of its own. With no tailnet
// (first setup, tailnet down, the add-on removed, Tailscale in userspace networking with no interface)
// it is false and the page opens on the home network as it always did: the setting can never lock the
// device out of its own page. Nor while the tailnet guard is not in (GuardUp): until it is, a host on the
// Wi-Fi could reach the device's tailnet address and pass for the tailnet, so the page stays as it is
// with no tailnet, and the guard's first round after the tailnet comes up closes it.
func TailnetOnlyActive() bool {
	return SetupTailnetOnly() && meshUp() && len(TailnetAddrs()) > 0 && GuardUp()
}

// TailnetOnlyAddr is this device's own tailnet address to open the page at while it is kept to the
// tailnet (TailnetOnlyActive), the IPv4 one first; empty when it is not.
func TailnetOnlyAddr() string {
	if !TailnetOnlyActive() {
		return ""
	}
	best := ""
	for _, a := range TailnetAddrs() {
		switch {
		case a.Is4():
			return a.String()
		case best == "":
			best = "[" + a.String() + "]"
		}
	}
	return best
}

// setupClosedToHome is whether a request is for the setup page's own paths while the page is closed to
// the home network (TailnetOnlyActive) and did not come in over the tailnet. Which way it came is the
// connection's own: the local address it reached has to be one of this device's on the tailnet
// (ToTailnet), the interface it arrived on, whatever the source says or a header claims; a source in
// the tailnet's range that reached a home address is the home network's. A connection that does not
// say what it reached is judged by its source (AwayRequest). The device's own loopback is not the home
// network and is let through.
func setupClosedToHome(r *http.Request) bool {
	if !setupPath(r.URL.Path) && !setupPath(path.Clean(r.URL.Path)) {
		return false
	}
	if !TailnetOnlyActive() {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	host, _, _ = strings.Cut(host, "%")
	if ip, err := netip.ParseAddr(host); err == nil && ip.Unmap().IsLoopback() {
		// A local reverse proxy forwarding the home network to the loopback would otherwise count as the
		// device itself: a request that says it was forwarded is the home network's.
		return Forwarded(r)
	}
	if a, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		return !TailnetTrusted(a.String())
	}
	return !AwayRequest(r)
}

// Forwarded is whether a request carries a proxy's marks of having come from somewhere else.
func Forwarded(r *http.Request) bool {
	for _, h := range []string{"X-Forwarded-For", "X-Real-Ip", "Forwarded"} {
		if len(r.Header.Values(h)) > 0 {
			return true
		}
	}
	return false
}
