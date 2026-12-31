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

const hwHA, hwRouter, hwOther = "\x02HA-HA", "\x02ROUTR", "\x02OTHER"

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
		if m, how := n.partner(addrV); how != c.how || how == found && m.ip != c.ip {
			t.Errorf("%s: %v %v, want %v %v", name, m.ip, how, c.ip, c.how)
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
	if b[0] = 2; ip.Is6() { // AF_INET, AF_INET6
		b[0] = 10
	}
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
	if _, _, ok := neighborIn(neighborMsg(3, 2, addr7, "\x01\x00\x5e\x00\x00\x01"), 3); ok {
		t.Error("taken with a group's hardware address")
	}
	other := neighborMsg(3, 2, addr7, hwHA)
	other[0] = 10
	if _, _, ok := neighborIn(other, 3); ok {
		t.Error("an IPv4 address taken in an IPv6 entry")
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

func TestRouters4(t *testing.T) {
	table := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\n" +
		"wlan0\t00000000\t016433C6\t0003\t0\t0\t0\t00000000\n" +
		"wlan0\t00000000\t026433C6\t0003\t0\t0\t9\t00000000\n" +
		"wlan0\t0000000A\t036433C6\t0003\t0\t0\t0\t000000FF\n" +
		"eth0\t00000000\t046433C6\t0003\t0\t0\t0\t00000000\n" +
		"wlan0\t006433C6\t00000000\t0001\t0\t0\t0\t00FFFFFF\n"
	want := []netip.Addr{router4, netip.MustParseAddr("198.51.100.2"), netip.MustParseAddr("198.51.100.3")}
	if got := routers4(table, "wlan0"); !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// What the table says against a machine found before takes it back, connected or within grace; a table the
// machine is not in does not.
func TestAPartnerIsTakenBack(t *testing.T) {
	for name, c := range map[string]struct {
		change  func(*neighbors)
		allowed bool
	}{
		"nothing changed":                     {func(*neighbors) {}, true},
		"both gone":                           {func(n *neighbors) { delete(n.hw, addrV); delete(n.hw, addr7) }, true},
		"IPv4 gone":                           {func(n *neighbors) { delete(n.hw, addr7) }, true},
		"IPv4 at another machine":             {func(n *neighbors) { n.hw[addr7] = hwOther }, false},
		"IPv4 at another machine, IPv6 gone":  {func(n *neighbors) { n.hw[addr7] = hwOther; delete(n.hw, addrV) }, false},
		"IPv6 at another machine":             {func(n *neighbors) { n.hw[addrV] = "\x02THIRD"; delete(n.hw, addr7) }, false},
		"another IPv4 instead, IPv6 gone":     {func(n *neighbors) { delete(n.hw, addrV); delete(n.hw, addr7); n.hw[addr8] = hwHA }, false},
		"the router has the hardware address": {func(n *neighbors) { n.hw[router4] = hwHA; delete(n.hw, addrV); delete(n.hw, addr7) }, false},
		"another IPv4, a router not known":    {func(n *neighbors) { delete(n.hw, router6); delete(n.hw, addr7); n.hw[addr8] = hwHA }, false},
		"a second IPv4, a router not known":   {func(n *neighbors) { delete(n.hw, router6); n.hw[addr8] = hwHA }, false},
		"a later router, one not known":       {func(n *neighbors) { delete(n.hw, router4); n.hw[router6] = hwHA }, false},
		"a router not known":                  {func(n *neighbors) { delete(n.hw, router6) }, true},
		"a second IPv4 beside it, IPv6 gone":  {func(n *neighbors) { delete(n.hw, addrV); n.hw[addr8] = hwHA }, false},
	} {
		for _, connected := range []bool{true, false} {
			set := useNeighbors(t)
			set(home(), nil)
			left := joined(addrV)
			if !allowed(addr7) {
				t.Fatal("not allowed to begin with")
			}
			if !connected {
				left()
			}
			shares.revoked()
			n := home()
			c.change(&n)
			set(n, nil)
			if got := allowed(addr7); got != c.allowed {
				t.Errorf("%s, connected %v: allowed %v", name, connected, got)
			}
			if got := shares.revoked(); got == c.allowed {
				t.Errorf("%s, connected %v: taken back %v", name, connected, got)
			}
			left()
			hapeers.Default.Forget()
			shares.forget()
		}
	}
}

// Not one machine for certain: nothing to wait for, so the table is not asked every few seconds.
func TestUnsureIsNotMissing(t *testing.T) {
	set := useNeighbors(t)
	defer joined(addrV)()
	n := home()
	n.hw[addr8] = hwHA
	set(n, nil)
	if _, missing := addresses(); missing {
		t.Error("said to be missing")
	}
	delete(n.hw, addr7)
	delete(n.hw, addr8)
	set(n, nil)
	if _, missing := addresses(); !missing {
		t.Error("not said to be missing")
	}
}

// A client that came in by an address that is taken back is let go: its rule gone, the firewall still lets
// an open connection through. One whose address only ran out of grace keeps the radio.
func TestAClientOfAPartnerTakenBackIsLetGo(t *testing.T) {
	quickTimes(t)
	useTables(t)
	was := doorsAgain
	doorsAgain = 20 * time.Millisecond
	t.Cleanup(func() { doorsAgain = was })
	path, _ := program(t, "", echoes)
	z, addr := feature(t, path)
	z.srv.allowed = allowed // the test's feature lets everyone in
	set := useNeighbors(t)
	local := netip.MustParseAddr("127.0.0.1")
	n := home()
	n.hw[local] = hwHA
	delete(n.hw, addr7)
	set(n, nil)
	defer joined(addrV)()
	z.on.OnCommand(true)
	z.shows(t, stateWaiting)
	c, err := net.Dial("tcp", opened(t, addr))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	z.shows(t, stateInUse)
	time.Sleep(100 * time.Millisecond)
	has(t, c, "still here")
	n = home()
	n.hw[local] = hwOther
	set(n, nil)
	z.shows(t, stateWaiting)
	closed(t, c)
	z.on.OnCommand(false)
	z.shows(t, stateOff)
}
