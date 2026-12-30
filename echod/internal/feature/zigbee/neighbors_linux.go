package zigbee

import (
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// wlan is the interface the port is let in on (doorRule).
const wlan = "wlan0"

// neighborsNow is what the kernel knows of the machines on the Wi-Fi's own network, and the default routers.
func neighborsNow() (neighbors, error) {
	ifc, err := net.InterfaceByName(wlan)
	if err != nil {
		return neighbors{}, err
	}
	rib, err := syscall.NetlinkRIB(syscall.RTM_GETNEIGH, syscall.AF_UNSPEC)
	if err != nil {
		return neighbors{}, err
	}
	msgs, err := syscall.ParseNetlinkMessage(rib)
	if err != nil {
		return neighbors{}, err
	}
	n := neighbors{hw: map[netip.Addr]string{}}
	for _, m := range msgs {
		if m.Header.Type != syscall.RTM_NEWNEIGH {
			continue
		}
		if ip, hw, ok := neighborIn(m.Data, ifc.Index); ok {
			n.hw[ip] = hw
		}
	}
	if ip, ok := netip.AddrFromSlice(wifi.Gateway()); ok {
		n.routers = append(n.routers, ip.Unmap())
	}
	if b, err := os.ReadFile("/proc/net/ipv6_route"); err == nil {
		n.routers = append(n.routers, routers6(string(b), wlan)...)
	} else if !os.IsNotExist(err) { // not there: a kernel with IPv6 off
		return neighbors{}, err
	}
	return n, nil
}

// neighborIn reads one entry of the kernel's table: struct ndmsg (family, padding, interface, state, flags,
// type), then attributes. ok is false for one on another interface, or whose hardware address is not known
// or no longer answers.
func neighborIn(b []byte, ifindex int) (ip netip.Addr, hw string, ok bool) {
	const (
		header = 12
		// NUD_REACHABLE, STALE, DELAY, PROBE and PERMANENT.
		known   = 0x02 | 0x04 | 0x08 | 0x10 | 0x80
		attrDst = 1 // NDA_DST
		attrHW  = 2 // NDA_LLADDR
	)
	if len(b) < header || int(int32(binary.NativeEndian.Uint32(b[4:]))) != ifindex ||
		binary.NativeEndian.Uint16(b[8:])&known == 0 {
		return netip.Addr{}, "", false
	}
	for b = b[header:]; len(b) >= 4; {
		size := int(binary.NativeEndian.Uint16(b))
		if size < 4 || size > len(b) {
			break
		}
		switch v := b[4:size]; binary.NativeEndian.Uint16(b[2:]) {
		case attrDst:
			ip, _ = netip.AddrFromSlice(v)
		case attrHW:
			if len(v) == 6 && string(v) != "\x00\x00\x00\x00\x00\x00" {
				hw = string(v)
			}
		}
		b = b[min((size+3)&^3, len(b)):]
	}
	return ip.Unmap(), hw, ip.IsValid() && hw != ""
}

// routers6 is the next hop of every IPv6 default route out of ifc in /proc/net/ipv6_route (lib/wifi,
// defaultRoute6, has its columns).
func routers6(table, ifc string) (out []netip.Addr) {
	for _, line := range strings.Split(table, "\n") {
		f := strings.Fields(line)
		if len(f) != 10 || f[0] != strings.Repeat("0", 32) || f[1] != "00" || f[9] != ifc {
			continue
		}
		b, err := hex.DecodeString(f[4])
		if ip, ok := netip.AddrFromSlice(b); err == nil && ok && !ip.IsUnspecified() {
			out = append(out, ip)
		}
	}
	return out
}
