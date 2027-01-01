//go:build !dot && !spot

package display

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// The Wi-Fi page opens by itself for a device with no address, and an IPv6-only network is an address
// (#1063); an IPv4 address decides as before, whatever IPv6 says.
func TestNoAddressCountsIPv6Only(t *testing.T) {
	was, wired := onIPv6, onWired
	t.Cleanup(func() { onIPv6, onWired = was, wired })
	onWired = func() bool { return false }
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

// A leftover IPv6 address does not count while the Wi-Fi is not joined, as the network keeper has it.
func TestNoAddressWantsTheLinkForIPv6(t *testing.T) {
	was, wired := onIPv6, onWired
	t.Cleanup(func() { onIPv6, onWired = was, wired })
	onWired = func() bool { return false }
	onIPv6 = func() bool { return true }
	if !noAddress(wifi.Status{}) {
		t.Error("not joined, IPv6 left over: an address")
	}
	if noAddress(wifi.Status{Connected: true}) {
		t.Error("joined on IPv6 only: no address")
	}
}

// The Wi-Fi page's line and the settings sheet show the IPv6 address on a network with no IPv4 one,
// never "no address yet" beside it; with IPv4 they show as before (#1063).
func TestIPv6OnlyWifiLines(t *testing.T) {
	was := ipv6Addresses
	t.Cleanup(func() { ipv6Addresses = was })
	ipv6Addresses = func() []string { return []string{"fd00::a1b2", "2001:db8::1"} }

	if got := wifiSummary(wifi.Status{Connected: true, SSID: "Home"}); got != "Home  ·  fd00::a1b2" {
		t.Errorf("IPv6 only: %q", got)
	}
	if got := wifiSummary(wifi.Status{Connected: true, SSID: "Home", Address: "198.51.100.7"}); got != "Home  ·  198.51.100.7" {
		t.Errorf("IPv4: %q", got)
	}
	if got := shownAddress(wifi.Status{SSID: "Home"}); got != "" {
		t.Errorf("not joined: %q", got)
	}
	ipv6Addresses = func() []string { return nil }
	if got := wifiSummary(wifi.Status{Connected: true, SSID: "Home"}); got != "Home  ·  no address yet" {
		t.Errorf("neither: %q", got)
	}

	rows := connectionRows(sheetView{st: settings{address: "-", ipv6: "fd00::a1b2"}})
	if rows[0].sub != "fd00::a1b2" {
		t.Errorf("Wi-Fi row on IPv6 only: %q", rows[0].sub)
	}
	for _, r := range rows {
		if r.label == "IPv6 address" {
			t.Error("the IPv6 row repeats the Wi-Fi row's address")
		}
	}
	rows = connectionRows(sheetView{st: settings{address: "198.51.100.7", ipv6: "fd00::a1b2"}})
	if rows[0].sub != "198.51.100.7" || rows[1].label != "IPv6 address" {
		t.Errorf("with IPv4: %q, %q", rows[0].sub, rows[1].label)
	}
}

// A device on a USB Ethernet adapter is on a network, with or without its Wi-Fi joined.
func TestNoWifiPageOnEthernet(t *testing.T) {
	wired, v6 := onWired, onIPv6
	t.Cleanup(func() { onWired, onIPv6 = wired, v6 })
	onIPv6 = func() bool { return false }
	for _, on := range []bool{true, false} {
		onWired = func() bool { return on }
		for _, st := range []wifi.Status{{}, {Connected: true}} {
			if got := noAddress(st); got == on {
				t.Errorf("Ethernet %v, joined %v: noAddress %v", on, st.Connected, got)
			}
		}
	}
}
