package zigbee

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hapeers"
)

const hwHA, hwRouter, hwOther = "HA-HA-", "ROUTER", "OTHER-"

var (
	router4 = netip.MustParseAddr("198.51.100.1")
	router6 = netip.MustParseAddr("fe80::1")
)

// home is a network where Home Assistant's machine has both kinds of address.
func home() neighbors {
	return neighbors{
		hw: map[netip.Addr]string{
			router4: hwRouter, router6: hwRouter, addr7: hwHA, addrV: hwHA, addr8: hwOther,
		},
		routers: []netip.Addr{router4, router6},
	}
}

func TestPartner(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*neighbors)
		ip     netip.Addr
		how    finding
	}{
		"the same machine":        {func(*neighbors) {}, addr7, found},
		"no router":               {func(n *neighbors) { n.routers = nil }, addr7, found},
		"no IPv4 address seen":    {func(n *neighbors) { delete(n.hw, addr7) }, netip.Addr{}, unknown},
		"not on this network":     {func(n *neighbors) { delete(n.hw, addrV) }, netip.Addr{}, unknown},
		"by way of the router":    {func(n *neighbors) { n.hw[addrV] = hwRouter }, netip.Addr{}, unsure},
		"a router not known":      {func(n *neighbors) { delete(n.hw, router6) }, netip.Addr{}, unknown},
		"several behind one card": {func(n *neighbors) { n.hw[addr8] = hwHA }, netip.Addr{}, unsure},
		"an empty table":          {func(n *neighbors) { *n = neighbors{} }, netip.Addr{}, unknown},
	} {
		n := home()
		c.change(&n)
		if ip, how := n.partner(addrV); ip != c.ip || how != c.how {
			t.Errorf("%s: %v %v, want %v %v", name, ip, how, c.ip, c.how)
		}
	}
}

// useNeighbors has lookNeighbors answer from what the test sets.
func useNeighbors(t *testing.T) (set func(neighbors, error)) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	var mu sync.Mutex
	var table neighbors
	var fail error
	was := lookNeighbors
	lookNeighbors = func() (neighbors, error) {
		mu.Lock()
		defer mu.Unlock()
		return table, fail
	}
	t.Cleanup(func() { lookNeighbors = was })
	t.Cleanup(hapeers.Default.Forget)
	return func(n neighbors, err error) {
		mu.Lock()
		defer mu.Unlock()
		table, fail = n, err
	}
}

func joined(a netip.Addr) (left func()) {
	return hapeers.Default.Joined(&net.TCPAddr{IP: net.IP(a.AsSlice())})
}

// Home Assistant on IPv6: its machine's IPv4 address may use the radio, and nobody else's.
func TestAPartnerIsAllowed(t *testing.T) {
	set := useNeighbors(t)
	set(home(), nil)
	if allowed(addr7) {
		t.Fatal("allowed with no Home Assistant connected")
	}
	left := joined(addrV)
	for a, want := range map[netip.Addr]bool{addr7: true, addrV: true, addr8: false, router4: false, router6: false} {
		if allowed(a) != want {
			t.Errorf("%s allowed: %v, want %v", a, !want, want)
		}
	}
	if got, missing := addresses(); !slices.Equal(got, []netip.Addr{addrV, addr7}) || missing {
		t.Errorf("rules for %v, missing %v", got, missing)
	}

	// The machine restarts: gone from the table, and still within grace.
	left()
	set(neighbors{}, nil)
	if !allowed(addr7) {
		t.Error("Home Assistant restarting lost it the radio")
	}
	set(neighbors{}, errors.New("no table"))
	if !allowed(addr7) {
		t.Error("a table that can't be read lost it the radio")
	}

	// Another machine turns up behind the same hardware address.
	n := home()
	n.hw[addr8] = hwHA
	set(n, nil)
	if allowed(addr7) || allowed(addr8) {
		t.Error("allowed though it isn't sure to be one machine")
	}
	set(home(), nil)
	if !allowed(addr7) {
		t.Error("not allowed again")
	}
	hapeers.Default.Forget()
	if allowed(addr7) {
		t.Error("allowed after the key was thrown away")
	}
}

// On IPv4 nothing changes: only the address itself.
func TestNoPartnerForIPv4(t *testing.T) {
	set := useNeighbors(t)
	set(home(), nil)
	defer joined(addr7)()
	if got, missing := addresses(); !slices.Equal(got, []netip.Addr{addr7}) || missing || allowed(addrV) {
		t.Errorf("rules for %v, missing %v, IPv6 allowed %v", got, missing, allowed(addrV))
	}
}

// The IPv4 address shows in the table only once the machine tries to connect: the firewall lets it in soon
// after, long before the rules' own turn.
func TestADoorForAPartnerThatTurnsUp(t *testing.T) {
	quickTimes(t)
	f := useTables(t)
	was := partnerAgain
	partnerAgain = 10 * time.Millisecond
	t.Cleanup(func() { partnerAgain = was })
	path, _ := program(t, "", echoes)
	z, _ := feature(t, path)
	set := useNeighbors(t)
	n := home()
	delete(n.hw, addr7)
	set(n, nil)
	defer joined(addrV)()
	z.on.OnCommand(true)
	eventually(t, "IPv6 alone", func() bool { return slices.Equal(f.now(), []string{doorV}) })
	set(home(), nil)
	eventually(t, "both", func() bool { return slices.Equal(f.now(), []string{doorV, door7}) })
	hapeers.Default.Forget()
	eventually(t, "none", func() bool { return len(f.now()) == 0 })
	z.on.OnCommand(false)
	z.shows(t, stateOff)
}

// neighborMsg is an entry as the kernel sends it.
func neighborMsg(ifindex int32, state uint16, ip netip.Addr, hw string) []byte {
	b := make([]byte, 12)
	binary.NativeEndian.PutUint32(b[4:], uint32(ifindex))
	binary.NativeEndian.PutUint16(b[8:], state)
	attr := func(kind uint16, v []byte) {
		b = binary.NativeEndian.AppendUint16(b, uint16(4+len(v)))
		b = binary.NativeEndian.AppendUint16(b, kind)
		b = append(b, v...)
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
	}
	attr(1, ip.AsSlice())
	attr(4, []byte{0, 0, 0, 0}) // NDA_PROBES
	if hw != "" {
		attr(2, []byte(hw))
	}
	return b
}

func TestNeighborIn(t *testing.T) {
	for _, a := range []netip.Addr{addr7, addrV} {
		for state, want := range map[uint16]bool{0x01: false, 0x02: true, 0x04: true, 0x08: true, 0x10: true, 0x20: false, 0x40: false, 0x80: true} {
			ip, hw, ok := neighborIn(neighborMsg(3, state, a, hwHA), 3)
			if ok != want || ok && (ip != a || hw != hwHA) {
				t.Errorf("%s in state %#x: %v %q %v", a, state, ip, hw, ok)
			}
		}
	}
	if _, _, ok := neighborIn(neighborMsg(4, 2, addr7, hwHA), 3); ok {
		t.Error("taken from another interface")
	}
	if _, _, ok := neighborIn(neighborMsg(3, 2, addr7, ""), 3); ok {
		t.Error("taken with no hardware address")
	}
	if _, _, ok := neighborIn(neighborMsg(3, 2, addr7, "\x00\x00\x00\x00\x00\x00"), 3); ok {
		t.Error("taken with a hardware address of zeros")
	}
	whole := neighborMsg(3, 2, addr7, hwHA)
	for i := range whole { // cut off anywhere: no panic
		neighborIn(whole[:i], 3)
	}
}

func TestRouters6(t *testing.T) {
	const zero = "00000000000000000000000000000000"
	table := zero + " 00 " + zero + " 00 fe800000000000000000000000000001 00000400 00000001 00000000 00450003    wlan0\n" +
		"20010db8000000000000000000000000 40 " + zero + " 00 " + zero + " 00000100 00000001 00000000 00400001    wlan0\n" +
		zero + " 00 " + zero + " 00 fe800000000000000000000000000002 00000400 00000001 00000000 00450003     eth0\n" +
		zero + " 00 " + zero + " 00 " + zero + " ffffffff 00000001 00000000 00200200       lo\n"
	if got := routers6(table, "wlan0"); !slices.Equal(got, []netip.Addr{router6}) {
		t.Errorf("%v, want %v", got, router6)
	}
}
