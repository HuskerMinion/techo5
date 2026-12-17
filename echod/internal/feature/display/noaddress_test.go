//go:build !dot && !spot

package display

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// The Wi-Fi page opens by itself for a device with no address, and an IPv6-only network is an address
// (#1063); an IPv4 address decides as before, whatever IPv6 says.
func TestNoAddressCountsIPv6Only(t *testing.T) {
	was := onIPv6
	t.Cleanup(func() { onIPv6 = was })
	for _, c := range []struct {
		addr string
		v6   bool
		want bool
	}{
		{"", false, true},
		{"", true, false},
		{"198.51.100.7", false, false},
		{"198.51.100.7", true, false},
	} {
		asked := false
		onIPv6 = func() bool { asked = true; return c.v6 }
		if got := noAddress(wifi.Status{Connected: true, Address: c.addr}); got != c.want {
			t.Errorf("address %q, IPv6 only %v: noAddress = %v, want %v", c.addr, c.v6, got, c.want)
		}
		if c.addr != "" && asked {
			t.Errorf("address %q: IPv6 was asked about", c.addr)
		}
	}
}
