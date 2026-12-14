package web

import (
	"fmt"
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

// guardFamily is the tailnet guard of one family as the run loop keeps it.
type guardFamily struct {
	built  bool   // the guard is in for key's addresses (or there are none and nothing is left)
	key    string // the addresses it was built for
	failed bool   // the last build failed and was said: said again only after one works
}

// guardTailnet brings the firewall to what the tailnet addresses now say. Run each round of the web
// port's loop, after the other doors have been looked at: the first look clears whatever a daemon that
// went down left, a change of addresses makes the rules again, and otherwise the jump is put back first
// in INPUT where another door (the TLS port's, an add-on's, AirPlay's: each inserts at the top) has put
// its own above it. IPv4 and IPv6 are each their own: a guard that could not be built in full for one is
// not kept, its addresses are not counted as guarded (so a connection to them is never trusted), and the
// next round makes it again, without touching the other's. A failure is said once until a build works,
// so a device with no IPv6 firewall (no ip6tables-legacy) is not logged about each round.
func (f *Feature) guardTailnet() {
	if !doorOn() {
		return
	}
	var lists [2][]string
	for _, a := range guardAddrs() {
		a = a.Unmap()
		if a.Is4() {
			lists[0] = append(lists[0], a.String())
		} else {
			lists[1] = append(lists[1], a.String())
		}
	}
	for i := range lists {
		sort.Strings(lists[i])
	}
	in := []netip.Addr{}
	changed := false
	for i, t := range doorTools {
		list, g := lists[i], &f.guard[i]
		key := strings.Join(list, ",")
		if g.built && key == g.key && (len(list) == 0 || guardDropsIn(t, list) && guardFirst(t)) {
			in = appendAddrs(in, list)
			continue
		}
		unguard(i == 0) // this family's addresses are not trusted until it is built again below
		guardFlush(t)
		var err error
		if len(list) > 0 {
			if err = guardBuild(t, list); err != nil {
				guardFlush(t)
			}
		}
		if err != nil {
			if !g.failed {
				slog.Warn("tailnet guard: not put in, so a connection to the tailnet address is not trusted; tried again each round",
					"tool", t, "err", err)
			}
			g.built, g.failed = false, true
			continue
		}
		if len(list) > 0 && (!g.built || key != g.key || g.failed) {
			changed = true
		}
		g.built, g.key, g.failed = true, key, false
		in = appendAddrs(in, list)
	}
	if changed {
		slog.Info("tailnet guard: packets for the tailnet address from other interfaces are dropped",
			"v4", len(lists[0]), "v6", len(lists[1]))
	}
	guarded.Store(&in)
}

// unguard takes one family's addresses out of guarded, leaving the other's as they are.
func unguard(v4 bool) {
	p := guarded.Load()
	if p == nil {
		return
	}
	keep := []netip.Addr{}
	for _, a := range *p {
		if a.Is4() != v4 {
			keep = append(keep, a)
		}
	}
	guarded.Store(&keep)
}

// appendAddrs adds the parsed addresses of list to in.
func appendAddrs(in []netip.Addr, list []string) []netip.Addr {
	for _, s := range list {
		if a, err := netip.ParseAddr(s); err == nil {
			in = append(in, a)
		}
	}
	return in
}

// guardBuild makes the chain for a family's addresses and puts its jump first in INPUT. It says why
// not every rule went in: the let-through rules go first and the drop last, and the drop is not added
// after a let-through that failed, which would cut off the tailnet itself.
func guardBuild(t string, list []string) error {
	if err := doorRun(t, "-N", guardChain); err != nil {
		return fmt.Errorf("the chain could not be made: %w", err)
	}
	for _, s := range list {
		a, _ := netip.ParseAddr(s)
		for _, r := range guardRules(a) {
			if err := doorRun(t, append([]string{"-A", guardChain}, r...)...); err != nil {
				return fmt.Errorf("a rule could not be added: %w", err)
			}
		}
	}
	if err := doorRun(t, "-I", "INPUT", "1", "-j", guardChain); err != nil {
		return fmt.Errorf("the jump could not be added: %w", err)
	}
	return nil
}

// guardDropsIn is whether the chain still drops for each of list's addresses, as guardBuild made it:
// a flushed chain (iptables -F) keeps its jump and lets everything through, so the jump alone is not
// the guard.
func guardDropsIn(t string, list []string) bool {
	for _, s := range list {
		a, err := netip.ParseAddr(s)
		if err != nil {
			return false
		}
		rules := guardRules(a)
		if doorRun(t, append([]string{"-C", guardChain}, rules[len(rules)-1]...)...) != nil {
			return false
		}
	}
	return true
}

// guardBlindMax caps the copies of the jump put on top while INPUT cannot be read; blindTops counts
// them per tool since INPUT was last read. Only the guard loop touches it.
const guardBlindMax = 16

var blindTops = map[string]int{}

// guardFirst makes the guard's jump the first rule of INPUT, and the only copy of it, and reports whether
// it is. The rules are read (iptables -S), twice if the first read fails (the xtables lock held a
// moment). Where they still cannot be read, one more copy of the jump is put at the top, which puts it
// first without knowing where the others are (the next round that reads INPUT takes them out), and the
// guard's chain itself is left as it is:
// flushing and building it again for a read that failed would leave the tailnet unguarded meanwhile.
func guardFirst(tool string) bool {
	jump := "-A INPUT -j " + guardChain
	rules := inputRules(tool)
	if rules == nil {
		rules = inputRules(tool)
	}
	if rules == nil {
		// Only put a copy on top: taking the others out first would leave a moment with no jump, and
		// none at all if this insert then fails. A second copy further down is harmless, and the next
		// round that can read INPUT keeps one ([ring]'s check). While INPUT stays unreadable, at most
		// guardBlindMax copies go in this way, so a lock that never clears does not grow INPUT for ever.
		if blindTops[tool] >= guardBlindMax {
			// No more copies; but a jump that is gone (INPUT flushed meanwhile) is not reported as in
			// place: -C needs no -S, and false lets the caller build the guard again ([ring]'s check).
			return doorRun(tool, "-C", "INPUT", "-j", guardChain) == nil
		}
		if err := doorRun(tool, "-I", "INPUT", "1", "-j", guardChain); err != nil {
			slog.Warn("tailnet guard: the jump could not be put first", "tool", tool, "err", err)
			return false
		}
		blindTops[tool]++
		return true
	}
	delete(blindTops, tool)
	if len(rules) == 0 || rules[0] != jump {
		if err := doorRun(tool, "-I", "INPUT", "1", "-j", guardChain); err != nil {
			slog.Warn("tailnet guard: the jump could not be put first", "tool", tool, "err", err)
			return false
		}
		if rules = inputRules(tool); rules == nil {
			return true
		}
	}
	// Any other copy, the last one each time, with INPUT read again just before each: numbers read once
	// would go stale if another program (tailscaled) put a rule in meanwhile, and the wrong rule would go.
	for range guardBlindMax + 2 {
		// The topmost copy is the one kept, wherever a rule put in meanwhile has moved it: only a copy
		// below it goes, so the last jump is never the one taken out.
		first, last := slices.Index(rules, jump), -1
		for i := len(rules) - 1; i > first; i-- {
			if rules[i] == jump {
				last = i
				break
			}
		}
		if first < 0 || last < 0 {
			break
		}
		if doorRun(tool, "-D", "INPUT", strconv.Itoa(last+1)) != nil {
			break
		}
		if rules = inputRules(tool); rules == nil {
			break
		}
		if len(rules) == 0 || rules[0] != jump {
			// Something went on top meanwhile (tailscaled puts its own jump first as it starts): not
			// first now, so the next round puts it first again ([ring]'s check).
			return false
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
	// As many as a run of unreadable rounds can have put in, and two more.
	for range guardBlindMax + 2 {
		if doorRun(tool, "-D", "INPUT", "-j", guardChain) != nil {
			break
		}
	}
	_ = doorRun(tool, "-F", guardChain)
	_ = doorRun(tool, "-X", guardChain)
}
