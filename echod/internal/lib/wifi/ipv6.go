package wifi

import (
	"bufio"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// The kernel's address list, with each address's flags, which net.Interface.Addrs leaves out: it is the
// only plain way to tell a temporary address from the stable one. A variable, for tests.
var inet6Path = "/proc/net/if_inet6"

// The flags in that list (include/uapi/linux/if_addr.h, the low byte the list prints) that rule an
// address out: one made for outgoing connections and replaced every day or so (temporary), one on its
// way out (deprecated), and one not yet proven unique on the network or proven not to be (tentative,
// failed).
const (
	ifaTemporary  = 0x01
	ifaDADFailed  = 0x08
	ifaDeprecated = 0x20
	ifaTentative  = 0x40
)

// IPv6 is the Wi-Fi interface's own IPv6 addresses, the ones to reach it at (#1063): global and unique
// local ones, the stable ones only (boot.sh keeps them the same from one boot to the next on a network),
// unique local (fc00::/7) first since those stay put when the ISP changes the prefix, and otherwise in
// the kernel's order. Empty without IPv6, or where the list cannot be read (an app on Android).
func IPv6() []string {
	f, err := os.Open(inet6Path)
	if err != nil {
		return nil
	}
	defer f.Close()
	return stableIPv6(f, iface())
}

// stableIPv6 reads the kernel's list, one address a line: the address as 32 hex digits, then the
// interface's index, the prefix length, the scope and the flags, all in hex, then the interface's name.
func stableIPv6(r io.Reader, ifc string) []string {
	var local, global []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 6 || f[5] != ifc || len(f[0]) != 32 {
			continue
		}
		flags, err := strconv.ParseUint(f[4], 16, 32)
		if err != nil || flags&(ifaTemporary|ifaDADFailed|ifaDeprecated|ifaTentative) != 0 {
			continue
		}
		var b [16]byte
		ok := true
		for i := range b {
			v, err := strconv.ParseUint(f[0][2*i:2*i+2], 16, 8)
			if err != nil {
				ok = false
				break
			}
			b[i] = byte(v)
		}
		a := netip.AddrFrom16(b)
		if !ok || !a.IsGlobalUnicast() || a.IsLinkLocalUnicast() || a.Is4In6() {
			continue
		}
		if a.IsPrivate() {
			local = append(local, a.String())
		} else {
			global = append(global, a.String())
		}
	}
	return append(local, global...)
}

// The kernel's IPv6 routes; a variable, for tests.
var route6Path = "/proc/net/ipv6_route"

// OnIPv6 is whether the Wi-Fi is on an IPv6 network on its own: a stable address IPv6 gives and a
// default route out of the interface, as a router's advertisement makes. For a network that hands out
// no IPv4 address at all (#1063), where the device is reached over IPv6: the boot scripts' network
// keeper takes the same two things as a network (techo5-lib.sh, t5_ipv6_up).
func OnIPv6() bool {
	if len(IPv6()) == 0 {
		return false
	}
	b, err := os.ReadFile(route6Path)
	if err != nil {
		return false
	}
	return defaultRoute6(string(b), iface())
}

// defaultRoute6 reads /proc/net/ipv6_route, one route a line: the destination and its prefix length,
// the source and its, the next hop, the metric, two counters, the flags, and the interface.
func defaultRoute6(table, ifc string) bool {
	for _, line := range strings.Split(table, "\n") {
		f := strings.Fields(line)
		if len(f) == 10 && f[0] == "00000000000000000000000000000000" && f[1] == "00" && f[9] == ifc {
			return true
		}
	}
	return false
}
