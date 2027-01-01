//go:build linux && !panel

package improv

import (
	"context"
	"testing"

	proto "github.com/HuskerMinion/techo5/echod/internal/lib/improv"
)

// The address is there before the state says Provisioned, or improv-wifi.com shows no link to it.
func TestTheResultGoesBeforeProvisioned(t *testing.T) {
	fp := &fakePeripheral{advertising: true}
	stubSessionHooks(t, fp)
	fp.onEnable = func() {
		fp.mu.Lock()
		w := fp.writeCmd
		fp.mu.Unlock()
		go w(proto.WiFiFrame(proto.WiFi{SSID: "Office", Passphrase: "password1"}))
	}
	if !newTestImprov().session(context.Background(), asked) {
		t.Fatal("session returned false")
	}
	fp.mu.Lock()
	defer fp.mu.Unlock()
	result := false
	for _, s := range fp.rec.sets {
		switch {
		case s.uuid == proto.RPCResultUUID:
			result = true
		case s.uuid == proto.StateUUID && s.value[0] == byte(proto.Provisioned):
			if !result {
				t.Fatal("Provisioned was set before the result")
			}
			return
		}
	}
	t.Fatal("never Provisioned")
}
