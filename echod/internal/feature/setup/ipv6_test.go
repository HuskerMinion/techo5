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
