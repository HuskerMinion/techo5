package nl80211

import (
	"bytes"
	"errors"
	"syscall"
	"testing"
)

// kernel answers as cfg80211 would for one radio: the family, the interface, the scan results and
// the station. What is nil or an error stands for a kernel or a driver that has no answer.
type kernel struct {
	family   uint16
	ifindex  uint32
	notOurs  error // GET_INTERFACE's refusal
	scan     [][]byte
	scanErr  error
	stations map[string][]byte // by address
	staErr   error
	asked    []uint8
}

func (k *kernel) ask(family uint16, flags uint16, cmd uint8, payload []byte) ([][]byte, error) {
	k.asked = append(k.asked, cmd)
	if family == genlCtrl {
		if k.family == 0 {
			return nil, syscall.ENOENT
		}
		if name, _ := find(payload, ctrlAttrName); string(name) != "nl80211\x00" {
			return nil, syscall.ENOENT
		}
		return [][]byte{putAttr(nil, ctrlAttrID, order.AppendUint16(nil, k.family))}, nil
	}
	if family != k.family {
		return nil, syscall.ENOENT
	}
	if dev, ok := find(payload, attrIfindex); !ok || order.Uint32(dev) != k.ifindex {
		return nil, syscall.ENODEV
	}
	switch cmd {
	case cmdGetInterface:
		if k.notOurs != nil {
			return nil, k.notOurs
		}
		return [][]byte{putAttr(nil, attrIfindex, order.AppendUint32(nil, k.ifindex))}, nil
	case cmdGetScan:
		if flags&nlmDump != nlmDump {
			return nil, syscall.EOPNOTSUPP
		}
		return k.scan, k.scanErr
	case cmdGetStation:
		if flags&nlmDump == nlmDump {
			// MediaTek's own driver on the 2nd gen Show 5 lists no stations: only the one asked for.
			return nil, syscall.EOPNOTSUPP
		}
		if k.staErr != nil {
			return nil, k.staErr
		}
		addr, _ := find(payload, attrMAC)
		if sta, ok := k.stations[string(addr)]; ok {
			return [][]byte{sta}, nil
		}
		return nil, syscall.ENOENT
	}
	return nil, syscall.EOPNOTSUPP
}

// bss is one scan result: an address, and the status the one in use carries (-1 for none).
func bss(addr []byte, status int) []byte {
	in := putAttr(nil, bssBSSID, addr)
	in = putAttr(in, 2, order.AppendUint32(nil, 2462)) // NL80211_BSS_FREQUENCY, to be passed over
	if status >= 0 {
		in = putAttr(in, bssStatus, order.AppendUint32(nil, uint32(status)))
	}
	return putAttr(putAttr(nil, attrIfindex, order.AppendUint32(nil, 3)), attrBSS, in)
}

// station is a station's answer with a signal of dbm, or with none.
func station(addr []byte, dbm int, has bool) []byte {
	in := putAttr(nil, 8, order.AppendUint32(nil, 1)) // NL80211_STA_INFO_TX_BITRATE's place, passed over
	if has {
		in = putAttr(in, staInfoSignal, []byte{byte(int8(dbm))})
	}
	return putAttr(putAttr(nil, attrMAC, addr), attrStaInfo, in)
}

var (
	home  = []byte{0x20, 0x23, 0x51, 0xfd, 0x14, 0x4e}
	other = []byte{0xcc, 0x19, 0xa8, 0x74, 0x57, 0xe1}
)

func joined(dbm int) *kernel {
	return &kernel{family: 28, ifindex: 3,
		scan:     [][]byte{bss(other, -1), bss(home, bssAssociated)},
		stations: map[string][]byte{string(home): station(home, dbm, true)}}
}

// The signal is the joined network's station's, a signed byte: found through the scan results, as
// iw's link finds it, and never by listing the stations, which one of the boards' drivers cannot.
func TestTheSignalIsTheJoinedNetworksStation(t *testing.T) {
	k := joined(-50)
	got, err := signal(k, 3)
	if err != nil || got != -50 {
		t.Fatalf("signal = %d, %v; want -50", got, err)
	}
	if want := []uint8{ctrlGetFamily, cmdGetInterface, cmdGetScan, cmdGetStation}; !bytes.Equal(k.asked, want) {
		t.Errorf("asked %v, want %v", k.asked, want)
	}
}

// A kernel without nl80211, and an interface cfg80211 does not run, are told apart from a radio that is
// merely not joined: only the first two may be read some older way.
func TestWhatCfg80211DoesNotRunIsNotWireless(t *testing.T) {
	for name, k := range map[string]*kernel{
		"no nl80211 family":      {ifindex: 3},
		"not a cfg80211 device":  {family: 28, ifindex: 3, notOurs: syscall.ENODEV},
		"no such interface":      {family: 28, ifindex: 9},
		"scan results not given": {family: 28, ifindex: 3, scanErr: syscall.EOPNOTSUPP},
	} {
		if _, err := signal(k, 3); !errors.Is(err, ErrNotWireless) {
			t.Errorf("%s: err = %v, want ErrNotWireless", name, err)
		}
	}
}

func TestARadioJoinedToNothingHasNoSignal(t *testing.T) {
	for name, k := range map[string]*kernel{
		"no results":          {family: 28, ifindex: 3},
		"none associated":     {family: 28, ifindex: 3, scan: [][]byte{bss(other, -1), bss(home, 0)}},
		"gone since the scan": {family: 28, ifindex: 3, scan: [][]byte{bss(home, bssAssociated)}},
	} {
		if _, err := signal(k, 3); !errors.Is(err, ErrNotJoined) {
			t.Errorf("%s: err = %v, want ErrNotJoined", name, err)
		}
	}
}

// A driver that knows the station and not its signal, or cannot be asked for a station, says so: that
// is the one case a caller may read the signal elsewhere for.
func TestADriverWithoutTheSignalSaysSo(t *testing.T) {
	k := joined(0)
	k.stations[string(home)] = station(home, 0, false)
	if _, err := signal(k, 3); !errors.Is(err, ErrNoSignal) {
		t.Errorf("no signal attribute: err = %v, want ErrNoSignal", err)
	}
	k = joined(-40)
	k.staErr = syscall.EOPNOTSUPP
	if _, err := signal(k, 3); !errors.Is(err, ErrNoSignal) {
		t.Errorf("no station command: err = %v, want ErrNoSignal", err)
	}
}

// An ad-hoc network's cell counts as joined too.
func TestAnAdHocCellIsJoined(t *testing.T) {
	k := joined(-61)
	k.scan = [][]byte{bss(home, bssIBSSJoined)}
	if got, err := signal(k, 3); err != nil || got != -61 {
		t.Errorf("signal = %d, %v; want -61", got, err)
	}
}

// Attributes are read as far as they are whole, and a nested one's flags are not part of its type.
func TestAttributesAreReadAsFarAsTheyAreWhole(t *testing.T) {
	b := putAttr(nil, 1, []byte{1, 2, 3})
	b = putAttr(b, 2|0x8000, []byte{9})
	whole := len(b)
	b = append(b, 12, 0, 3, 0, 1) // claims 12 bytes, has 5
	got := attrs(b)
	if len(got) != 2 || got[0].kind != 1 || !bytes.Equal(got[0].data, []byte{1, 2, 3}) || got[1].kind != 2 || !bytes.Equal(got[1].data, []byte{9}) {
		t.Errorf("attrs = %+v", got)
	}
	if whole%4 != 0 {
		t.Errorf("attributes end at %d, not on a four-byte boundary", whole)
	}
	if got := attrs([]byte{3, 0, 1, 0}); len(got) != 0 {
		t.Errorf("an attribute shorter than its own header was read: %+v", got)
	}
}

// A request is the netlink header, the generic netlink one, and the attributes, its length first.
func TestARequestsLayout(t *testing.T) {
	p := putAttr(nil, attrIfindex, order.AppendUint32(nil, 3))
	b := request(28, nlmDump, 7, cmdGetScan, p)
	if int(order.Uint32(b)) != len(b) || len(b) != nlmsgHdrLen+genlHdrLen+len(p) {
		t.Fatalf("length field %d, message %d", order.Uint32(b), len(b))
	}
	if order.Uint16(b[4:]) != 28 || order.Uint16(b[6:]) != nlmRequest|nlmDump || order.Uint32(b[8:]) != 7 {
		t.Errorf("header = % x", b[:nlmsgHdrLen])
	}
	if b[nlmsgHdrLen] != cmdGetScan || b[nlmsgHdrLen+1] != 1 {
		t.Errorf("generic header = % x", b[nlmsgHdrLen:nlmsgHdrLen+genlHdrLen])
	}
}
