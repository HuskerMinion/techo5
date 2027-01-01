//go:build panel

package phone

import (
	"net"
	"testing"
)

// A panel has no firewall, so a plain line opens no door in one.
func TestAPanelOpensNoDoor(t *testing.T) {
	old := iptables
	defer func() { iptables = old }()
	iptables = func(string, ...string) error {
		t.Error("a panel ran iptables")
		return nil
	}
	if d := openDoor(net.ParseIP("198.51.100.20"), 5060); d != nil {
		t.Error("a panel opened a door")
	}
}
