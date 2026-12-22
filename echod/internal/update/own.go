package update

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/netguard"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// An add-on of the owner's own (feature/addons, #966) is installed from an address the owner types on
// the setup page: one entry in the catalog's format, hosted anywhere, and the files it names. Nothing
// signs it, so what stands between the device and whoever answers at that address is the connection:
// https, checked against the image's roots and the owner's own certificate authority (lib/ownca), as
// the update source is. Plain http is taken only from the owner's own network, so an add-on can be
// tried from a laptop, and that is decided by the address each connection is actually made to, after
// the name is resolved and after every redirect, never by how the address was written.

// ErrOwnRefused is an address the rules above turn away: plain http to somewhere that is not the
// owner's network, the device itself, or a redirect that leaves them. Another try would be refused the
// same.
var ErrOwnRefused = errors.New("refused")

// MaxOwnAddress is how long an entry's address may be.
const MaxOwnAddress = 2048

// OwnAddress checks an address typed on the setup page for an add-on of the owner's own and returns it
// as it is kept: http or https, a host, no login in it and no fragment. Whether a plain http address is
// on the owner's network is not known from how it is written; the connection decides (ownDial).
func OwnAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("give the address of the add-on's entry")
	}
	if len(s) > MaxOwnAddress {
		return "", errors.New("the address is too long")
	}
	for _, r := range s {
		if r < 0x21 || r == 0x7f {
			return "", errors.New("the address cannot hold spaces or control characters")
		}
	}
	u, err := url.Parse(s)
	switch {
	case err != nil:
		return "", errors.New("that is not an address")
	case u.Scheme != "http" && u.Scheme != "https":
		return "", errors.New("the address has to start with https://, or with http:// for one on your own network")
	case u.Hostname() == "":
		return "", errors.New("the address needs a host")
	case u.User != nil:
		return "", errors.New("the address cannot carry a login")
	case u.Fragment != "" || strings.Contains(s, "#"):
		return "", errors.New("the address cannot have a fragment")
	}
	return u.String(), nil
}

// MaskAddress is an address as it is shown and logged: without its query, which may hold a token (a
// signed link, a private repository's download), and without a login, with "?…" where a query was so
// two addresses that differ only there are not shown as the same without a sign of it. The whole
// address is kept only where it is fetched from (the add-on's record).
func MaskAddress(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		// Not one this package would fetch; nothing after the first '?' is shown all the same.
		head, cut := raw, false
		if i := strings.IndexAny(head, "?#"); i >= 0 {
			head, cut = head[:i], true
		}
		// Nor a login: whatever stands before the last '@' of the authority goes.
		start := 0
		if i := strings.Index(head, "://"); i >= 0 {
			start = i + 3
		}
		end := len(head)
		if i := strings.IndexByte(head[start:], '/'); i >= 0 {
			end = start + i
		}
		if i := strings.LastIndexByte(head[start:end], '@'); i >= 0 {
			head = head[:start] + head[start+i+1:]
		}
		if cut {
			return head + "?…"
		}
		return head
	}
	had := u.RawQuery != "" || u.ForceQuery
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	if had {
		return u.String() + "?…"
	}
	return u.String()
}

// said is an address as an error or a log line says it under ctx: masked (MaskAddress) for a fetch of
// an add-on of the owner's own, whose address is the owner's to keep, and as it is for the updater's
// own files, whose addresses are public and are how a failed update is told from another.
func said(ctx context.Context, raw string) string {
	if hasClient(ctx) {
		return MaskAddress(raw)
	}
	return noLogin(raw)
}

// noLogin is raw without a login in it, which a custom update server's address may have: errors reach the
// log and Home Assistant.
func noLogin(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.User != nil {
		return MaskAddress(raw)
	}
	return raw
}

// saidErr is the http client's error under ctx, with the address in it masked as said masks one. The
// client names the address it was fetching in its error, and after a redirect that is the address
// redirected to, which is where a signed link's token is.
func saidErr(ctx context.Context, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if hasClient(ctx) {
			ue.URL = MaskAddress(ue.URL)
		} else {
			ue.URL = noLogin(ue.URL)
		}
	}
	return err
}

// PlainOwn is whether an address is plain http: one only the owner's own network may serve.
func PlainOwn(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && u.Scheme == "http"
}

// ownLAN is whether plain http may be spoken to ip: an address on the owner's own network. That is a
// private one, or one of a tailnet (addonapi.LANAddr, the rule an add-on's pictures are fetched by),
// or a link-local one, where a laptop plugged straight in or a .local name answers. A variable for the
// tests, whose servers are on loopback.
//
// 100.64.0.0/10 is in on purpose: it is where Tailscale puts a tailnet's devices, a laptop reached
// that way is the owner's as much as one on the Wi-Fi, and the rule is addonapi.LANAddr's, so the
// device has one answer to what the owner's network is. The same range is the shared address space an
// internet provider may number its customers from (RFC 6598), so on such a line plain http could
// reach the provider's side of the router; that is the price of the tailnet, and the entry and every
// file are still what the owner typed the address of and what its hashes pin.
var ownLAN = func(ip netip.Addr) bool {
	ip = ip.Unmap()
	return addonapi.LANAddr(ip) || ip.IsLinkLocalUnicast()
}

// ownSelf is whether ip is the device itself or no host at all, which nothing is fetched from over
// either scheme: an entry naming a file at the device's own loopback would have the daemon, as root,
// ask one of its own services for it. A variable for the tests.
//
// 0.0.0.0/8 is "this network": Linux takes 0.0.0.0 for the device itself, and nothing in the rest of
// it is a host to fetch from.
var ownSelf = func(ip net.IP) bool {
	return ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || thisNetwork(ip) || netguard.OwnIP(ip)
}

// thisNetwork is whether ip is in 0.0.0.0/8.
func thisNetwork(ip net.IP) bool {
	v4 := ip.To4()
	return v4 != nil && v4[0] == 0
}

// ownDial makes the connections for an add-on of the owner's own, each checked as it is made, on the
// address dialed: after the name is resolved (a .local name through the hosts file lib/localname
// keeps), once for every address tried, and again for every redirect, as each is a new connection.
// With plain set the address has to be on the owner's network as well.
func ownDial(plain bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{
		Timeout: 15 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("%w: %s is not an address", ErrOwnRefused, host)
			}
			if ownSelf(net.IP(ip.WithZone("").Unmap().AsSlice())) {
				return fmt.Errorf("%w: %s is this device, which an add-on is not fetched from", ErrOwnRefused, host)
			}
			if plain && !ownLAN(ip.WithZone("")) {
				return fmt.Errorf("%w: plain http is only for addresses on your own network, and %s is not one; use https", ErrOwnRefused, host)
			}
			return nil
		},
	}
	return d.DialContext
}

// ownTransport sends https through one transport and plain http through another, by the scheme of
// each request, a redirect's included: the two differ in which addresses they may connect to, and a
// transport cannot tell, as it dials, which scheme the connection is for.
type ownTransport struct {
	secure, plain http.RoundTripper
}

func (t ownTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	switch strings.ToLower(req.URL.Scheme) {
	case "https":
		// A redirect from plain http can arrive here first: certificates cannot be checked before the clock is set.
		if !clockSet() {
			if req.Body != nil {
				_ = req.Body.Close()
			}
			return nil, ErrClock
		}
		return t.secure.RoundTrip(req)
	case "http":
		return t.plain.RoundTrip(req)
	}
	if req.Body != nil {
		_ = req.Body.Close()
	}
	return nil, fmt.Errorf("%w: %s is neither https nor http", ErrOwnRefused, req.URL.Scheme)
}

// ownClient fetches an entry of the owner's own and the files it names. Over https it is the update
// source's transport again (publicTransport with own set): the image's roots and the owner's own
// certificate authority, never the diagnostics switch that skips certificate checks. Over plain http
// it reaches only the owner's network. Neither asks a proxy, which would make every connection one to
// the proxy, and the check of the address dialed a check of nothing.
var ownClient = &http.Client{
	Transport: ownTransport{
		secure: &publicTransport{own: true, dial: ownDial(false)},
		plain: &http.Transport{
			DialContext:           ownDial(true),
			ResponseHeaderTimeout: 30 * time.Second,
			MaxIdleConns:          2,
			IdleConnTimeout:       30 * time.Second,
		},
	},
	CheckRedirect: ownRedirect,
}

// ownRedirect is ownClient's rule for redirects, on top of the updater's own (checkRedirect, which
// stops after ten and refuses a first address on https going on over http): no hop goes from https to
// http, wherever in the chain, and none carries a login. Where a redirect may lead is otherwise what
// the address typed may be, and is checked the same way, as the connection is made (ownDial).
func ownRedirect(req *http.Request, via []*http.Request) error {
	if last := via[len(via)-1]; last.URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("%w: a redirect from https to %s", ErrOwnRefused, req.URL.Scheme)
	}
	if req.URL.User != nil {
		return fmt.Errorf("%w: a redirect to an address that carries a login", ErrOwnRefused)
	}
	return checkRedirect(req, via)
}

// clientKey is the context key a fetch finds its client under, when it is not the updater's own.
type clientKey struct{}

// withClient is ctx for a fetch made through c, whatever the address: get and download find it there.
// The client rides in the context because the download's tries, resumes and checks are the same for
// every file the device fetches, and only who it may be fetched from differs.
func withClient(ctx context.Context, c *http.Client) context.Context {
	return context.WithValue(ctx, clientKey{}, c)
}

// hasClient is whether ctx names a client of its own.
func hasClient(ctx context.Context) bool {
	_, ok := ctx.Value(clientKey{}).(*http.Client)
	return ok
}

// clientOf is the client to fetch with under ctx: the one ctx names, or the updater's
// (client).
func clientOf(ctx context.Context) *http.Client {
	if c, ok := ctx.Value(clientKey{}).(*http.Client); ok {
		return c
	}
	return client
}

// ownTimeout bounds the fetch of an entry: the setup page waits for it.
const ownTimeout = 30 * time.Second

// FetchOwn fetches the entry of an add-on of the owner's own from the address they gave, through
// ownClient, refusing anything over max bytes. plain is whether it came over plain http in the end,
// after every redirect, which only the owner's own network can have served (ownDial): an entry that
// came over https, from anywhere, even by way of the owner's network, names https downloads only
// (catalog.ParseEntry). Nothing is fetched over https before the clock is set, as certificates cannot
// be checked against it (ErrClock).
func FetchOwn(ctx context.Context, rawURL string, max int64) (b []byte, plain bool, err error) {
	if !PlainOwn(rawURL) && !clockSet() {
		return nil, false, ErrClock
	}
	ctx, cancel := context.WithTimeout(withClient(ctx, ownClient), ownTimeout)
	defer cancel()
	b, scheme, err := getAt(ctx, rawURL, max)
	return b, err == nil && strings.EqualFold(scheme, "http"), err
}

// DownloadOwn is Download for a file an entry of the owner's own names: fetched through ownClient, kept
// beside to until it is whole, and at to only once its size and SHA-256 are b's.
func DownloadOwn(ctx context.Context, b Binary, to string, progress func(float32)) error {
	if !PlainOwn(b.URL) && !clockSet() {
		return ErrClock
	}
	return download(withClient(ctx, ownClient), b, to, progress)
}
