package zigbee

import (
	"log/slog"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hapeers"
)

// Home Assistant may hold its API connection over IPv6 while what uses the radio, on the same machine, comes
// over IPv4: the address people are told to give it. So for a Home Assistant on IPv6 its machine's IPv4
// address may use the radio as well. The kernel's neighbor table says which it is: the one with the same
// hardware address, on the Wi-Fi's own network.
//
// It is left alone when that would not be sure to be one machine: the hardware address is a router's, which
// may answer for others, or it has more than one IPv4 address, as everything behind some Wi-Fi extenders
// does. Then the setup page's one more address is the way, as before. The kernel's own mark for a router
// (NTF_ROUTER) is not gone by: every machine that forwards has it, and the one Home Assistant runs on does
// with Docker or a border router beside it.

// neighbors is the kernel's neighbor table: the hardware address of each address, and the routers.
type neighbors struct {
	hw      map[netip.Addr]string
	routers []netip.Addr
}

type finding int

const (
	unknown finding = iota // nothing to go by now
	unsure                 // not one machine for certain
	found
)

// machine is a machine's IPv4 address and its hardware address.
type machine struct {
	ip netip.Addr
	hw string
}

// partner is the machine that has the IPv6 address ip. Its addresses count only when it is found.
func (n neighbors) partner(ip netip.Addr) (machine, finding) {
	hw := n.hw[ip]
	if hw == "" {
		return machine{}, unknown
	}
	return n.at(hw)
}

// at is the machine with a hardware address.
func (n neighbors) at(hw string) (machine, finding) {
	blind := false // a router's hardware address is not known: it could be this one
	for _, r := range n.routers {
		switch n.hw[r] {
		case hw:
			return machine{}, unsure
		case "":
			blind = true
		}
	}
	var out netip.Addr
	for a, h := range n.hw {
		if h != hw || !a.Is4() {
			continue
		}
		if out.IsValid() {
			return machine{}, unsure
		}
		out = a
	}
	if blind || !out.IsValid() {
		return machine{out, hw}, unknown
	}
	return machine{out, hw}, found
}

// denies is whether the table speaks against what was found for the IPv6 address ip before. Neither being in
// it does not: that is a machine restarting.
func (n neighbors) denies(ip netip.Addr, was machine) bool {
	for _, a := range []netip.Addr{ip, was.ip} {
		if hw := n.hw[a]; hw != "" && hw != was.hw {
			return true
		}
	}
	now, how := n.at(was.hw)
	return how == unsure || now.ip.IsValid() && now.ip != was.ip
}

// lookNeighbors is neighborsNow; a variable, for tests.
var lookNeighbors = neighborsNow

// partners remembers what was found for each of Home Assistant's addresses for as long as that one may use
// the radio: a machine that restarts drops out of the table, and grace is there to cover that.
type partners struct {
	mu    sync.Mutex
	of    map[netip.Addr]machine
	said  budget
	taken bool // one was taken back: whoever came in by it is to be let go (revoked)
}

var shares = partners{said: budget{most: 5, window: time.Hour}}

// forget drops them all, for a key that was thrown away.
func (p *partners) forget() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.of = nil
}

// revoked is whether one was taken back since it was last asked. An address whose grace ran out is not: its
// client keeps the radio, as Home Assistant's own does.
func (p *partners) revoked() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	was := p.taken
	p.taken = false
	return was
}

// list is the IPv4 addresses that go with Home Assistant's IPv6 ones. missing is whether there is one with
// none yet: the table has it only once that machine has tried to connect.
func (p *partners) list() (out []netip.Addr, missing bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	peers := slices.DeleteFunc(hapeers.Default.List(grace), func(a netip.Addr) bool { return !a.Is6() || web.Away(a.String()) })
	for a := range p.of {
		if !slices.Contains(peers, a) {
			delete(p.of, a)
		}
	}
	if len(peers) == 0 {
		return nil, false
	}
	table, err := lookNeighbors()
	if err != nil {
		slog.Debug("zigbee: the neighbor table could not be read", "err", err)
	}
	for _, a := range peers {
		if was, ok := p.of[a]; ok && err == nil && table.denies(a, was) {
			delete(p.of, a)
			p.taken = true
		}
		m, how := table.partner(a)
		if how == found {
			if p.of == nil {
				p.of = map[netip.Addr]machine{}
			}
			if p.of[a] != m {
				if ok, held := p.said.take(); ok {
					slog.Info("zigbee: Home Assistant is connected over IPv6, its IPv4 address may use the radio too",
						"address", m.ip, "not_logged_before", held)
				}
			}
			p.of[a] = m
		}
		if m, ok := p.of[a]; !ok {
			missing = missing || how == unknown
		} else if !slices.Contains(out, m.ip) {
			out = append(out, m.ip)
		}
	}
	return out, missing
}

// has is whether ip is one of them.
func (p *partners) has(ip netip.Addr) bool {
	if !ip.Is4() {
		return false
	}
	out, _ := p.list()
	return slices.Contains(out, ip)
}

// partnerAgain is how often the table is looked at while an address has no partner: well inside the time a
// connection the firewall drops goes on trying. A variable, for tests.
var partnerAgain = 5 * time.Second
