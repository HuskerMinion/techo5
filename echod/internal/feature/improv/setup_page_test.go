//go:build linux && !panel

package improv

import (
	"context"
	"testing"

	proto "github.com/HuskerMinion/techo5/echod/internal/lib/improv"
)

// Joining opens the setup page, so the link the phone is handed works.
func TestJoiningOpensTheSetupPage(t *testing.T) {
	fp := &fakePeripheral{advertising: true}
	stubSessionHooks(t, fp)
	opened := 0
	openSetup = func() { opened++ }
	fp.onEnable = func() {
		fp.mu.Lock()
		w := fp.writeCmd
		fp.mu.Unlock()
		go w(proto.WiFiFrame(proto.WiFi{SSID: "Office", Passphrase: "password1"}))
	}
	if !newTestImprov().session(context.Background(), asked) {
		t.Fatal("session returned false")
	}
	if opened != 1 {
		t.Fatalf("setup page opened %d times, want 1", opened)
	}
}
