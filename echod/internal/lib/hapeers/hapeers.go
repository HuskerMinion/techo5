// Package hapeers is the addresses Home Assistant is connected to this device from: those of the ESPHome
// API connections that have proven they hold the device's key. A feature with a port that has no login of
// its own (feature/zigbee) asks here who is Home Assistant.
//
// Only feature/api says who has joined, and only for a connection on a link with a key of the device's own:
// one in the clear, or on the all-zeros key a device waits to be added with, never counts (feature/api,
// clients.go). It is all in memory, gone when the daemon stops.
package hapeers

import (
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
)

// kept is how long an address nobody has asked about since it left is remembered at most: well past any
// grace a caller gives (Known), so the list does not grow with a Home Assistant whose address changes.
const kept = 24 * time.Hour

// peer is one address: how many connections are open from it, and when the last one ended.
type peer struct {
	open int
	left time.Time
}

// Set is the addresses.
type Set struct {
	// Forgotten fires when every address was dropped (Forget), after they are gone.
	Forgotten hook.Hook[struct{}]

	// Changed fires when who is connected has changed. It runs on a connection's own goroutine: a listener
	// must not block.
	Changed hook.Hook[struct{}]

	mu    sync.Mutex
	peers map[netip.Addr]*peer
	now   func() time.Time // time.Now; tests set their own
}

// Default is the one feature/api fills.
var Default = &Set{}

func (s *Set) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Joined records a connection from addr that holds the device's key, and answers what to call, once, when
// it ends.
func (s *Set) Joined(addr net.Addr) (left func()) {
	ip := Of(addr)
	if !ip.IsValid() {
		return func() {}
	}
	defer s.Changed.Emit(struct{}{}) // after the lock is let go
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock()
	for a, p := range s.peers {
		if p.open == 0 && now.Sub(p.left) > kept {
			delete(s.peers, a)
		}
	}
	p := s.peers[ip]
	if p == nil {
		if s.peers == nil {
			s.peers = map[netip.Addr]*peer{}
		}
		p = &peer{}
		s.peers[ip] = p
	}
	p.open++
	var once sync.Once
	return func() {
		once.Do(func() {
			defer s.Changed.Emit(struct{}{})
			s.mu.Lock()
			defer s.mu.Unlock()
			// An entry forgotten since is no longer in the map: this changes nothing anyone sees.
			p.open--
			p.left = s.clock()
		})
	}
}

// Known is whether Home Assistant is connected from ip now, or was within grace.
func (s *Set) Known(ip netip.Addr, grace time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.peers[Clean(ip)]
	return p != nil && (p.open > 0 || s.clock().Sub(p.left) <= grace)
}

// List is every address Known answers yes for, in order.
func (s *Set) List(grace time.Duration) []netip.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []netip.Addr
	for a, p := range s.peers {
		if p.open > 0 || s.clock().Sub(p.left) <= grace {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, netip.Addr.Compare)
	return out
}

// Forget drops every address, for a device whose key was thrown away: the Home Assistant that had it is not
// this device's any longer (feature/api, adopt.go).
func (s *Set) Forget() {
	s.mu.Lock()
	s.peers = nil
	s.mu.Unlock()
	s.Forgotten.Emit(struct{}{})
	s.Changed.Emit(struct{}{})
}

// Of is a TCP connection's address without its port, as Clean has it; the zero Addr for anything else.
func Of(addr net.Addr) netip.Addr {
	t, ok := addr.(*net.TCPAddr)
	if !ok || t == nil {
		return netip.Addr{}
	}
	ip, _ := netip.AddrFromSlice(t.IP)
	return Clean(ip)
}

// Clean is ip as addresses are compared here: an IPv4 address that came in over an IPv6 socket
// (::ffff:198.51.100.7) is the IPv4 one, and a link-local one goes without its interface.
func Clean(ip netip.Addr) netip.Addr { return ip.Unmap().WithZone("") }
