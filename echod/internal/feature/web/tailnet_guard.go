package web

import (
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
)

// A host on the same Wi-Fi can send packets addressed to this device's tailnet address to its wlan0
// (Linux accepts a packet for any of its own addresses on any interface: the weak-host model), and the
// gates here that tell the tailnet from the home network by the address a connection reached
// (ToTailnet) would take such a connection for one over the tailnet. So, whenever a tailnet is up, the
// daemon has the firewall drop what is addressed to one of the device's own tailnet addresses and did
// not arrive on a tailnet interface (tailscale*, netbird*) or on the device itself (lo). Its own chain
// (TECHO5-TSGUARD), jumped to from the top of INPUT, for IPv4 and IPv6, emptied at the first look after
// the daemon starts and when the addresses change, and its jump put back when something flushes INPUT
// (the Dot's firewall does). Not the tailnet's range as a whole: some home networks are numbered in
// 100.64.0.0/10 (see Away), and nothing for them is dropped, only what is addressed to this device's own
// tailnet address. Tailscale's and NetBird's own traffic arrives on their interfaces and is let through
// (it is what the rules return for); a device with no tailnet interface (userspace networking) has no
// addresses here and so no rules.

const guardChain = "TECHO5-TSGUARD"

// guarded is the tailnet addresses the guard was last built for in full (nil while it is not in). Until
// an address is in it, a connection to that address may have come from the Wi-Fi, so what takes the
// tailnet's word for it (TailnetTrusted, TailnetOnlyActive) does not. The addresses, not a flag: when
// the tailnet's address changes, the new one is not guarded until the next round builds the guard for
// it, and is not trusted until then either.
var guarded atomic.Pointer[[]netip.Addr]

// Guarded is whether the guard is in for a tailnet address; a variable, for tests.
var Guarded = func(a netip.Addr) bool {
	p := guarded.Load()
	return p != nil && slices.Contains(*p, a.Unmap())
}

// GuardUp is whether the guard is in for every tailnet address the device has now (and it has one).
func GuardUp() bool {
	live := TailnetAddrs()
	for _, a := range live {
		if !Guarded(a) {
			return false
		}
	}
	return len(live) > 0
}

// TailnetTrusted is ToTailnet where it lets something through: a connection to the device's own tailnet
// address is taken for the tailnet's only while the guard keeps the Wi-Fi from sending to that address.
func TailnetTrusted(local string) bool {
	if !ToTailnet(local) {
		return false
	}
	host, _, err := net.SplitHostPort(local)
	if err != nil {
		host = local
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && Guarded(ip)
}

// guardAddrs are the device's own tailnet addresses to guard, by family; a variable, for the tests.
var guardAddrs = func() []netip.Addr {
	if !meshUp() {
		return nil
	}
	return TailnetAddrs()
}

// guardRule is one rule of a chain after its name: let through what came in on an interface that is allowed
// (wild is iptables' trailing-plus match), and then drop the rest addressed to the address.
func guardRules(a netip.Addr) [][]string {
	d := a.String()
	if a.Is4() {
		d += "/32"
	} else {
		d += "/128"
	}
	out := [][]string{}
	for _, i := range []string{"tailscale+", "netbird+", "lo"} {
		out = append(out, []string{"-d", d, "-i", i, "-j", "RETURN"})
	}
	return append(out, []string{"-d", d, "-j", "DROP"})
}

// guardTailnet brings the firewall to what the tailnet addresses now say. Run each round of the web
// port's loop, after the other doors have been looked at: the first look clears whatever a daemon that
// went down left, a change of addresses makes the rules again, and otherwise the jump is put back first
// in INPUT where another door (the TLS port's, an add-on's, AirPlay's: each inserts at the top) has put
// its own above it. A guard that could not be built in full is not kept and not counted as built: the
// next round makes it again.
func (f *Feature) guardTailnet() {
	if !doorOn() {
		return
	}
	var v4, v6 []string
	for _, a := range guardAddrs() {
		a = a.Unmap()
		if a.Is4() {
			v4 = append(v4, a.String())
		} else {
			v6 = append(v6, a.String())
		}
	}
	sort.Strings(v4)
	sort.Strings(v6)
	key := strings.Join(v4, ",") + "|" + strings.Join(v6, ",")
	if f.guardInit && key == f.guardKey {
		ok := true
		for i, list := range [][]string{v4, v6} {
			if len(list) > 0 && !guardFirst(doorTools[i]) {
				ok = false
			}
		}
		if ok {
			return
		}
	}
	guarded.Store(nil) // until it is built again below
	built := true
	for i, t := range doorTools {
		list := v4
		if i == 1 {
			list = v6
		}
		guardFlush(t)
		if len(list) == 0 {
			continue
		}
		if !guardBuild(t, list) {
			guardFlush(t)
			built = false
		}
	}
	if !built {
		f.guardInit = false // not kept as built: the next round tries again
		return
	}
	if !f.guardInit || key != f.guardKey {
		slog.Info("tailnet guard: packets for the tailnet address from other interfaces are dropped", "v4", len(v4), "v6", len(v6))
	}
	f.guardInit, f.guardKey = true, key
	in := []netip.Addr{}
	for _, s := range append(append([]string{}, v4...), v6...) {
		if a, err := netip.ParseAddr(s); err == nil {
			in = append(in, a)
		}
	}
	guarded.Store(&in)
}

// guardBuild makes the chain for a family's addresses and puts its jump first in INPUT. It reports
// whether every rule went in: the let-through rules first and the drop last, and the drop is not added
// after a let-through that failed, which would cut off the tailnet itself.
func guardBuild(t string, list []string) bool {
	if err := doorRun(t, "-N", guardChain); err != nil {
		slog.Warn("tailnet guard: the chain could not be made", "tool", t, "err", err)
		return false
	}
	for _, s := range list {
		a, _ := netip.ParseAddr(s)
		for _, r := range guardRules(a) {
			if err := doorRun(t, append([]string{"-A", guardChain}, r...)...); err != nil {
				slog.Warn("tailnet guard: a rule could not be added; the guard is not put in", "tool", t, "err", err)
				return false
			}
		}
	}
	if err := doorRun(t, "-I", "INPUT", "1", "-j", guardChain); err != nil {
		slog.Warn("tailnet guard: the jump could not be added", "tool", t, "err", err)
		return false
	}
	return true
}

// guardFirst makes the guard's jump the first rule of INPUT, and the only copy of it, and reports whether
// it is. The rules are read (iptables -S); where they cannot be, the jump's being there at all is what
// is looked for.
func guardFirst(tool string) bool {
	jump := "-A INPUT -j " + guardChain
	rules := inputRules(tool)
	if rules == nil {
		return doorRun(tool, "-C", "INPUT", "-j", guardChain) == nil ||
			doorRun(tool, "-I", "INPUT", "1", "-j", guardChain) == nil
	}
	if len(rules) == 0 || rules[0] != jump {
		if err := doorRun(tool, "-I", "INPUT", "1", "-j", guardChain); err != nil {
			slog.Warn("tailnet guard: the jump could not be put first", "tool", tool, "err", err)
			return false
		}
		if rules = inputRules(tool); rules == nil {
			return true
		}
	}
	// Any other copy, from the last up so the numbers hold.
	for i := len(rules) - 1; i >= 1; i-- {
		if rules[i] == jump {
			_ = doorRun(tool, "-D", "INPUT", strconv.Itoa(i+1))
		}
	}
	return true
}

// inputRules is INPUT's rules in order, as iptables -S writes them ("-A INPUT ..."), or nil if they
// could not be read.
func inputRules(tool string) []string {
	out, err := doorOutput(tool, "-S", "INPUT")
	if err != nil {
		return nil
	}
	rules := []string{}
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "-A INPUT ") {
			rules = append(rules, l)
		}
	}
	return rules
}

// guardFlush takes the guard away: every copy of the jump, then the chain.
func guardFlush(tool string) {
	for range 4 {
		if doorRun(tool, "-D", "INPUT", "-j", guardChain) != nil {
			break
		}
	}
	_ = doorRun(tool, "-F", guardChain)
	_ = doorRun(tool, "-X", guardChain)
}
