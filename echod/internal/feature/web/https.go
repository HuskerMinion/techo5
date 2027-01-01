package web

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Opt-in HTTPS for the setup page (#976). With a certificate and key set (feature/setup, lib/webtls) the
// same pages are also served over TLS on TLSPort, and a plain-HTTP request for one of the setup page's
// own paths is redirected there. Nothing else on 8181 changes: the announcements between devices, Home
// Assistant's cameras, the screenshot page, the ONVIF and DLNA services and the rest are addressed by
// http://<device>:8181/... in other devices' settings, in Home Assistant and in add-ons, and none of
// them can follow a redirect to a certificate of the owner's own. Without a certificate in force, or
// with HTTPS switched off, no redirect is made and no TLS port is open: the web port is as it was.

// TLSPort is where the pages are served over TLS while a certificate is in force.
const TLSPort = 8443

// HTTPSCert is the certificate to serve with, or nil when there is none in force (none set, switched
// off, expired, the clock not set, unreadable). It is asked for at every TLS handshake and every request
// for a setup path, so a renewal or an expiry takes effect with nothing to restart. Set by
// feature/setup; a variable for the tests.
var HTTPSCert = func() *tls.Certificate { return nil }

// tlsConfig is Go's own: TLS 1.2 and up, its default suites and curves, one certificate that is asked
// for each time.
func tlsConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			if c := HTTPSCert(); c != nil {
				return c, nil
			}
			return nil, errors.New("no certificate in force")
		},
	}
}

// The redirect is sent only while the TLS port is really there: the listener serving and its firewall door
// open (tlsState). A port an add-on holds, or a firewall that could not be changed, would otherwise send
// every setup request to a port nobody answers, and lock the page out: then the page stays plain HTTP and
// TLSProblem says why, for the sensor and the card.

// TLSPortInUse and TLSFirewall are what TLSProblem says when the TLS port is not up though a certificate
// is in force.
const (
	TLSPortInUse = "port"
	TLSFirewall  = "firewall"
)

// tlsState is whether the TLS port is serving behind an open door, and else why not.
var tlsState tlsStatus

type tlsStatus struct {
	ready   atomic.Bool
	problem atomic.Value // string
}

func (s *tlsStatus) set(ready bool, problem string) {
	s.ready.Store(ready)
	s.problem.Store(problem)
}

// TLSProblem is why the TLS port is not serving though a certificate is in force: TLSPortInUse (the
// port could not be bound), TLSFirewall (the firewall could not open it), or "" (serving, or nothing to
// serve).
func TLSProblem() string {
	p, _ := tlsState.problem.Load().(string)
	return p
}

// tlsErrors takes the TLS server's own error lines (handshake failures, mostly: a scanner on the network
// makes one for each connection) and logs at most one line a minute, with how many were left out, so the
// log, which is on the flash, cannot be filled from the network.
var tlsErrors = &rateLogged{every: time.Minute, now: time.Now}

type rateLogged struct {
	every time.Duration
	now   func() time.Time

	// out logs one line; nil is the daemon's log. A field, for the tests.
	out func(msg string, suppressed int)

	mu         sync.Mutex
	last       time.Time
	suppressed int
}

func (l *rateLogged) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if !l.last.IsZero() && now.Sub(l.last) < l.every {
		l.suppressed++
		return len(p), nil
	}
	l.last = now
	n := l.suppressed
	l.suppressed = 0
	msg := strings.TrimSpace(string(p))
	if l.out != nil {
		l.out(msg, n)
	} else {
		slog.Warn("web port over TLS", "error", msg, "left out since the last line", n)
	}
	return len(p), nil
}

// httpsRedirect sends a plain-HTTP request for a setup page path to the same path over TLS, while a
// certificate is in force. A request from away over the tailnet is not sent: that link is encrypted
// already, and the TLS port is not open to it. It is a 307, never a 308 or 301, which a browser keeps:
// a redirect cached past the certificate's expiry would lock the page out.
//
// The address it sends to is the one the browser asked for, and only when the certificate covers it (an
// exact DNS name, an address among its names, or a wildcard that matches): the browser then reaches the
// same host it already did, now over TLS, and accepts the certificate. A request for anything else (the
// device by an address the certificate lacks, a name it does not cover, a forged Host header) is not
// redirected: the page is served over plain HTTP as before, so no request is ever sent to a name that may
// not resolve on this network, and a certificate for a name the device is not reached by never makes the
// page unreachable.
func httpsRedirect(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil && setupPath(r.URL.Path) && !AwayRequest(r) {
			if c := HTTPSCert(); c != nil && tlsState.ready.Load() {
				if host := redirectHost(c, r.Host); host != "" {
					to := "https://" + net.JoinHostPort(host, strconv.Itoa(TLSPort)) + r.URL.RequestURI()
					if r.Method != http.MethodGet && r.Method != http.MethodHead {
						EndRead(w) // a body sent in clear is not read on
					}
					http.Redirect(w, r, to, http.StatusTemporaryRedirect)
					return
				}
			}
		}
		h.ServeHTTP(w, r)
	})
}

// redirectHost is the host to send a request to, which is the host it asked for, or "" for none (see
// httpsRedirect).
func redirectHost(c *tls.Certificate, asked string) string {
	if c.Leaf == nil {
		return ""
	}
	host := asked
	if h, _, err := net.SplitHostPort(asked); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host != "" && c.Leaf.VerifyHostname(host) == nil {
		return host
	}
	return ""
}

// serveTLS keeps the TLS port: open while the pages are served (want) and a certificate is in force,
// closed otherwise. It is called by the run loop each time round; a port that cannot be bound is logged
// once and tried again at the next round.
func (f *Feature) serveTLS(want bool, mux http.Handler, listen func() (net.Listener, error)) {
	should := want && HTTPSCert() != nil
	if f.tlsSrv != nil && f.tlsDead.Load() == f.tlsSrv {
		_ = f.tlsSrv.Close() // its server stopped by itself: not "still up"
		f.tlsSrv = nil
		f.tlsDead.Store(nil)
	}
	switch {
	case should && f.tlsSrv == nil:
		ln, err := listen()
		if err != nil {
			if !f.tlsFailed {
				slog.Error("web port over TLS: not opened, so the setup page stays plain HTTP", "port", TLSPort, "err", err)
			}
			f.tlsFailed = true
			tlsState.set(false, TLSPortInUse)
			f.closeDoor()
			return
		}
		f.tlsFailed = false
		httpsDoor(false) // what a daemon that went down with it open left, made again below
		srv := &http.Server{Handler: tailnetGate(mux), TLSConfig: tlsConfig(),
			ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, ErrorLog: log.New(tlsErrors, "", 0)}
		f.tlsSrv = srv
		go func() {
			if err := srv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("web port over TLS: the server stopped, so the setup page stays plain HTTP until it is started again", "err", err)
				f.tlsDead.Store(srv) // the next round starts it afresh (serveTLS); stored first, for doorCheck
				tlsState.set(false, TLSPortInUse)
			}
		}()
		f.doorClosed = false
		f.doorCheck()
		slog.Info("web port open over TLS", "port", TLSPort)
	case should && f.tlsSrv != nil:
		f.doorCheck() // still up: put back what something flushed (idempotent)
	case !should && f.tlsSrv != nil:
		// Shut down, not closed: HTTPS turned off or removed from the page over this port is answered
		// with a redirect to the plain port, which a Close would cut off mid-response. The listener is
		// closed at once; a connection still busy after 2 s is cut. ServeTLS returns ErrServerClosed,
		// so tlsDead is not set.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := f.tlsSrv.Shutdown(ctx); err != nil {
			_ = f.tlsSrv.Close()
		}
		cancel()
		f.tlsSrv = nil
		f.closeDoor()
		tlsState.set(false, "")
		slog.Info("web port over TLS closed", "port", TLSPort)
	default:
		// Nothing to serve and nothing serving: the firewall is shut once, at the first look (a daemon that
		// went down with the door open leaves its chain and jump), and not again.
		f.closeDoor()
		f.tlsFailed = false
		tlsState.set(false, "")
	}
}

// doorCheck opens the firewall for the TLS port and says whether the redirect may be sent: only with the
// listener up and the door open (ErrNoDoor for an IPv4 door that could not be made). The reason is in
// TLSProblem.
func (f *Feature) doorCheck() {
	if err := httpsDoor(true); err != nil {
		if !f.doorFailed {
			slog.Error("web port over TLS: the firewall could not open it, so the setup page stays plain HTTP", "port", TLSPort, "err", err)
		}
		f.doorFailed = true
		tlsState.set(false, TLSFirewall)
		return
	}
	f.doorFailed = false
	dead := func() bool { return f.tlsSrv != nil && f.tlsDead.Load() == f.tlsSrv }
	if dead() {
		return // the server stopped while the door was being opened: not ready, the next round starts it
	}
	tlsState.set(true, "")
	// The server may stop between the look above and the set: it stores tlsDead before it says not
	// ready, so a stop that the set just overwrote is seen here and said again.
	if dead() {
		tlsState.set(false, TLSPortInUse)
	}
}

// closeDoor shuts the firewall's door once, until it is next opened.
func (f *Feature) closeDoor() {
	if f.doorClosed {
		return
	}
	httpsDoor(false)
	f.doorClosed = true
	f.doorFailed = false
}

// closeTLS ends the TLS server with the daemon's run.
func (f *Feature) closeTLS() {
	if f.tlsSrv != nil {
		_ = f.tlsSrv.Close()
		f.tlsSrv = nil
		f.closeDoor()
	}
	tlsState.set(false, "")
}

// SetTLSProblemForTest sets what TLSProblem says, for another package's tests.
func SetTLSProblemForTest(p string) { tlsState.problem.Store(p) }
