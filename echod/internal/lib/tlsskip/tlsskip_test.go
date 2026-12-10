package tlsskip

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A server with an untrusted certificate fails while the switch is off, succeeds while it is on,
// and fails again once it is turned back off, closing any idle connection opened while it was on.
func TestWrapFollowsSwitch(t *testing.T) {
	t.Cleanup(func() { Set(false) })
	Set(false)

	closed := make(chan struct{}, 8)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	srv.StartTLS()
	defer srv.Close()

	rt := Wrap(&http.Transport{})
	client := &http.Client{Transport: rt}
	get := func() error {
		resp, err := client.Get(srv.URL)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, err = io.ReadAll(resp.Body)
		return err
	}

	if On() {
		t.Fatal("switch started on; want off")
	}
	if err := get(); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("switch off: want certificate error, got %v", err)
	}

	Set(true)
	if !On() {
		t.Fatal("On() = false after Set(true)")
	}
	if err := get(); err != nil {
		t.Fatalf("switch on: %v", err)
	}

	// Drain any earlier close notifications from the failed handshake while the switch was off.
	for len(closed) > 0 {
		<-closed
	}

	Set(false)
	if On() {
		t.Fatal("On() = true after Set(false)")
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Set(false) did not close the idle connection opened while the switch was on")
	}
	if err := get(); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("switch off again: want certificate error, got %v", err)
	}
}

// Wrap preserves every other field on an existing TLSClientConfig without modifying the base
// transport or its config.
func TestWrapPreservesTLSClientConfig(t *testing.T) {
	orig := &tls.Config{
		MinVersion: tls.VersionTLS13,
		ServerName: "example.test",
		NextProtos: []string{"h2", "http/1.1"},
	}
	base := &http.Transport{TLSClientConfig: orig}

	rt := Wrap(base)
	s, ok := rt.(*switcher)
	if !ok {
		t.Fatalf("Wrap returned %T, want *switcher", rt)
	}
	if s.checking != base {
		t.Fatal("checking transport is not base")
	}
	if orig.InsecureSkipVerify {
		t.Fatal("Wrap modified base.TLSClientConfig.InsecureSkipVerify")
	}
	got := s.skipping.TLSClientConfig
	if got == nil || got == orig {
		t.Fatal("skipping TLSClientConfig was not cloned from base")
	}
	if !got.InsecureSkipVerify {
		t.Fatal("skipping TLSClientConfig.InsecureSkipVerify = false, want true")
	}
	if got.MinVersion != tls.VersionTLS13 {
		t.Errorf("MinVersion = %#x, want %#x", got.MinVersion, tls.VersionTLS13)
	}
	if got.ServerName != "example.test" {
		t.Errorf("ServerName = %q, want %q", got.ServerName, "example.test")
	}
	if len(got.NextProtos) != 2 || got.NextProtos[0] != "h2" || got.NextProtos[1] != "http/1.1" {
		t.Errorf("NextProtos = %v, want [h2 http/1.1]", got.NextProtos)
	}
}

// CloseIdleConnections on a wrapped transport closes idle connections on the active pool.
func TestWrapCloseIdleConnections(t *testing.T) {
	t.Cleanup(func() { Set(false) })
	Set(false)

	closed := make(chan struct{}, 4)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	srv.Start()
	defer srv.Close()

	rt := Wrap(&http.Transport{})
	closer, ok := rt.(interface{ CloseIdleConnections() })
	if !ok {
		t.Fatal("wrapped transport does not implement CloseIdleConnections")
	}
	resp, err := (&http.Client{Transport: rt}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()

	closer.CloseIdleConnections()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("CloseIdleConnections did not close the idle connection")
	}
}
