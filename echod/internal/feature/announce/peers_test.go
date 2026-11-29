package announce

import (
	"net"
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

// Two answers to one name that share an address are one device answering twice; two that share none
// are two devices calling themselves that, and the one kept says so (#786).
func TestTwoDevicesAnsweringToOneName(t *testing.T) {
	reset()
	t.Cleanup(reset)
	now := time.Now()
	keep([]Peer{
		{Name: "Den", Address: "192.0.2.5", Addresses: []string{"192.0.2.5", "2001:db8::5"}, NoWord: true},
		{Name: "den", Address: "2001:db8::5", Addresses: []string{"2001:db8::5"}, NoWord: true},
		{Name: "Kitchen", Address: "192.0.2.6", Addresses: []string{"192.0.2.6"}},
	}, now)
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

// A name heard at an address it shares nothing with since the last look has moved, and says where it
// was for movedFor; heard again where it is, it still says so until then.
func TestADeviceThatMoved(t *testing.T) {
	reset()
	t.Cleanup(reset)
	now := time.Now()
	keep([]Peer{{Name: "Den", Address: "192.0.2.5", Addresses: []string{"192.0.2.5"}}}, now)
	keep([]Peer{{Name: "Den", Address: "192.0.2.5", Addresses: []string{"192.0.2.5", "2001:db8::5"}}}, now)
	if got := Peers(); got[0].Was != "" {
		t.Fatalf("moved by gaining an address: %+v", got[0])
	}
	keep([]Peer{{Name: "Den", Address: "192.0.2.66", Addresses: []string{"192.0.2.66"}}}, now)
	keep([]Peer{{Name: "Den", Address: "192.0.2.66", Addresses: []string{"192.0.2.66"}}}, now)
	if got := Peers(); got[0].Was != "192.0.2.5" {
		t.Fatalf("not said to have moved: %+v", got[0])
	}
	peers.Lock()
	k := peers.by["den"]
	k.moved = time.Now().Add(-movedFor)
	peers.by["den"] = k
	peers.Unlock()
	if got := Peers(); got[0].Was != "" {
		t.Fatalf("still said after movedFor: %+v", got[0])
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
