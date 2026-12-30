package zigbee

import (
	"log/slog"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hapeers"
)

// Home Assistant may hold its API connection over IPv6 while what uses the radio, on the same machine, comes
// over IPv4: the address people are told to give it. So for a Home Assistant on IPv6 its machine's IPv4
// address may use the radio as well. The kernel's neighbor table says which it is: the one with the same
// hardware address, on the Wi-Fi's own network.
//
// It is left alone when that would not be sure to be one machine: the hardware address is a router's, which
// may answer for others, or it has more than one IPv4 address, as everything behind some Wi-Fi extenders
// does. Then the setup page's one more address is the way, as before.

// neighbors is the kernel's neighbor table: the hardware address of each address, and the default routers.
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

// partner is the IPv4 address of the machine that has the IPv6 address ip.
func (n neighbors) partner(ip netip.Addr) (netip.Addr, finding) {
	hw := n.hw[ip]
	if hw == "" {
		return netip.Addr{}, unknown
	}
	for _, r := range n.routers {
		switch n.hw[r] {
		case hw:
			return netip.Addr{}, unsure
		case "":
			return netip.Addr{}, unknown // it could be this one
		}
	}
	var out netip.Addr
	for a, h := range n.hw {
		if h != hw || !a.Is4() {
			continue
		}
		if out.IsValid() {
			return netip.Addr{}, unsure
		}
		out = a
	}
	if !out.IsValid() {
		return netip.Addr{}, unknown
	}
	return out, found
}

// lookNeighbors is neighborsNow; a variable, for tests.
var lookNeighbors = neighborsNow

// partners remembers what was found for each of Home Assistant's addresses for as long as that one may use
// the radio: a machine that restarts drops out of the table, and grace is there to cover that.
type partners struct {
	mu sync.Mutex
	of map[netip.Addr]netip.Addr
}

var shares partners

// list is the IPv4 addresses that go with Home Assistant's IPv6 ones. missing is whether there is one with
// none yet: the table has it only once that machine has tried to connect.
func (p *partners) list() (out []netip.Addr, missing bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	peers := slices.DeleteFunc(hapeers.Default.List(grace), func(a netip.Addr) bool { return !a.Is6() })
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
		switch ip, how := table.partner(a); how {
		case found:
			if p.of == nil {
				p.of = map[netip.Addr]netip.Addr{}
			}
			if p.of[a] != ip {
				slog.Info("zigbee: Home Assistant is connected over IPv6, its IPv4 address may use the radio too", "address", ip)
			}
			p.of[a] = ip
		case unsure:
			delete(p.of, a)
		}
		if ip, ok := p.of[a]; !ok {
			missing = true
		} else if !slices.Contains(out, ip) {
			out = append(out, ip)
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
