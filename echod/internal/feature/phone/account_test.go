package phone

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAccountDefaultsAndResolve(t *testing.T) {
	tests := []struct {
		name           string
		acct           Account
		wantTransport  string
		wantServerHost string
		wantServerPort int
		wantProxyAddr  string
		wantDialHost   string
		wantDialPort   int
		wantAuthUser   string
		wantSecure     bool
	}{
		{
			name:           "legacy TLS default",
			acct:           Account{Server: "chicago1.voip.ms", Username: "100000_kitchen", Password: "secret"},
			wantTransport:  "tls",
			wantServerHost: "chicago1.voip.ms",
			wantServerPort: 5061,
			wantProxyAddr:  "",
			wantDialHost:   "chicago1.voip.ms",
			wantDialPort:   5061,
			wantAuthUser:   "100000_kitchen",
			wantSecure:     true,
		},
		{
			name:           "legacy plain UDP",
			acct:           Account{Server: "fritz.box", Username: "echo", Password: "secret", Plain: true},
			wantTransport:  "udp",
			wantServerHost: "fritz.box",
			wantServerPort: 5060,
			wantProxyAddr:  "",
			wantDialHost:   "fritz.box",
			wantDialPort:   5060,
			wantAuthUser:   "echo",
			wantSecure:     false,
		},
		{
			name:           "explicit tcp default port",
			acct:           Account{Server: "pbx.example", Username: "100", Password: "secret", Transport: "TCP"},
			wantTransport:  "tcp",
			wantServerHost: "pbx.example",
			wantServerPort: 5060,
			wantProxyAddr:  "",
			wantDialHost:   "pbx.example",
			wantDialPort:   5060,
			wantAuthUser:   "100",
			wantSecure:     false,
		},
		{
			name:           "explicit tls overrides legacy plain",
			acct:           Account{Server: "chicago1.voip.ms:5062", Username: "100", Password: "secret", Transport: " tls ", Plain: true},
			wantTransport:  "tls",
			wantServerHost: "chicago1.voip.ms",
			wantServerPort: 5062,
			wantProxyAddr:  "",
			wantDialHost:   "chicago1.voip.ms",
			wantDialPort:   5062,
			wantAuthUser:   "100",
			wantSecure:     true,
		},
		{
			name: "3CX with SBC outbound proxy and auth_id",
			acct: Account{
				Server:        "example.3cx.cloud",
				Username:      "100",
				Password:      "secret",
				AuthID:        "auth100",
				OutboundProxy: "198.51.100.10:5060",
				Transport:     "udp",
			},
			wantTransport:  "udp",
			wantServerHost: "example.3cx.cloud",
			wantServerPort: 5060,
			wantProxyAddr:  "198.51.100.10:5060",
			wantDialHost:   "198.51.100.10",
			wantDialPort:   5060,
			wantAuthUser:   "auth100",
			wantSecure:     false,
		},
		{
			name: "outbound proxy without port inherits transport default",
			acct: Account{
				Server:        "example.3cx.cloud:5070",
				Username:      "100",
				Password:      "secret",
				OutboundProxy: "sbc.lan",
				Transport:     "udp",
			},
			wantTransport:  "udp",
			wantServerHost: "example.3cx.cloud",
			wantServerPort: 5070,
			wantProxyAddr:  "sbc.lan:5060",
			wantDialHost:   "sbc.lan",
			wantDialPort:   5060,
			wantAuthUser:   "100",
			wantSecure:     false,
		},
		{
			name: "IPv6 server and proxy",
			acct: Account{
				Server:        "[2001:db8::5]:5062",
				Username:      "100",
				Password:      "secret",
				OutboundProxy: "2001:db8::10",
				Transport:     "tls",
			},
			wantTransport:  "tls",
			wantServerHost: "2001:db8::5",
			wantServerPort: 5062,
			wantProxyAddr:  "[2001:db8::10]:5061",
			wantDialHost:   "2001:db8::10",
			wantDialPort:   5061,
			wantAuthUser:   "100",
			wantSecure:     true,
		},
		{
			name:           "bracketed IPv6 without port",
			acct:           Account{Server: "[2001:db8::5]", Username: "100", Password: "secret", Transport: "udp"},
			wantTransport:  "udp",
			wantServerHost: "2001:db8::5",
			wantServerPort: 5060,
			wantProxyAddr:  "",
			wantDialHost:   "2001:db8::5",
			wantDialPort:   5060,
			wantAuthUser:   "100",
			wantSecure:     false,
		},
		{
			name:           "auth_id with domain format",
			acct:           Account{Server: "pbx.example", Username: "100", Password: "secret", AuthID: "100@pbx.example"},
			wantTransport:  "tls",
			wantServerHost: "pbx.example",
			wantServerPort: 5061,
			wantProxyAddr:  "",
			wantDialHost:   "pbx.example",
			wantDialPort:   5061,
			wantAuthUser:   "100@pbx.example",
			wantSecure:     true,
		},
		{
			name:           "username with at sign and punctuation",
			acct:           Account{Server: "pbx.example", Username: "100@pbx.example", Password: "secret"},
			wantTransport:  "tls",
			wantServerHost: "pbx.example",
			wantServerPort: 5061,
			wantProxyAddr:  "",
			wantDialHost:   "pbx.example",
			wantDialPort:   5061,
			wantAuthUser:   "100@pbx.example",
			wantSecure:     true,
		},
		{
			name:           "server hostname with underscore",
			acct:           Account{Server: "my_pbx.lan:5060", Username: "100", Password: "secret", Transport: "udp"},
			wantTransport:  "udp",
			wantServerHost: "my_pbx.lan",
			wantServerPort: 5060,
			wantProxyAddr:  "",
			wantDialHost:   "my_pbx.lan",
			wantDialPort:   5060,
			wantAuthUser:   "100",
			wantSecure:     false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			norm, err := normalizeAccount(tc.acct)
			if err != nil {
				t.Fatalf("normalizeAccount: %v", err)
			}
			ep, err := norm.resolve()
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if ep.transport != tc.wantTransport {
				t.Errorf("transport = %q, want %q", ep.transport, tc.wantTransport)
			}
			if ep.serverHost != tc.wantServerHost || ep.serverPort != tc.wantServerPort {
				t.Errorf("server = %s:%d, want %s:%d", ep.serverHost, ep.serverPort, tc.wantServerHost, tc.wantServerPort)
			}
			if ep.proxyAddr != tc.wantProxyAddr {
				t.Errorf("proxyAddr = %q, want %q", ep.proxyAddr, tc.wantProxyAddr)
			}
			if ep.dialHost != tc.wantDialHost || ep.dialPort != tc.wantDialPort {
				t.Errorf("dial = %s:%d, want %s:%d", ep.dialHost, ep.dialPort, tc.wantDialHost, tc.wantDialPort)
			}
			if ep.authUser != tc.wantAuthUser {
				t.Errorf("authUser = %q, want %q", ep.authUser, tc.wantAuthUser)
			}
			if ep.secure() != tc.wantSecure {
				t.Errorf("secure = %v, want %v", ep.secure(), tc.wantSecure)
			}
		})
	}
}

func TestAccountValidation(t *testing.T) {
	base := Account{Server: "chicago1.voip.ms", Username: "100", Password: "secret"}
	overField := strings.Repeat("a", maxAccountFieldLen+1)
	overPass := strings.Repeat("p", maxPasswordLen+1)

	tests := []struct {
		name string
		mod  func(*Account)
		want string
	}{
		{"missing server", func(a *Account) { a.Server = "" }, "server, a username and a password"},
		{"missing password", func(a *Account) { a.Password = "" }, "server, a username and a password"},
		{"invalid transport", func(a *Account) { a.Transport = "ws" }, "must be udp, tcp or tls"},
		{"server scheme sip", func(a *Account) { a.Server = "sip:chicago1.voip.ms" }, "without a scheme"},
		{"server scheme url", func(a *Account) { a.Server = "tls://chicago1.voip.ms" }, "without a scheme"},
		{"proxy scheme", func(a *Account) { a.OutboundProxy = "udp://198.51.100.10:5060" }, "without a scheme"},
		{"server empty port", func(a *Account) { a.Server = "pbx.example:" }, "empty port"},
		{"server port zero", func(a *Account) { a.Server = "pbx.example:0" }, "between 1 and 65535"},
		{"server port too high", func(a *Account) { a.Server = "pbx.example:65536" }, "between 1 and 65535"},
		{"server port non-numeric", func(a *Account) { a.Server = "pbx.example:sip" }, "between 1 and 65535"},
		{"server port signed", func(a *Account) { a.Server = "pbx.example:+5060" }, "between 1 and 65535"},
		{"server missing host", func(a *Account) { a.Server = ":5060" }, "not a valid host"},
		{"server malformed ipv4", func(a *Account) { a.Server = "198.51.100.999" }, "not a valid host"},
		{"server leading hyphen", func(a *Account) { a.Server = "-pbx.example" }, "not a valid host"},
		{"server trailing dot", func(a *Account) { a.Server = "pbx.example." }, "not a valid host"},
		{"server ipv4 in brackets", func(a *Account) { a.Server = "[198.51.100.10]:5060" }, "invalid IPv6"},
		{"server spaces", func(a *Account) { a.Server = "pbx example" }, "invalid characters"},
		{"proxy invalid port", func(a *Account) { a.OutboundProxy = "198.51.100.10:99999" }, "between 1 and 65535"},
		{"proxy control char", func(a *Account) { a.OutboundProxy = "sbc\nlan" }, "invalid characters"},
		{"server too long", func(a *Account) { a.Server = overField }, "too long"},
		{"username too long", func(a *Account) { a.Username = overField }, "too long"},
		{"password too long", func(a *Account) { a.Password = overPass }, "too long"},
		{"auth_id too long", func(a *Account) { a.AuthID = overField }, "too long"},
		{"proxy too long", func(a *Account) { a.OutboundProxy = overField }, "too long"},
		{"username with space", func(a *Account) { a.Username = "user 100" }, "invalid characters"},
		{"username with control char", func(a *Account) { a.Username = "user\n100" }, "invalid characters"},
		{"username with del", func(a *Account) { a.Username = "user\x7f100" }, "invalid characters"},
		{"username with quote", func(a *Account) { a.Username = `user"100` }, "invalid characters"},
		{"username with lt", func(a *Account) { a.Username = "user<100" }, "invalid characters"},
		{"username with gt", func(a *Account) { a.Username = "user>100" }, "invalid characters"},
		{"username with backslash", func(a *Account) { a.Username = `user\100` }, "invalid characters"},
		{"auth_id with quote", func(a *Account) { a.AuthID = `auth"100` }, "invalid characters"},
		{"auth_id with newline", func(a *Account) { a.AuthID = "auth\n100" }, "invalid characters"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := base
			tc.mod(&a)
			_, err := normalizeAccount(a)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}

func TestAccountPersistenceAndLegacyLoad(t *testing.T) {
	prev := accountPath
	accountPath = filepath.Join(t.TempDir(), "phone.json")
	t.Cleanup(func() { accountPath = prev })

	// An account saved by an older version (no auth_id, outbound_proxy or transport) loads unchanged
	// and keeps the previous TLS/5061 defaults.
	legacyJSON := `{"server":"chicago1.voip.ms","username":"100000_kitchen","password":"secret"}`
	if err := os.WriteFile(accountPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadAccount()
	if err != nil {
		t.Fatalf("loadAccount legacy: %v", err)
	}
	ep, err := got.resolve()
	if err != nil {
		t.Fatalf("resolve legacy: %v", err)
	}
	if ep.transport != "tls" || ep.serverHost != "chicago1.voip.ms" || ep.serverPort != 5061 || ep.proxyAddr != "" || ep.authUser != "100000_kitchen" {
		t.Errorf("legacy resolved to %+v", ep)
	}

	// Saving an account without optional fields keeps the stored JSON byte-identical to before.
	if err := saveAccount(Account{Server: "chicago1.voip.ms", Username: "100000_kitchen", Password: "secret"}); err != nil {
		t.Fatalf("saveAccount default: %v", err)
	}
	raw, err := os.ReadFile(accountPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != legacyJSON {
		t.Errorf("saved default JSON = %s, want %s", raw, legacyJSON)
	}
	info, err := os.Stat(accountPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("phone.json mode = %o, want 600", perm)
	}

	// Invalid input must fail without overwriting the stored account.
	if err := saveAccount(Account{Server: "chicago1.voip.ms", Username: "100", Password: "secret", Transport: "ws"}); err == nil {
		t.Fatal("expected invalid transport to fail")
	}
	afterBad, err := loadAccount()
	if err != nil {
		t.Fatal(err)
	}
	if afterBad.Username != "100000_kitchen" {
		t.Errorf("failed save overwrote existing account: %+v", afterBad)
	}

	// Optional fields persist across reloads, normalized.
	full := Account{
		Server:        " example.3cx.cloud ",
		Username:      " 100 ",
		Password:      "secret",
		AuthID:        " auth100 ",
		OutboundProxy: " 198.51.100.10:5060 ",
		Transport:     " UDP ",
	}
	if err := saveAccount(full); err != nil {
		t.Fatalf("saveAccount full: %v", err)
	}
	loaded, err := loadAccount()
	if err != nil {
		t.Fatalf("loadAccount full: %v", err)
	}
	want := Account{
		Server:        "example.3cx.cloud",
		Username:      "100",
		Password:      "secret",
		AuthID:        "auth100",
		OutboundProxy: "198.51.100.10:5060",
		Transport:     "udp",
	}
	if loaded != want {
		t.Errorf("loaded = %+v, want %+v", loaded, want)
	}

	// An empty username signs out and removes phone.json, even when optional fields are present.
	if err := saveAccount(Account{OutboundProxy: "198.51.100.10:5060", Transport: "udp"}); err != nil {
		t.Fatalf("saveAccount sign-out: %v", err)
	}
	if _, err := os.Stat(accountPath); !os.IsNotExist(err) {
		t.Errorf("expected phone.json to be removed, stat err = %v", err)
	}
	empty, err := loadAccount()
	if err != nil {
		t.Fatalf("loadAccount after sign-out: %v", err)
	}
	if empty.valid() {
		t.Errorf("expected invalid empty account after sign-out, got %+v", empty)
	}
}

func TestUsernameAllowedCharacters(t *testing.T) {
	for _, user := range []string{
		"100@pbx.example",
		"100:sub",
		"user/1?a#b;c[0]",
	} {
		acct, err := normalizeAccount(Account{
			Server:   "pbx.example",
			Username: user,
			Password: "secret",
		})
		if err != nil {
			t.Errorf("normalizeAccount(%q) failed: %v", user, err)
			continue
		}
		if acct.Username != user {
			t.Errorf("Username = %q, want %q", acct.Username, user)
		}
	}
}

func TestLegacyLoadUnderscoreAndIDNServer(t *testing.T) {
	prev := accountPath
	accountPath = filepath.Join(t.TempDir(), "phone.json")
	t.Cleanup(func() { accountPath = prev })

	tests := []struct {
		name           string
		rawJSON        string
		wantServerHost string
		wantServerPort int
		wantTransport  string
		wantStrictFail bool
	}{
		{
			name:           "underscore internal PBX name",
			rawJSON:        `{"server":"my_pbx.lan","username":"100@pbx.example","password":"secret"}`,
			wantServerHost: "my_pbx.lan",
			wantServerPort: 5061,
			wantTransport:  "tls",
		},
		{
			name:           "IDN label stored before strict validation",
			rawJSON:        `{"server":"pbx.münchen.local","username":"100","password":"secret","plain":true}`,
			wantServerHost: "pbx.münchen.local",
			wantServerPort: 5060,
			wantTransport:  "udp",
			wantStrictFail: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(accountPath, []byte(tc.rawJSON), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := loadAccount()
			if err != nil {
				t.Fatalf("loadAccount: %v", err)
			}
			ep, err := got.resolve()
			if err != nil {
				t.Fatalf("resolve on loaded account failed: %v", err)
			}
			if ep.serverHost != tc.wantServerHost || ep.serverPort != tc.wantServerPort || ep.transport != tc.wantTransport {
				t.Errorf("resolved = %+v, want %s:%d (%s)", ep, tc.wantServerHost, tc.wantServerPort, tc.wantTransport)
			}
			_, err = normalizeAccount(got)
			if tc.wantStrictFail && err == nil {
				t.Error("expected normalizeAccount to reject non-ASCII hostname on new input")
			}
			if !tc.wantStrictFail && err != nil {
				t.Errorf("expected normalizeAccount to accept %q, got %v", got.Server, err)
			}
		})
	}
}
