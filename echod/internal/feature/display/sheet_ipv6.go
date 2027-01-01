//go:build !dot

package display

import "github.com/HuskerMinion/techo5/echod/internal/lib/wifi"

// ipv6Addresses is the device's stable IPv6 addresses on its Wi-Fi; a variable, for tests.
var ipv6Addresses = wifi.IPv6

// firstIPv6 is the one the settings sheet shows under the IPv4 address (#1063): the first wifi.IPv6
// gives, a unique local one where there is one. The setup page lists them all; one is what fits a row.
func firstIPv6() string {
	if a := ipv6Addresses(); len(a) > 0 {
		return a[0]
	}
	return ""
}
