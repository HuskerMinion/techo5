// Package tlsskip shares the diagnostics switch "Skip certificate checks" across every HTTP
// transport in the daemon that chooses to follow it.
//
// Each wrapped transport holds two *http.Transport instances: the base transport that verifies
// certificates, and a clone that skips verification. Neither transport is modified after Wrap
// returns, and the switch is read once per request. Turning the switch off closes idle connections
// on every skipping transport created so far: a connection already in use (such as an active radio
// or video stream) finishes its stream and is not reused afterward.
package tlsskip

import (
	"crypto/tls"
	"net/http"
	"sync"
	"sync/atomic"
)

var (
	skip atomic.Bool

	mu       sync.Mutex
	skipping []*http.Transport
)

// On reports whether certificate verification is currently skipped.
func On() bool {
	return skip.Load()
}

// Set turns certificate-check skipping on or off. Turning it off closes idle connections on every
// skipping transport created by Wrap so far; a connection already in use finishes its stream and
// is not reused afterward.
func Set(on bool) {
	skip.Store(on)
	if on {
		return
	}
	mu.Lock()
	list := append([]*http.Transport(nil), skipping...)
	mu.Unlock()
	for _, tr := range list {
		tr.CloseIdleConnections()
	}
}

// Wrap returns an http.RoundTripper that sends requests through base when the switch is off and
// through a clone of base with InsecureSkipVerify set when the switch is on. If base already has a
// TLSClientConfig, Wrap clones it and sets InsecureSkipVerify on the clone rather than replacing
// the other TLS fields. Neither base nor its clone is modified after Wrap returns.
//
// Wrap is for long-lived transports, a package's client or one built once: each call's clone is kept
// for the life of the process so Set can close its connections, so a transport made per request must
// not be wrapped.
//
// The returned RoundTripper also implements CloseIdleConnections, closing idle connections on both
// underlying transports so callers and wrappers such as http.Client and useragent.Transport can
// drop pooled connections directly.
func Wrap(base *http.Transport) http.RoundTripper {
	sk := base.Clone()
	if base.TLSClientConfig != nil {
		cfg := base.TLSClientConfig.Clone()
		cfg.InsecureSkipVerify = true //nolint:gosec // only while the owner's switch is on
		sk.TLSClientConfig = cfg
	} else {
		sk.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // only while the owner's switch is on
	}

	mu.Lock()
	skipping = append(skipping, sk)
	mu.Unlock()

	return &switcher{checking: base, skipping: sk}
}

type switcher struct {
	checking *http.Transport
	skipping *http.Transport
}

// RoundTrip sends r over the skipping transport when the switch is on and over the checking
// transport otherwise.
func (s *switcher) RoundTrip(r *http.Request) (*http.Response, error) {
	if skip.Load() {
		return s.skipping.RoundTrip(r)
	}
	return s.checking.RoundTrip(r)
}

// CloseIdleConnections closes idle connections on both the checking and skipping transports.
func (s *switcher) CloseIdleConnections() {
	s.checking.CloseIdleConnections()
	s.skipping.CloseIdleConnections()
}
