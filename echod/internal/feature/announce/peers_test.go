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
