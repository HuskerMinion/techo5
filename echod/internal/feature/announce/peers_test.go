package announce

import (
	"net"
	"slices"
	"testing"
	"time"

	"github.com/libp2p/zeroconf/v2"
)

// An entry names one device and gives one address to send to. The name comes from the record this
// daemon wrote rather than the instance name, which the responder is free to decorate when two
// devices on a network want the same one.
func TestReadingAnEntry(t *testing.T) {
	e := &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{Instance: "laundry-room (2)"},
		Text:          []string{"name=Laundry Room"},
		AddrIPv4:      []net.IP{net.ParseIP("192.168.1.40")},
	}
	if got := nameOf(e); got != "Laundry Room" {
		t.Errorf("name %q, want the one in the record", got)
	}
	if got := addressOf(e); got != "192.168.1.40" {
		t.Errorf("address %q, want the v4 one", got)
	}
}

// A name with letters outside ASCII arrives escaped the way a zone file writes it, and is shown, called
// and matched as its owner typed it (#557).
func TestANameWithAnUmlaut(t *testing.T) {
	e := &zeroconf.ServiceEntry{Text: []string{`name=Echo Show 8 K\195\188che`}}
	if got := nameOf(e); got != "Echo Show 8 Küche" {
		t.Errorf("name %q, want Echo Show 8 Küche", got)
	}
	e = &zeroconf.ServiceEntry{ServiceRecord: zeroconf.ServiceRecord{Instance: `Echo\ Show\ K\195\188che`}}
	if got := nameOf(e); got != "Echo Show Küche" {
		t.Errorf("instance %q, want Echo Show Küche", got)
	}
}

// Without a record of ours it is still a device, under whatever the responder called it.
func TestAnEntryWithoutOurRecord(t *testing.T) {
	e := &zeroconf.ServiceEntry{ServiceRecord: zeroconf.ServiceRecord{Instance: "kitchen"}}
	if got := nameOf(e); got != "kitchen" {
		t.Errorf("name %q, want the instance", got)
	}
}

// A device with only a link-local address cannot be sent to, and saying so beats sending an
// announcement into the dark.
func TestAnAddressNobodyCanReach(t *testing.T) {
	e := &zeroconf.ServiceEntry{
		AddrIPv4: []net.IP{net.ParseIP("169.254.3.4")},
		AddrIPv6: []net.IP{net.ParseIP("fe80::1")},
	}
	if got := addressOf(e); got != "" {
		t.Errorf("address %q, want none of them", got)
	}
}

// IPv6 is used when that is all there is.
func TestIPv6WhenThereIsNothingElse(t *testing.T) {
	e := &zeroconf.ServiceEntry{AddrIPv6: []net.IP{net.ParseIP("2606:8e80::1")}}
	if got := addressOf(e); got != "2606:8e80::1" {
		t.Errorf("address %q, want the v6 one", got)
	}
}

// A device without microphones says so, and one that says nothing hears: every release before the
// Skylight said nothing, and each of those devices had microphones.
func TestWhetherADeviceHears(t *testing.T) {
	for _, c := range []struct {
		text []string
		want bool
	}{
		{[]string{"name=Kitchen"}, true},
		{[]string{"name=Kitchen", "hears=0"}, false},
		{[]string{"hears=1", "name=Kitchen"}, true},
		{nil, true},
	} {
		if got := hearsOf(&zeroconf.ServiceEntry{Text: c.text}); got != c.want {
			t.Errorf("%q: hears %v, want %v", c.text, got, c.want)
		}
	}
	if !(Peer{}).Hears() || (Peer{NoMicrophone: true}).Hears() {
		t.Error("Hears is not the record's word")
	}
}

// A device with no house word says so, and one that says nothing has one: every release before the
// handover said nothing (#786).
func TestWhetherADeviceHasAWord(t *testing.T) {
	for _, c := range []struct {
		text []string
		want bool
	}{
		{[]string{"name=Kitchen"}, true},
		{[]string{"name=Kitchen", "word=0"}, false},
		{[]string{"word=1", "name=Kitchen"}, true},
		{nil, true},
	} {
		if got := wordOf(&zeroconf.ServiceEntry{Text: c.text}); got != c.want {
			t.Errorf("%q: has a word %v, want %v", c.text, got, c.want)
		}
	}
}

// A device handed the word stops being one with none at once, not at the next look.
func TestHasWordNow(t *testing.T) {
	peers.Lock()
	was := peers.by
	peers.by = map[string]known{"den": {Peer: Peer{Name: "Den", NoWord: true}, at: time.Now()}}
	peers.Unlock()
	t.Cleanup(func() {
		peers.Lock()
		peers.by = was
		peers.Unlock()
	})
	HasWordNow("DEN")
	HasWordNow("Attic") // not heard: nothing to note
	if p := Peers(); len(p) != 1 || p[0].NoWord {
		t.Fatalf("peers %+v, want Den with a word", p)
	}
}

// The record says "word=0" only while the device is open to join a house, never just for having no
// word (#786).
func TestWordZeroOnlyWhileJoining(t *testing.T) {
	got := recordText("Den", true, false)
	if len(got) != 1 || got[0] != "name=Den" {
		t.Fatalf("not joining: %q", got)
	}
	got = recordText("Den", false, true)
	if len(got) != 3 || got[1] != "hears=0" || got[2] != "word=0" {
		t.Fatalf("joining: %q", got)
	}
	if OpenToJoin() {
		t.Fatal("open to join with nothing having opened it")
	}
}

// The same record twice is one device, its IPv4 and IPv6 addresses together; another record answering
// to the name is another device calling itself that, and the one kept says so (#786).
func TestTwoDevicesAnsweringToOneName(t *testing.T) {
	reset()
	t.Cleanup(reset)
	now := time.Now()
	den := Peer{Name: "Den", Address: "192.0.2.5", Addresses: []string{"192.0.2.5", "2001:db8::5"}, NoWord: true}
	keep([]Peer{den, den, {Name: "Kitchen", Address: "192.0.2.6", Addresses: []string{"192.0.2.6"}}}, now)
	got := Peers()
	if len(got) != 2 || len(got[0].Others) != 0 || !got[0].Seen.Equal(now) || len(got[0].Addresses) != 2 {
		t.Fatalf("one device answering twice: %+v", got)
	}
	keep([]Peer{
		{Name: "Den", Address: "192.0.2.5", Addresses: []string{"192.0.2.5"}, NoWord: true},
		{Name: "Den", Address: "192.0.2.66", Addresses: []string{"192.0.2.66"}, NoWord: true},
		{Name: "Den", Address: "192.0.2.66", Addresses: []string{"192.0.2.66"}, NoWord: true},
	}, now.Add(time.Second))
	got = Peers()
	if got[0].Address != "192.0.2.5" || len(got[0].Others) != 1 || got[0].Others[0] != "192.0.2.66" {
		t.Fatalf("two devices on one name: %+v", got[0])
	}
	// The next look hearing only one says nothing of the other.
	keep([]Peer{{Name: "Den", Address: "192.0.2.5", Addresses: []string{"192.0.2.5"}}}, now.Add(2*time.Second))
	if got = Peers(); len(got[0].Others) != 0 {
		t.Fatalf("still two after one look heard one: %+v", got[0])
	}
}

// A record that lists the real device's address beside its own, heard first, does not pass for it: the
// real record answering too is another device on the name, and the address it is reached at changing
// is a move, though the old one is still listed.
func TestARecordListingAnotherDevicesAddress(t *testing.T) {
	reset()
	t.Cleanup(reset)
	now := time.Now()
	real := Peer{Name: "Den", Address: "192.0.2.5", Addresses: []string{"192.0.2.5"}, NoWord: true}
	keep([]Peer{real}, now)
	rogue := Peer{Name: "Den", Address: "192.0.2.66", Addresses: []string{"192.0.2.66", "192.0.2.5"}, NoWord: true}
	keep([]Peer{rogue, real}, now.Add(time.Second))
	got := Peers()[0]
	if got.Address != "192.0.2.66" || len(got.Others) != 1 || got.Others[0] != "192.0.2.5" || got.Was != "192.0.2.5" {
		t.Fatalf("a record posing with the real address: %+v", got)
	}
}

// Others is sorted, whatever order the answers came in, and capped, as an entry's addresses and the
// answers of one look are.
func TestOthersSortedAndCapped(t *testing.T) {
	reset()
	t.Cleanup(reset)
	heard := []Peer{{Name: "Den", Address: "192.0.2.5", Addresses: []string{"192.0.2.5"}}}
	for _, a := range []string{"192.0.2.9", "192.0.2.7", "192.0.2.8", "192.0.2.10", "192.0.2.11", "192.0.2.12"} {
		heard = append(heard, Peer{Name: "Den", Address: a, Addresses: []string{a}})
	}
	keep(heard, time.Now())
	got := Peers()[0].Others
	if len(got) != mostOthers || !slices.IsSorted(got) {
		t.Fatalf("others %q", got)
	}
	e := &zeroconf.ServiceEntry{}
	for i := range 20 {
		e.AddrIPv4 = append(e.AddrIPv4, net.IPv4(192, 0, 2, byte(i+1)))
	}
	if got := addressesOf(e); len(got) != mostAddresses {
		t.Fatalf("%d addresses kept", len(got))
	}
}

// Every routable address of an entry is kept, IPv4 first; the one used is the first.
func TestEveryAddress(t *testing.T) {
	e := &zeroconf.ServiceEntry{
		AddrIPv4: []net.IP{net.ParseIP("169.254.3.4"), net.ParseIP("192.0.2.7")},
		AddrIPv6: []net.IP{net.ParseIP("fe80::1"), net.ParseIP("2001:db8::7")},
	}
	if got := addressesOf(e); len(got) != 2 || got[0] != "192.0.2.7" || got[1] != "2001:db8::7" || addressOf(e) != "192.0.2.7" {
		t.Fatalf("addresses %q", got)
	}
}

// A look asked for is asked for once however many ask, and not again within lookAtMost.
func TestLookNowAtMostSoOften(t *testing.T) {
	looked.Lock()
	looked.at = time.Time{}
	looked.Unlock()
	select {
	case <-lookSoon:
	default:
	}
	LookNow()
	LookNow()
	if len(lookSoon) != 1 {
		t.Fatalf("%d looks asked for", len(lookSoon))
	}
	<-lookSoon
	LookNow()
	if len(lookSoon) != 0 {
		t.Fatal("asked again within lookAtMost")
	}
	looked.Lock()
	looked.at = time.Now().Add(-lookAtMost)
	looked.Unlock()
	LookNow()
	if len(lookSoon) != 1 {
		t.Fatal("not asked once lookAtMost had passed")
	}
	<-lookSoon
}

// A device that turned an offer away as not open to join stops being one to add at once.
func TestNotJoining(t *testing.T) {
	reset()
	t.Cleanup(reset)
	keep([]Peer{{Name: "Den", Address: "192.0.2.5", Addresses: []string{"192.0.2.5"}, NoWord: true}}, time.Now())
	NotJoining("den")
	if p := Peers(); len(p) != 1 || p[0].NoWord {
		t.Fatalf("peers %+v", p)
	}
}

// A record giving the real device's address first and its own beside it, heard before the real one, is
// still two devices: the real record lacks an address the first gives.
func TestARecordListingTheRealAddressFirst(t *testing.T) {
	reset()
	t.Cleanup(reset)
	rogue := Peer{Name: "Kitchen", Address: "192.0.2.6", Addresses: []string{"192.0.2.6", "192.0.2.66"}}
	real := Peer{Name: "Kitchen", Address: "192.0.2.6", Addresses: []string{"192.0.2.6"}}
	keep([]Peer{rogue, real}, time.Now())
	if got := Peers()[0]; len(got.Others) != 1 || got.Others[0] != "192.0.2.66" {
		t.Fatalf("a record posing with the real address first: %+v", got)
	}
}

// A move is the address changing to another of the same kind: a device heard over IPv6 before its IPv4
// address came, then over IPv4, has not moved.
func TestAMoveIsWithinOneKindOfAddress(t *testing.T) {
	reset()
	t.Cleanup(reset)
	now := time.Now()
	keep([]Peer{{Name: "Den", Address: "2001:db8::5", Addresses: []string{"2001:db8::5"}}}, now)
	keep([]Peer{{Name: "Den", Address: "192.0.2.5", Addresses: []string{"192.0.2.5", "2001:db8::5"}}}, now)
	if got := Peers()[0]; got.Was != "" {
		t.Fatalf("IPv6 to IPv4 said as a move: %+v", got)
	}
	keep([]Peer{{Name: "Den", Address: "192.0.2.66", Addresses: []string{"192.0.2.66"}}}, now)
	if got := Peers()[0]; got.Was != "192.0.2.5" {
		t.Fatalf("IPv4 to IPv4 not said as a move: %+v", got)
	}
}

// A bridge that says "calls=0" takes part in Nearest device (AllPeers) and is in no list a call, an
// announcement or a share is sent to (Peers); one that says nothing takes calls, as every release did.
func TestABridgeTakesNoCalls(t *testing.T) {
	for _, c := range []struct {
		text []string
		want bool
	}{
		{[]string{"name=Portal"}, true},
		{[]string{"name=Portal", "calls=0"}, false},
		{[]string{"calls=1", "name=Portal"}, true},
		{nil, true},
	} {
		if got := callsOf(&zeroconf.ServiceEntry{Text: c.text}); got != c.want {
			t.Errorf("%q: calls %v, want %v", c.text, got, c.want)
		}
	}
	reset()
	t.Cleanup(reset)
	heard("Kitchen", 0)
	peers.Lock()
	peers.by["Portal"] = known{Peer: Peer{Name: "Portal", Address: "192.168.1.8", Port: 9000, NoCalls: true}, at: time.Now()}
	peers.Unlock()
	names := func(ps []Peer) (out []string) {
		for _, p := range ps {
			out = append(out, p.Name)
		}
		return out
	}
	if got := names(AllPeers()); !slices.Equal(got, []string{"Kitchen", "Portal"}) {
		t.Errorf("AllPeers = %v, want the bridge too", got)
	}
	if got := names(Peers()); !slices.Equal(got, []string{"Kitchen"}) {
		t.Errorf("Peers = %v, want the bridge left out", got)
	}
}
