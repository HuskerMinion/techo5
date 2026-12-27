package hapeers

import (
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func tcp(ip string) net.Addr { return &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000} }

func TestKnownWhileConnectedAndForAGraceAfter(t *testing.T) {
	now := time.Now()
	s := &Set{now: func() time.Time { return now }}
	ha := netip.MustParseAddr("198.51.100.7")

	if s.Known(ha, time.Hour) {
		t.Fatal("known before it ever connected")
	}
	first, second := s.Joined(tcp("198.51.100.7")), s.Joined(tcp("198.51.100.7"))
	now = now.Add(48 * time.Hour)
	if !s.Known(ha, 0) {
		t.Fatal("not known while connected")
	}
	first()
	first() // twice counts once
	if !s.Known(ha, 0) {
		t.Fatal("one of two connections ended and the address went with it")
	}
	second()
	now = now.Add(10 * time.Minute)
	if !s.Known(ha, 10*time.Minute) {
		t.Error("not known at the end of the grace")
	}
	now = now.Add(time.Second)
	if s.Known(ha, 10*time.Minute) {
		t.Error("known past the grace")
	}
	if s.Known(netip.MustParseAddr("198.51.100.8"), time.Hour) {
		t.Error("another address is known")
	}
}

// One address in its different spellings is one address.
func TestAddressForms(t *testing.T) {
	for _, c := range []struct{ joined, asked string }{
		{"198.51.100.7", "::ffff:198.51.100.7"},
		{"::ffff:198.51.100.7", "198.51.100.7"},
		{"2001:db8::7", "2001:db8:0:0::7"},
		{"fe80::1", "fe80::1%wlan0"},
	} {
		s := &Set{}
		s.Joined(tcp(c.joined))
		if !s.Known(netip.MustParseAddr(c.asked), 0) {
			t.Errorf("joined from %s, not known as %s", c.joined, c.asked)
		}
	}
	zoned := &net.TCPAddr{IP: net.ParseIP("fe80::1"), Zone: "wlan0"}
	if got := Of(zoned); got != netip.MustParseAddr("fe80::1") {
		t.Errorf("Of a zoned address: %s", got)
	}
	s := &Set{}
	s.Joined(&net.UnixAddr{Name: "x"})()
	if s.Known(netip.Addr{}, time.Hour) {
		t.Error("no address at all is known")
	}
}

func TestListAndChanged(t *testing.T) {
	now := time.Now()
	s := &Set{now: func() time.Time { return now }}
	changed := 0
	s.Changed.Listen(func(struct{}) { changed++; s.List(0) }) // a listener may ask
	left := s.Joined(tcp("198.51.100.8"))
	s.Joined(tcp("198.51.100.7"))
	a, b := netip.MustParseAddr("198.51.100.7"), netip.MustParseAddr("198.51.100.8")
	if got := s.List(0); !slices.Equal(got, []netip.Addr{a, b}) {
		t.Errorf("listed %v", got)
	}
	left()
	now = now.Add(time.Minute)
	if got := s.List(time.Second); !slices.Equal(got, []netip.Addr{a}) {
		t.Errorf("past the grace, listed %v", got)
	}
	s.Forget()
	if changed != 4 || len(s.List(time.Hour)) != 0 {
		t.Errorf("changed %d times, want 4; listed %v", changed, s.List(time.Hour))
	}
}

func TestForget(t *testing.T) {
	s := &Set{}
	told := 0
	s.Forgotten.Listen(func(struct{}) { told++ })
	ha := netip.MustParseAddr("198.51.100.7")
	left := s.Joined(tcp("198.51.100.7"))
	s.Forget()
	if s.Known(ha, time.Hour) || told != 1 {
		t.Fatalf("known %v after it was forgotten, told %d times", s.Known(ha, time.Hour), told)
	}
	left() // the old connection's end brings no grace back
	if s.Known(ha, time.Hour) {
		t.Error("a forgotten connection's end made the address known again")
	}
}

func TestOldAddressesAreDropped(t *testing.T) {
	now := time.Now()
	s := &Set{now: func() time.Time { return now }}
	s.Joined(tcp("198.51.100.7"))()
	now = now.Add(kept + time.Second)
	s.Joined(tcp("198.51.100.8"))
	if len(s.peers) != 1 {
		t.Errorf("%d addresses kept, want 1", len(s.peers))
	}
}
