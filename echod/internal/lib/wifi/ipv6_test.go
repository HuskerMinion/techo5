package wifi

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A Show on a network that hands out a unique local prefix and a global one, with temporary addresses
// for both, as /proc/net/if_inet6 lists them (documentation prefixes).
const inet6Sample = `20010db8000000010000000000000101 03 40 00 01     wlan0
fd00000000000000a1b2c3d4e5f60718 03 40 00 00     wlan0
20010db80000000112345678abcdef01 03 40 00 00     wlan0
fd000000000000003333444455556666 03 40 00 01     wlan0
fe80000000000000a1b2c3d4e5f60718 03 40 20 80     wlan0
20010db8000000019999888877776666 03 40 00 20     wlan0
20010db8000000017777777777777777 03 40 00 40     wlan0
20010db8000000018888888888888888 03 40 00 08     wlan0
00000000000000000000000000000001 01 80 10 80       lo
20010db8000000020000000000000005 04 40 00 80     usb0
00000000000000000000ffffc0000201 03 60 00 80     wlan0
not a line
`

func TestIPv6TakesTheStableAddressesLocalFirst(t *testing.T) {
	got := stableIPv6(strings.NewReader(inet6Sample), "wlan0")
	want := []string{"fd00::a1b2:c3d4:e5f6:718", "2001:db8:0:1:1234:5678:abcd:ef01"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestIPv6NoneWithoutAddresses(t *testing.T) {
	if got := stableIPv6(strings.NewReader("fe80000000000000a1b2c3d4e5f60718 03 40 20 80 wlan0\n"), "wlan0"); len(got) != 0 {
		t.Fatalf("a link-local address alone gave %q", got)
	}
	if got := stableIPv6(strings.NewReader(inet6Sample), "mlan0"); len(got) != 0 {
		t.Fatalf("another interface's addresses gave %q", got)
	}
}

func TestIPv6ReadsTheKernelList(t *testing.T) {
	p := filepath.Join(t.TempDir(), "if_inet6")
	if err := os.WriteFile(p, []byte(inet6Sample), 0o644); err != nil {
		t.Fatal(err)
	}
	was, wasIface := inet6Path, iface
	inet6Path, iface = p, func() string { return "wlan0" }
	t.Cleanup(func() { inet6Path, iface = was, wasIface })
	if got := IPv6(); len(got) != 2 || got[0] != "fd00::a1b2:c3d4:e5f6:718" {
		t.Fatalf("got %q", got)
	}
	inet6Path = filepath.Join(t.TempDir(), "missing")
	if got := IPv6(); got != nil {
		t.Fatalf("no list gave %q", got)
	}
}

const route6Sample = `00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00450003    wlan0
fd000000000000000000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001    wlan0
`

func TestOnIPv6WantsAnAddressAndADefaultRoute(t *testing.T) {
	dir := t.TempDir()
	addrs, routes := filepath.Join(dir, "if_inet6"), filepath.Join(dir, "ipv6_route")
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wasA, wasR, wasIface := inet6Path, route6Path, iface
	inet6Path, route6Path, iface = addrs, routes, func() string { return "wlan0" }
	t.Cleanup(func() { inet6Path, route6Path, iface = wasA, wasR, wasIface })

	write(addrs, inet6Sample)
	write(routes, route6Sample)
	if !OnIPv6() {
		t.Error("an address and a default route: not on IPv6")
	}
	write(routes, strings.SplitAfter(route6Sample, "\n")[1])
	if OnIPv6() {
		t.Error("no default route: on IPv6")
	}
	write(routes, strings.ReplaceAll(route6Sample, "wlan0", "usb0"))
	if OnIPv6() {
		t.Error("another interface's default route: on IPv6")
	}
	write(routes, route6Sample)
	write(addrs, "fe80000000000000a1b2c3d4e5f60718 03 40 20 80 wlan0\n20010db8000000010000000000000101 03 40 00 01 wlan0\n")
	if OnIPv6() {
		t.Error("link-local and temporary only: on IPv6")
	}
}
