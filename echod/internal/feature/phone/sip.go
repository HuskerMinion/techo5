package phone

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// registerFor is how long a registration lasts before it is renewed. Short enough that a device that
// went away stops being rung soon, and long enough not to be chatty.
const registerFor = 5 * time.Minute

// line is one signed-in SIP account: the user agent, its transport, and the calls through it.
type line struct {
	acct Account
	ep   endpoint
	ua   *sipgo.UserAgent
	dg   *diago.Diago
	prov *provider
	door *door // a UDP line's way in through the firewall for its server's calls (door.go)
}

// providerCiphers are what the TLS connection to the provider may use. VoIP.ms offers only RSA key
// exchange (TLS_RSA_WITH_AES_256_GCM_SHA384), which Go leaves out unless it is asked for by name. It
// is still encrypted and the certificate is still checked; what it lacks is forward secrecy, which the
// provider decides. The ECDHE suites come first so a provider that offers them gets them.
var providerCiphers = []uint16{
	tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
}

func newLineUA(acct Account, ep endpoint, localHost string) (*sipgo.UserAgent, error) {
	fromHost := localHost
	if ep.proxyAddr != "" {
		fromHost = ep.uriHost()
	}
	opts := []sipgo.UserAgentOption{
		// The From user is what the provider matches the account on, so it is the SIP username.
		// Keep the device's local IP as the From host when no outbound proxy is set so existing
		// accounts behave as before; use the registrar domain only when routing through an outbound
		// proxy so From carries the account's AOR rather than a LAN address.
		sipgo.WithUserAgent(acct.Username),
		sipgo.WithUserAgentHostname(fromHost),
		sipgo.WithUserAgenTLSConfig(&tls.Config{ServerName: ep.dialHost, CipherSuites: providerCiphers, MinVersion: tls.VersionTLS12}),
		sipgo.WithUserAgentTransportLayerOptions(sip.WithTransportLayerLogger(sipLogger())),
	}
	return sipgo.NewUA(opts...)
}

// open signs nothing in yet: it builds the user agent and starts answering what arrives on it.
// incoming is called for every call offered by the provider (provider.admits), on its own goroutine,
// and the call lasts as long as it runs.
func open(ctx context.Context, acct Account, incoming func(*diago.DialogServerSession)) (*line, error) {
	ep, err := acct.resolve()
	if err != nil {
		return nil, err
	}
	host, peer, err := localAddr(ep.dialHost, ep.dialPort)
	if err != nil {
		return nil, err
	}

	l := &line{acct: acct, ep: ep, prov: newProvider(ep.dialHost)}

	ua, err := newLineUA(acct, ep, host)
	if err != nil {
		return nil, err
	}
	l.ua = ua

	tr := diago.Transport{
		Transport: ep.transport,
		BindHost:  host,
		// When an outbound proxy does not insert Record-Route, keeping in-dialog requests (ACK,
		// BYE, CANCEL) aimed at the proxy's source address keeps them on the proxy path.
		RewriteContact: ep.proxyAddr != "",
	}
	if ep.transport == transportUDP {
		// The port is picked here rather than left to the kernel in diago: diago's ready callback
		// returns before sipgo records an ephemeral port, so read after ServeBackground it was at times
		// still 0, and the door (door.go) never opened (the release review of #849).
		tr.BindPort = freeUDPPort(host)
	} else {
		tr.BindPort = freeTCPPort(host) // known for the security check (listener.go)
	}
	if ep.secure() {
		// Calls arrive over the connection the registration keeps open, so nothing ever connects to
		// this listener; diago still starts one, and a TLS listener cannot start without a
		// certificate. A throwaway one, never shown to anyone.
		cert, err := throwawayCert()
		if err != nil {
			ua.Close()
			return nil, err
		}
		tr.TLSConf = &tls.Config{Certificates: []tls.Certificate{cert}}
		tr.MediaSRTP = 1 // SDES, which is what a provider offers alongside SIP over TLS
	}

	// The listener is on the home network, so anything there can send it an INVITE. An Echo's firewall
	// lets in only the provider: the registration's own connection, and for a UDP line its door
	// (door.go); a panel has no firewall of its own, so on a panel the check is made here
	// (checkCallSource): a call is only rung for when it came from the provider (or outbound proxy).
	offered := func(d *diago.DialogServerSession) {
		from := d.InviteRequest.MessageData.Source()
		if !l.prov.admits(from) {
			slog.Warn("phone: refused a call that did not come from the provider", "from", from)
			_ = d.Respond(sip.StatusForbidden, "Forbidden", nil)
			return
		}
		incoming(d)
	}

	quiet := slog.New(slog.NewTextHandler(slogWriter{}, &slog.HandlerOptions{Level: slog.LevelWarn}))
	l.dg = diago.NewDiago(ua, diago.WithTransport(tr), diago.WithLogger(quiet))
	if err := l.dg.ServeBackground(ctx, offered); err != nil {
		ua.Close()
		return nil, fmt.Errorf("phone: listening: %w", err)
	}
	if ep.transport == transportUDP {
		if tr.BindPort == 0 {
			slog.Warn("phone: no free port was found for the UDP line's listener; its calls may not get through the firewall")
		}
		l.door = openDoor(peer, tr.BindPort)
	} else {
		recordPort(tr.BindPort)
	}
	return l, nil
}

// freeUDPPort is a UDP port free on host, found by binding one and letting it go, or 0 (the kernel then
// picks one in diago, unknown to the door).
func freeUDPPort(host string) int {
	c, err := net.ListenPacket("udp", net.JoinHostPort(host, "0"))
	if err != nil {
		return 0
	}
	defer c.Close()
	if a, ok := c.LocalAddr().(*net.UDPAddr); ok {
		return a.Port
	}
	return 0
}

func (l *line) close() {
	l.door.close()
	l.ua.Close()
	if l.ep.transport != transportUDP {
		forgetPort()
	}
}

func (ep endpoint) uri(user string) (sip.Uri, error) {
	var u sip.Uri
	s := fmt.Sprintf("sip:%s@%s", user, net.JoinHostPort(ep.serverHost, strconv.Itoa(ep.serverPort)))
	if ep.transport != transportUDP {
		s += ";transport=" + ep.transport
	}
	err := sip.ParseUri(s, &u)
	return u, err
}

// applyProxy directs req to outbound_proxy without changing its request URI or To/From headers.
func (ep endpoint) applyProxy(req *sip.Request) {
	if ep.proxyAddr != "" {
		req.SetDestination(ep.proxyAddr)
	}
}

func (ep endpoint) registerOptions(password string, onRegistered func()) diago.RegisterOptions {
	return diago.RegisterOptions{
		Username:      ep.authUser,
		Password:      password,
		ProxyHost:     ep.proxyAddr,
		Expiry:        registerFor,
		RetryInterval: 30 * time.Second,
		OnRegistered:  onRegistered,
	}
}

func (l *line) uri(user string) (sip.Uri, error) { return l.ep.uri(user) }

// register keeps the account signed in until ctx ends, and signs it out then. registered is called
// each time the provider accepts it.
func (l *line) register(ctx context.Context, registered func()) error {
	u, err := l.uri(l.acct.Username)
	if err != nil {
		return err
	}
	// RetryInterval is also how often diago registers again. On the first registration a UDP line's
	// door is checked and put back if it has gone (door.keep).
	return l.dg.Register(ctx, u, l.ep.registerOptions(l.acct.Password, func() {
		l.door.keep()
		registered()
	}))
}

// dial places a call and returns once it is answered, refused, or ctx ends. Meanwhile the far end's
// network is listened to: ringing is called when it says the far end rings with nothing to hear (a 180,
// or a 183 without media), and early when it sends audio of its own before the answer (a 183 with
// media: its ringing tone, or an announcement such as "the number you have dialed is not available"),
// with the media to play it from. Either may be called more than once, and neither once the call is
// answered.
func (l *line) dial(ctx context.Context, number string, ringing func(), early func(*diago.DialogMedia)) (*diago.DialogClientSession, error) {
	u, err := l.uri(number)
	if err != nil {
		return nil, err
	}
	d, err := l.dg.NewDialog(u, diago.NewDialogOptions{Transport: l.ep.transport})
	if err != nil {
		return nil, err
	}
	l.ep.applyProxy(d.InviteRequest)
	onResponse := func(res *sip.Response) error {
		if res.StatusCode == sip.StatusRinging || (res.StatusCode == sip.StatusSessionInProgress && len(res.Body()) == 0) {
			ringing()
		}
		return nil
	}
	err = d.Invite(ctx, diago.InviteClientOptions{
		Username:         l.ep.authUser,
		Password:         l.acct.Password,
		OnResponse:       onResponse,
		EarlyMediaDetect: true,
	})
	if errors.Is(err, diago.ErrClientEarlyMedia) {
		// The media is set up already: it plays until the far end answers, and the call goes on.
		early(&d.DialogMedia)
		err = d.WaitAnswer(ctx, sipgo.AnswerOptions{
			Username:   l.ep.authUser,
			Password:   l.acct.Password,
			OnResponse: onResponse,
		})
	}
	if err == nil {
		err = d.Ack(ctx)
	}
	if err != nil {
		return nil, errors.Join(err, d.Close())
	}
	return d, nil
}

// localAddr is the address this device reaches the provider (or its outbound proxy) from, which is
// what goes into the call's media description. The provider sees past it (the home router's
// address), but it has to be one the device really has. peer is the address it is reached at.
func localAddr(target string, port int) (host string, peer net.IP, err error) {
	c, err := net.Dial("udp", net.JoinHostPort(target, strconv.Itoa(port)))
	if err != nil {
		return "", nil, fmt.Errorf("phone: reaching %s: %w", target, err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String(), c.RemoteAddr().(*net.UDPAddr).IP, nil
}

// providerLookup bounds the lookup of the provider's addresses when a call comes in.
const providerLookup = 5 * time.Second

// provider is where calls may come from: the addresses the server's name resolves to, looked up when
// the call arrives so a provider that moves is still recognized, and every address it has been seen at
// before, in earlier lookups. When the lookup fails those are what a call is checked against, so a
// broken name server does not refuse the provider. A response's source is never taken for the
// provider's: anything on the home network can send the listener a REGISTER's 200 it never asked for.
type provider struct {
	server string
	lookup func(ctx context.Context, host string) ([]net.IPAddr, error)

	mu    sync.Mutex
	known map[string]bool // net.IP.String of each address seen
}

func newProvider(server string) *provider {
	return &provider{server: server, lookup: net.DefaultResolver.LookupIPAddr, known: map[string]bool{}}
}

// admits is whether a call offered from source is rung for. Only a panel checks (checkCallSource).
func (p *provider) admits(source string) bool {
	return !checkCallSource || p.from(source)
}

// from is whether a request's source, the address it arrived from (host:port), is one of the
// provider's. A call over TLS arrives on the registration's own connection, and one over UDP from the
// server the registration went to.
func (p *provider) from(source string) bool {
	host, _, err := net.SplitHostPort(source)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if s := net.ParseIP(p.server); s != nil {
		return s.Equal(ip)
	}
	ctx, cancel := context.WithTimeout(context.Background(), providerLookup)
	defer cancel()
	addrs, err := p.lookup(ctx, p.server)
	if err != nil {
		slog.Warn("phone: looking up the provider for a call, going by where it was seen before", "server", p.server, "err", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range addrs {
		p.known[a.IP.String()] = true
	}
	return p.known[ip.String()]
}

// fromProvider is provider.from for a provider not seen before.
func fromProvider(server, source string) bool {
	return newProvider(server).from(source)
}

func throwawayCert() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(10 * 365 * 24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// slogWriter sends the library's own warnings to the daemon's log, one line each.
type slogWriter struct{}

func (slogWriter) Write(b []byte) (int, error) {
	slog.Warn("phone: sip", "said", strings.TrimSpace(string(b)))
	return len(b), nil
}
