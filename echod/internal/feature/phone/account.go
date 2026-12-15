package phone

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

const (
	transportTLS = "tls"
	transportTCP = "tcp"
	transportUDP = "udp"

	defaultPortTLS   = 5061
	defaultPortPlain = 5060

	maxAccountFieldLen = 255
	maxPasswordLen     = 512
)

// accountPath holds the SIP login, in its own file, like the API key, owner-only as state.json is.
var accountPath = filepath.Join(layout.StateDir, "phone.json")

// Account is one SIP login at a provider.
type Account struct {
	// Server is the registrar domain or host, optionally with :port (e.g. a VoIP.ms POP or a
	// local PBX).
	Server string `json:"server"`

	Username string `json:"username"`
	Password string `json:"password"`

	// AuthID is the digest authentication username when it differs from Username (for example
	// a 3CX extension's authentication ID). Empty means Username is used for both the SIP URI
	// and digest authentication.
	AuthID string `json:"auth_id,omitempty"`

	// OutboundProxy is an optional host or host:port that SIP requests are sent to while Server
	// stays the registrar domain in the request URI, To and From (for example a local SBC).
	OutboundProxy string `json:"outbound_proxy,omitempty"`

	// Transport is "udp", "tcp" or "tls". Empty keeps the previous behavior: TLS unless Plain
	// (or Home.PhonePlain) turns encryption off for UDP.
	Transport string `json:"transport,omitempty"`

	// Plain turns TLS and SRTP off, for a provider or network that cannot do them. Off by default: a
	// call is someone's voice in their home. Ignored when Transport is set explicitly.
	Plain bool `json:"plain,omitempty"`
}

func (a Account) valid() bool { return a.Server != "" && a.Username != "" && a.Password != "" }

// endpoint is the resolved transport, routing target and digest user for an Account.
type endpoint struct {
	transport  string // "tls", "tcp" or "udp"
	serverHost string // bare registrar host (no port, no IPv6 brackets)
	serverPort int
	proxyHost  string // bare outbound proxy host, or empty
	proxyPort  int
	proxyAddr  string // host:port for sipgo SetDestination/ProxyHost, or empty
	dialHost   string // proxyHost when set, else serverHost
	dialPort   int    // proxyPort when set, else serverPort
	authUser   string // AuthID when set, else Username
}

func (ep endpoint) secure() bool { return ep.transport == transportTLS }

// uriHost is serverHost formatted for a SIP URI (with brackets around an IPv6 literal).
func (ep endpoint) uriHost() string {
	if strings.Contains(ep.serverHost, ":") {
		return "[" + ep.serverHost + "]"
	}
	return ep.serverHost
}

func (a Account) resolve() (endpoint, error) {
	return a.resolveMode(false)
}

func (a Account) resolveMode(strict bool) (endpoint, error) {
	tran := strings.ToLower(strings.TrimSpace(a.Transport))
	switch tran {
	case "":
		if a.Plain {
			tran = transportUDP
		} else {
			tran = transportTLS
		}
	case transportUDP, transportTCP, transportTLS:
	default:
		return endpoint{}, fmt.Errorf("phone: transport %q must be udp, tcp or tls", strings.TrimSpace(a.Transport))
	}

	defPort := defaultPortPlain
	if tran == transportTLS {
		defPort = defaultPortTLS
	}

	serverHost, serverPort, err := parseHostPort("server", strings.TrimSpace(a.Server), defPort, strict)
	if err != nil {
		return endpoint{}, err
	}

	ep := endpoint{
		transport:  tran,
		serverHost: serverHost,
		serverPort: serverPort,
		dialHost:   serverHost,
		dialPort:   serverPort,
		authUser:   strings.TrimSpace(a.Username),
	}
	if authID := strings.TrimSpace(a.AuthID); authID != "" {
		ep.authUser = authID
	}
	if proxy := strings.TrimSpace(a.OutboundProxy); proxy != "" {
		proxyHost, proxyPort, err := parseHostPort("outbound_proxy", proxy, defPort, strict)
		if err != nil {
			return endpoint{}, err
		}
		ep.proxyHost = proxyHost
		ep.proxyPort = proxyPort
		ep.proxyAddr = net.JoinHostPort(proxyHost, strconv.Itoa(proxyPort))
		ep.dialHost = proxyHost
		ep.dialPort = proxyPort
	}
	return ep, nil
}

func normalizeAccount(a Account) (Account, error) {
	a.Server = strings.TrimSpace(a.Server)
	a.Username = strings.TrimSpace(a.Username)
	a.AuthID = strings.TrimSpace(a.AuthID)
	a.OutboundProxy = strings.TrimSpace(a.OutboundProxy)
	a.Transport = strings.ToLower(strings.TrimSpace(a.Transport))
	if !a.valid() {
		return Account{}, errors.New("phone: a server, a username and a password are all needed")
	}
	if len(a.Server) > maxAccountFieldLen {
		return Account{}, fmt.Errorf("phone: server is too long (at most %d characters)", maxAccountFieldLen)
	}
	if len(a.Username) > maxAccountFieldLen {
		return Account{}, fmt.Errorf("phone: username is too long (at most %d characters)", maxAccountFieldLen)
	}
	if len(a.Password) > maxPasswordLen {
		return Account{}, fmt.Errorf("phone: password is too long (at most %d characters)", maxPasswordLen)
	}
	if len(a.AuthID) > maxAccountFieldLen {
		return Account{}, fmt.Errorf("phone: auth_id is too long (at most %d characters)", maxAccountFieldLen)
	}
	if len(a.OutboundProxy) > maxAccountFieldLen {
		return Account{}, fmt.Errorf("phone: outbound_proxy is too long (at most %d characters)", maxAccountFieldLen)
	}
	if err := validateUsername(a.Username); err != nil {
		return Account{}, err
	}
	if a.AuthID != "" {
		if err := validateAuthID(a.AuthID); err != nil {
			return Account{}, err
		}
	}
	if _, err := a.resolveMode(true); err != nil {
		return Account{}, err
	}
	return a, nil
}

// validateUsername rejects only characters that can break SIP message framing or headers, leaving
// usernames such as "100@pbx.example" accepted as before.
func validateUsername(u string) error {
	for i := 0; i < len(u); i++ {
		c := u[i]
		if c <= 0x20 || c == 0x7f || c == '"' || c == '<' || c == '>' || c == '\\' {
			return errors.New("phone: username contains invalid characters")
		}
	}
	return nil
}

func validateAuthID(id string) error {
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c < 0x20 || c == 0x7f || c == '"' || c == '\\' {
			return errors.New("phone: auth_id contains invalid characters")
		}
	}
	return nil
}

// parseHostPort parses host or host:port (DNS name, IPv4 or IPv6), applying defaultPort when no
// port is given. The returned host has no IPv6 brackets. When strict is false (loading a stored
// phone.json), hostname validation is skipped and values that do not split cleanly fall back to
// the raw value with defaultPort so previously saved accounts keep starting.
func parseHostPort(field, raw string, defaultPort int, strict bool) (string, int, error) {
	if raw == "" {
		return "", 0, fmt.Errorf("phone: %s must not be empty", field)
	}
	if !strict {
		host, port := parseStoredHostPort(raw, defaultPort)
		return host, port, nil
	}
	if len(raw) > maxAccountFieldLen {
		return "", 0, fmt.Errorf("phone: %s is too long (at most %d characters)", field, maxAccountFieldLen)
	}
	low := strings.ToLower(raw)
	if strings.Contains(raw, "://") || strings.HasPrefix(low, "sip:") || strings.HasPrefix(low, "sips:") {
		return "", 0, fmt.Errorf("phone: %s must be a host or host:port, without a scheme", field)
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c <= 0x20 || c == 0x7f || strings.IndexByte("/@?#;<>\"\\", c) >= 0 {
			return "", 0, fmt.Errorf("phone: %s contains invalid characters", field)
		}
	}

	var host string
	port := defaultPort
	switch {
	case strings.HasPrefix(raw, "["):
		if strings.HasSuffix(raw, "]") {
			host = raw[1 : len(raw)-1]
		} else {
			h, p, err := net.SplitHostPort(raw)
			if err != nil {
				return "", 0, fmt.Errorf("phone: %s must be host or host:port", field)
			}
			port, err = parsePort(field, p)
			if err != nil {
				return "", 0, err
			}
			host = h
		}
		ip := net.ParseIP(host)
		if ip == nil || !strings.Contains(host, ":") {
			return "", 0, fmt.Errorf("phone: %s has an invalid IPv6 address", field)
		}
		return host, port, nil
	case net.ParseIP(raw) != nil:
		return raw, defaultPort, nil
	case strings.Contains(raw, ":"):
		h, p, err := net.SplitHostPort(raw)
		if err != nil {
			return "", 0, fmt.Errorf("phone: %s must be host or host:port", field)
		}
		port, err = parsePort(field, p)
		if err != nil {
			return "", 0, err
		}
		host = h
	default:
		host = raw
	}

	if net.ParseIP(host) != nil {
		return host, port, nil
	}
	if !validHostname(host) {
		return "", 0, fmt.Errorf("phone: %s is not a valid host", field)
	}
	return host, port, nil
}

func parseStoredHostPort(raw string, defaultPort int) (string, int) {
	switch {
	case strings.HasPrefix(raw, "["):
		if strings.HasSuffix(raw, "]") {
			if host := raw[1 : len(raw)-1]; host != "" {
				return host, defaultPort
			}
			return raw, defaultPort
		}
		if h, p, err := net.SplitHostPort(raw); err == nil && h != "" {
			if port, err := parsePort("", p); err == nil {
				return h, port
			}
		}
		return raw, defaultPort
	case net.ParseIP(raw) != nil:
		return raw, defaultPort
	case strings.Contains(raw, ":"):
		if h, p, err := net.SplitHostPort(raw); err == nil && h != "" {
			if port, err := parsePort("", p); err == nil {
				return h, port
			}
		}
		return raw, defaultPort
	default:
		return raw, defaultPort
	}
}

func parsePort(field, raw string) (int, error) {
	if raw == "" {
		return 0, fmt.Errorf("phone: %s has an empty port", field)
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, fmt.Errorf("phone: %s port %q must be a number between 1 and 65535", field, raw)
		}
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("phone: %s port %q must be between 1 and 65535", field, raw)
	}
	return n, nil
}

func validHostname(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	labels := strings.Split(h, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
			isDigit := c >= '0' && c <= '9'
			// Allow '_' alongside RFC 1123 characters because some internal PBX hostnames use it.
			if !isAlpha && !isDigit && c != '-' && c != '_' {
				return false
			}
		}
	}
	// Reject an all-numeric final label: valid IPv4 addresses are handled by net.ParseIP above, so
	// this catches malformed IPv4 literals such as 192.0.2.999.
	last := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			allDigits = false
			break
		}
	}
	return !allDigits
}

func loadAccount() (Account, error) {
	var a Account
	b, err := os.ReadFile(accountPath)
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	err = json.Unmarshal(b, &a)
	return a, err
}

// saveAccount replaces the login, or removes it for an empty one. Owner-only, through a temporary file
// so a crash leaves the old one or the new one.
func saveAccount(a Account) error {
	a.Username = strings.TrimSpace(a.Username)
	if a.Username == "" {
		err := os.Remove(accountPath)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var err error
	a, err = normalizeAccount(a)
	if err != nil {
		return err
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	tmp := accountPath + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, accountPath)
}
