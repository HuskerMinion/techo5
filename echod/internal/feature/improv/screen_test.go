//go:build !dot && linux && !panel

package improv

import (
	"bytes"
	"context"
	"testing"

	proto "github.com/HuskerMinion/techo5/echod/internal/lib/improv"
)

// A network sent to an offer asked for on the screen is taken at once, and the page is left saying it
// joined.
func TestAskedForOnTheScreenIsAuthorized(t *testing.T) {
	fp := &fakePeripheral{advertising: true}
	stubSessionHooks(t, fp)
	var first []byte
	fp.onEnable = func() {
		fp.mu.Lock()
		first = fp.rec.last(proto.StateUUID)
		w := fp.writeCmd
		fp.mu.Unlock()
		go w(proto.WiFiFrame(proto.WiFi{SSID: "Office", Passphrase: "password1"}))
	}
	m := newTestImprov()
	m.show(Status{Phase: Starting})
	if !m.session(context.Background(), tapped) {
		t.Fatal("session returned false")
	}
	if first != nil {
		t.Fatalf("state set before the offer was up: % x", first)
	}
	fp.mu.Lock()
	defer fp.mu.Unlock()
	if got := fp.rec.last(proto.StateUUID); !bytes.Equal(got, []byte{byte(proto.Provisioned)}) {
		t.Fatalf("state % x, want Provisioned", got)
	}
	if got := m.Status().Phase; got != Joined {
		t.Fatalf("phase %d, want Joined", got)
	}
}

// Open asks once, and Close before the offer is up drops the ask.
func TestOpenAndCloseFromTheScreen(t *testing.T) {
	m := Get()
	t.Cleanup(Close)
	Open()
	if got := Now().Phase; got != Starting {
		t.Fatalf("phase %d after Open, want Starting", got)
	}
	if len(m.asks) != 1 {
		t.Fatalf("%d asks queued, want 1", len(m.asks))
	}
	Close()
	if got := Now().Phase; got != Off {
		t.Fatalf("phase %d after Close, want Off", got)
	}
	if len(m.asks) != 0 {
		t.Fatal("Close left the ask queued")
	}
}
