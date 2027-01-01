package phone

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// A call is rung for only when it came from the provider: the listener is on the home network, and on
// a panel nothing in front of it keeps anyone else's INVITE out.
func TestOnlyTheProviderRings(t *testing.T) {
	for _, c := range []struct {
		server, source string
		want           bool
	}{
		{"192.0.2.10", "192.0.2.10:5060", true},
		{"192.0.2.10", "192.0.2.10:40123", true},
		{"192.0.2.10", "[::ffff:192.0.2.10]:5061", true},
		{"192.0.2.10", "198.51.100.7:5060", false},
		{"192.0.2.10", "203.0.113.20:5060", false},
		{"2001:db8::5", "[2001:db8::5]:5061", true},
		{"2001:db8::5", "[2001:db8::6]:5061", false},
		{"localhost", "127.0.0.1:5061", true},
		{"localhost", "192.0.2.10:5061", false},
		{"192.0.2.10", "", false},
		{"192.0.2.10", "192.0.2.10", false},
		{"192.0.2.10", "provider.example:5060", false},
	} {
		if got := fromProvider(c.server, c.source); got != c.want {
			t.Errorf("a call from %q with the provider at %q: rung %v, want %v", c.source, c.server, got, c.want)
		}
	}
}

// The provider's addresses are remembered from each lookup, and a call is checked against them when
// the lookup fails: a name server that is down when the call arrives does not refuse the provider's
// call.
func TestTheProviderIsRememberedWhenTheLookupFails(t *testing.T) {
	p := newProvider("sip.provider.example")
	answer := []net.IPAddr{{IP: net.ParseIP("192.0.2.10")}}
	var down error
	p.lookup = func(context.Context, string) ([]net.IPAddr, error) { return answer, down }

	if !p.from("192.0.2.10:5061") {
		t.Fatal("a call from the address the lookup gave was refused")
	}
	answer = []net.IPAddr{{IP: net.ParseIP("192.0.2.11")}}
	if !p.from("192.0.2.10:5061") {
		t.Error("the provider moved, and a call from where it was looked up before was refused")
	}

	answer, down = nil, errors.New("no name server")
	for _, c := range []struct {
		source string
		want   bool
	}{
		{"192.0.2.10:5061", true},
		{"192.0.2.11:5060", true},
		{"192.0.2.99:5061", false},
	} {
		if got := p.from(c.source); got != c.want {
			t.Errorf("with the lookup down, a call from %s: rung %v, want %v", c.source, got, c.want)
		}
	}
}

func TestEndpointURIByteIdenticalDefaults(t *testing.T) {
	tests := []struct {
		name string
		acct Account
		user string
		want string
	}{
		{
			name: "default TLS",
			acct: Account{Server: "chicago1.voip.ms", Username: "100000_kitchen", Password: "secret"},
			user: "100000_kitchen",
			want: "sip:100000_kitchen@chicago1.voip.ms:5061;transport=tls",
		},
		{
			name: "plain UDP",
			acct: Account{Server: "fritz.box", Username: "echo", Password: "secret", Plain: true},
			user: "echo",
			want: "sip:echo@fritz.box:5060",
		},
		{
			name: "TCP with custom port",
			acct: Account{Server: "pbx.example:5070", Username: "100", Password: "secret", Transport: "tcp"},
			user: "101",
			want: "sip:101@pbx.example:5070;transport=tcp",
		},
		{
			name: "IPv6 with explicit port",
			acct: Account{Server: "[2001:db8::5]:5060", Username: "100", Password: "secret", Transport: "udp"},
			user: "100",
			want: "sip:100@[2001:db8::5]:5060",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ep, err := tc.acct.resolve()
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			u, err := ep.uri(tc.user)
			if err != nil {
				t.Fatalf("uri: %v", err)
			}
			if got := u.String(); got != tc.want {
				t.Errorf("uri = %q, want %q", got, tc.want)
			}
		})
	}
}

type capturedSIPRequest struct {
	req  *sip.Request
	dest string
}

type fakeClientTx struct {
	res  chan *sip.Response
	done chan struct{}
}

var _ sip.ClientTransaction = (*fakeClientTx)(nil)

func newFakeClientTx(res *sip.Response) *fakeClientTx {
	ch := make(chan *sip.Response, 1)
	ch <- res
	return &fakeClientTx{res: ch, done: make(chan struct{})}
}

func (tx *fakeClientTx) Terminate()                             {}
func (tx *fakeClientTx) OnTerminate(sip.FnTxTerminate) bool     { return false }
func (tx *fakeClientTx) Done() <-chan struct{}                  { return tx.done }
func (tx *fakeClientTx) Err() error                             { return nil }
func (tx *fakeClientTx) Responses() <-chan *sip.Response        { return tx.res }
func (tx *fakeClientTx) OnRetransmission(sip.FnTxResponse) bool { return false }

type fakeRequester struct {
	sent    []capturedSIPRequest
	respond func(call int, req *sip.Request) *sip.Response
}

var _ sipgo.ClientTransactionRequester = (*fakeRequester)(nil)

func (f *fakeRequester) Request(_ context.Context, req *sip.Request) (sip.ClientTransaction, error) {
	call := len(f.sent)
	f.sent = append(f.sent, capturedSIPRequest{
		req:  req.Clone(),
		dest: req.Destination(),
	})
	return newFakeClientTx(f.respond(call, req)), nil
}

const testLocalHost = "198.51.100.20"

func newTestDiago(t *testing.T, acct Account, ep endpoint, req *fakeRequester) *diago.Diago {
	t.Helper()
	ua, err := newLineUA(acct, ep, testLocalHost)
	if err != nil {
		t.Fatalf("newLineUA: %v", err)
	}
	t.Cleanup(func() { ua.Close() })

	cli, err := sipgo.NewClient(ua, sipgo.WithClientHostname(testLocalHost), sipgo.WithClientPort(5060))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	cli.TxRequester = req

	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	return diago.NewDiago(ua,
		diago.WithClient(cli),
		diago.WithLogger(quiet),
		diago.WithTransport(diago.Transport{
			Transport:      ep.transport,
			BindHost:       testLocalHost,
			BindPort:       5060,
			RewriteContact: ep.proxyAddr != "",
		}),
	)
}

func TestFromHeaderHost(t *testing.T) {
	tests := []struct {
		name         string
		acct         Account
		wantFromHost string
		wantToHost   string
	}{
		{
			name: "without outbound proxy uses local IP",
			acct: Account{
				Server:   "chicago1.voip.ms",
				Username: "100000_kitchen",
				Password: "secret",
			},
			wantFromHost: testLocalHost,
			wantToHost:   "chicago1.voip.ms",
		},
		{
			name: "with outbound proxy uses registrar domain",
			acct: Account{
				Server:        "example.3cx.cloud",
				Username:      "100",
				Password:      "secret",
				OutboundProxy: "198.51.100.10:5060",
				Transport:     "udp",
			},
			wantFromHost: "example.3cx.cloud",
			wantToHost:   "example.3cx.cloud",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ep, err := tc.acct.resolve()
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			ua, err := newLineUA(tc.acct, ep, testLocalHost)
			if err != nil {
				t.Fatalf("newLineUA: %v", err)
			}
			t.Cleanup(func() { ua.Close() })

			if got := ua.Hostname(); got != tc.wantFromHost {
				t.Errorf("ua.Hostname() = %q, want %q", got, tc.wantFromHost)
			}

			cli, err := sipgo.NewClient(ua, sipgo.WithClientHostname(testLocalHost), sipgo.WithClientPort(5060))
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			u, err := ep.uri("101")
			if err != nil {
				t.Fatalf("uri: %v", err)
			}
			req := sip.NewRequest(sip.INVITE, u)
			if err := sipgo.ClientRequestBuild(cli, req); err != nil {
				t.Fatalf("ClientRequestBuild: %v", err)
			}
			if from := req.From(); from == nil || from.Address.User != tc.acct.Username || from.Address.Host != tc.wantFromHost {
				t.Errorf("From = %v, want %s@%s", from, tc.acct.Username, tc.wantFromHost)
			}
			if to := req.To(); to == nil || to.Address.User != "101" || to.Address.Host != tc.wantToHost {
				t.Errorf("To = %v, want 101@%s", to, tc.wantToHost)
			}
		})
	}
}

func TestRegisterOutboundProxyAndAuthID(t *testing.T) {
	tests := []struct {
		name         string
		acct         Account
		wantReqURI   string
		wantDest     string
		wantFromUser string
		wantFromHost string
		wantToHost   string
		wantAuthUser string
	}{
		{
			name: "outbound proxy and auth_id",
			acct: Account{
				Server:        "example.3cx.cloud",
				Username:      "100",
				Password:      "secret",
				AuthID:        "auth100",
				OutboundProxy: "198.51.100.10:5060",
				Transport:     "udp",
			},
			wantReqURI:   "sip:example.3cx.cloud:5060",
			wantDest:     "198.51.100.10:5060",
			wantFromUser: "100",
			wantFromHost: "example.3cx.cloud",
			wantToHost:   "example.3cx.cloud",
			wantAuthUser: "auth100",
		},
		{
			name: "defaults without proxy or auth_id",
			acct: Account{
				Server:   "chicago1.voip.ms",
				Username: "100000_kitchen",
				Password: "secret",
			},
			wantReqURI:   "sip:chicago1.voip.ms:5061;transport=tls",
			wantDest:     "chicago1.voip.ms:5061",
			wantFromUser: "100000_kitchen",
			wantFromHost: testLocalHost,
			wantToHost:   "chicago1.voip.ms",
			wantAuthUser: "100000_kitchen",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ep, err := tc.acct.resolve()
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			fake := &fakeRequester{
				respond: func(call int, req *sip.Request) *sip.Response {
					if call == 0 {
						res := sip.NewResponseFromRequest(req, sip.StatusUnauthorized, "Unauthorized", nil)
						res.AppendHeader(sip.NewHeader("WWW-Authenticate", `Digest realm="3CXPhoneSystem", nonce="nonce123", algorithm=MD5`))
						res.SetSource(tc.wantDest)
						return res
					}
					res := sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil)
					res.SetSource(tc.wantDest)
					return res
				},
			}
			dg := newTestDiago(t, tc.acct, ep, fake)

			u, err := ep.uri(tc.acct.Username)
			if err != nil {
				t.Fatalf("uri: %v", err)
			}
			var registered bool
			tx, err := dg.RegisterTransaction(context.Background(), u, ep.registerOptions(tc.acct.Password, func() {
				registered = true
			}))
			if err != nil {
				t.Fatalf("RegisterTransaction: %v", err)
			}
			if err := tx.Register(context.Background()); err != nil {
				t.Fatalf("Register: %v", err)
			}
			if !registered {
				t.Fatal("OnRegistered was not called")
			}
			if len(fake.sent) != 2 {
				t.Fatalf("sent %d REGISTER requests, want 2 (initial + digest retry)", len(fake.sent))
			}

			for i, sent := range fake.sent {
				if got := sent.req.Recipient.String(); got != tc.wantReqURI {
					t.Errorf("req[%d] Request-URI = %q, want %q", i, got, tc.wantReqURI)
				}
				if sent.dest != tc.wantDest {
					t.Errorf("req[%d] destination = %q, want %q", i, sent.dest, tc.wantDest)
				}
				if from := sent.req.From(); from == nil || from.Address.User != tc.wantFromUser || from.Address.Host != tc.wantFromHost {
					t.Errorf("req[%d] From = %v, want %s@%s", i, from, tc.wantFromUser, tc.wantFromHost)
				}
				if to := sent.req.To(); to == nil || to.Address.User != tc.wantFromUser || to.Address.Host != tc.wantToHost {
					t.Errorf("req[%d] To = %v, want %s@%s", i, to, tc.wantFromUser, tc.wantToHost)
				}
			}

			auth := fake.sent[1].req.GetHeader("Authorization")
			if auth == nil {
				t.Fatal("retried REGISTER missing Authorization header")
			}
			wantDigestUser := `username="` + tc.wantAuthUser + `"`
			if !strings.Contains(auth.Value(), wantDigestUser) {
				t.Errorf("Authorization = %q, want %s", auth.Value(), wantDigestUser)
			}
			if tc.wantAuthUser != tc.wantFromUser && strings.Contains(auth.Value(), `username="`+tc.wantFromUser+`"`) {
				t.Errorf("Authorization used SIP username instead of auth_id: %q", auth.Value())
			}
		})
	}
}

func TestInviteOutboundProxyAndAuthID(t *testing.T) {
	acct := Account{
		Server:        "example.3cx.cloud",
		Username:      "100",
		Password:      "secret",
		AuthID:        "auth100",
		OutboundProxy: "198.51.100.10:5060",
		Transport:     "udp",
	}
	ep, err := acct.resolve()
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	fake := &fakeRequester{
		respond: func(call int, req *sip.Request) *sip.Response {
			if call == 0 {
				res := sip.NewResponseFromRequest(req, sip.StatusProxyAuthRequired, "Proxy Authentication Required", nil)
				res.AppendHeader(sip.NewHeader("Proxy-Authenticate", `Digest realm="3CXPhoneSystem", nonce="nonce456", algorithm=MD5`))
				res.SetSource("198.51.100.10:5060")
				return res
			}
			res := sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil)
			res.SetSource("198.51.100.10:5060")
			return res
		},
	}
	dg := newTestDiago(t, acct, ep, fake)

	u, err := ep.uri("101")
	if err != nil {
		t.Fatalf("uri: %v", err)
	}
	d, err := dg.NewDialog(u, diago.NewDialogOptions{Transport: ep.transport})
	if err != nil {
		t.Fatalf("NewDialog: %v", err)
	}
	ep.applyProxy(d.InviteRequest)
	d.InviteRequest.AppendHeader(&d.UA.ContactHDR)
	if err := sipgo.ClientRequestBuild(d.UA.Client, d.InviteRequest); err != nil {
		t.Fatalf("ClientRequestBuild: %v", err)
	}
	if err := d.DialogClientSession.Invite(context.Background()); err != nil {
		t.Fatalf("Invite: %v", err)
	}
	if err := d.DialogClientSession.WaitAnswer(context.Background(), sipgo.AnswerOptions{
		Username: ep.authUser,
		Password: acct.Password,
	}); err != nil {
		t.Fatalf("WaitAnswer: %v", err)
	}

	if len(fake.sent) != 2 {
		t.Fatalf("sent %d INVITE requests, want 2 (initial + proxy-auth retry)", len(fake.sent))
	}
	for i, sent := range fake.sent {
		if got := sent.req.Recipient.String(); got != "sip:101@example.3cx.cloud:5060" {
			t.Errorf("req[%d] Request-URI = %q, want %q", i, got, "sip:101@example.3cx.cloud:5060")
		}
		if sent.dest != "198.51.100.10:5060" {
			t.Errorf("req[%d] destination = %q, want %q", i, sent.dest, "198.51.100.10:5060")
		}
		if from := sent.req.From(); from == nil || from.Address.User != "100" || from.Address.Host != "example.3cx.cloud" {
			t.Errorf("req[%d] From = %v, want 100@example.3cx.cloud", i, from)
		}
		if to := sent.req.To(); to == nil || to.Address.User != "101" || to.Address.Host != "example.3cx.cloud" {
			t.Errorf("req[%d] To = %v, want 101@example.3cx.cloud", i, to)
		}
	}

	auth := fake.sent[1].req.GetHeader("Proxy-Authorization")
	if auth == nil {
		t.Fatal("retried INVITE missing Proxy-Authorization header")
	}
	if !strings.Contains(auth.Value(), `username="auth100"`) {
		t.Errorf("Proxy-Authorization = %q, want username=\"auth100\"", auth.Value())
	}
	if strings.Contains(auth.Value(), `username="100"`) {
		t.Errorf("Proxy-Authorization used SIP username instead of auth_id: %q", auth.Value())
	}
}
