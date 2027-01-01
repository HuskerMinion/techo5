package setup

import "testing"

// The Status tab's and the Wi-Fi tab's IPv6 line lists the device's stable addresses after its IPv4 one,
// for a Home Assistant reached over IPv6 alone (#1063), and is left out when there are none.
func TestIPv6Words(t *testing.T) {
	was := ipv6Addresses
	t.Cleanup(func() { ipv6Addresses = was })

	ipv6Addresses = func() []string { return nil }
	if got := ipv6Words(); got != "" {
		t.Errorf("no addresses gave %q", got)
	}
	ipv6Addresses = func() []string { return []string{"fd00::a1b2", "2001:db8::1"} }
	if got, want := ipv6Words(), "<strong>IPv6</strong> at fd00::a1b2, 2001:db8::1."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	ipv6Addresses = func() []string { return []string{"<b>"} }
	if got := ipv6Words(); got != "<strong>IPv6</strong> at &lt;b&gt;." {
		t.Errorf("not escaped: %q", got)
	}
}

// A joined Wi-Fi's line is never "at ." (#1063): the IPv4 address with the IPv6 line under it, the IPv6
// addresses themselves on a network with no IPv4, or "no address yet" with neither.
func TestWifiAt(t *testing.T) {
	was := ipv6Addresses
	t.Cleanup(func() { ipv6Addresses = was })
	ipv6Addresses = func() []string { return []string{"fd00::a1b2", "2001:db8::1"} }
	if at, v6 := wifiAt("198.51.100.7"); at != "198.51.100.7" || v6 != "<strong>IPv6</strong> at fd00::a1b2, 2001:db8::1." {
		t.Errorf("IPv4: %q %q", at, v6)
	}
	if at, v6 := wifiAt(""); at != "fd00::a1b2, 2001:db8::1" || v6 != "" {
		t.Errorf("IPv6 only: %q %q", at, v6)
	}
	ipv6Addresses = func() []string { return nil }
	if at, v6 := wifiAt(""); at != "no address yet" || v6 != "" {
		t.Errorf("neither: %q %q", at, v6)
	}
	if got := trf("web_status_wifi_on_s_s", "Home", "fd00::a1b2"); got != "<strong>Wi-Fi</strong> on <strong>Home</strong>, at fd00::a1b2." {
		t.Errorf("status line: %q", got)
	}
}
