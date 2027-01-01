// Package nl80211 asks the kernel's cfg80211 about a wireless interface, over generic netlink: the
// interface the kernel has for it since the wireless extensions (the ioctls, and /proc/net/wireless)
// were frozen. Reading the proc file of a cfg80211 radio still works, but a current kernel answers the
// first read with "uses wireless extensions which will stop working for Wi-Fi 7 hardware; use
// nl80211" in its log, in the reader's name, and gives a Wi-Fi 7 radio nothing at all.
//
// Only what the daemon reads is here: the signal of the access point the radio is joined to, found
// the way iw's "link" finds it, which every cfg80211 driver on these boards answers (the mainline
// mt76 and mwifiex, and MediaTek's own driver on the 2nd gen Show 5, which lists no stations but
// answers for the one it is joined to): the scan results name the network it is associated with, and
// the station of that address carries the signal.
package nl80211

import (
	"encoding/binary"
	"errors"
)

// ErrNotWireless is an interface cfg80211 does not know: a kernel without nl80211, or a radio whose
// driver is its own (the vendor kernels' older ones, which have only the wireless extensions).
var ErrNotWireless = errors.New("nl80211: not a cfg80211 interface")

// ErrNotJoined is a radio that is associated with no network, so there is no signal to tell.
var ErrNotJoined = errors.New("nl80211: not joined to a network")

// ErrNoSignal is a driver that knows the access point and says nothing of how well it hears it.
var ErrNoSignal = errors.New("nl80211: the driver gives no signal")

// What of linux/nl80211.h and linux/genetlink.h is used.
const (
	genlCtrl        = 0x10 // GENL_ID_CTRL
	ctrlGetFamily   = 3    // CTRL_CMD_GETFAMILY
	ctrlAttrID      = 1    // CTRL_ATTR_FAMILY_ID
	ctrlAttrName    = 2    // CTRL_ATTR_FAMILY_NAME
	cmdGetInterface = 5    // NL80211_CMD_GET_INTERFACE
	cmdGetStation   = 17   // NL80211_CMD_GET_STATION
	cmdGetScan      = 32   // NL80211_CMD_GET_SCAN
	attrIfindex     = 3    // NL80211_ATTR_IFINDEX
	attrMAC         = 6    // NL80211_ATTR_MAC
	attrStaInfo     = 21   // NL80211_ATTR_STA_INFO
	attrBSS         = 47   // NL80211_ATTR_BSS
	bssBSSID        = 1    // NL80211_BSS_BSSID
	bssStatus       = 9    // NL80211_BSS_STATUS
	bssAssociated   = 1    // NL80211_BSS_STATUS_ASSOCIATED
	bssIBSSJoined   = 2    // NL80211_BSS_STATUS_IBSS_JOINED
	staInfoSignal   = 7    // NL80211_STA_INFO_SIGNAL

	nlmsgError = 2 // NLMSG_ERROR
	nlmsgDone  = 3 // NLMSG_DONE
	nlmRequest = 1 // NLM_F_REQUEST
	nlmAck     = 4 // NLM_F_ACK
	nlmDump    = 0x300

	nlmsgHdrLen = 16
	genlHdrLen  = 4
	attrHdrLen  = 4
)

// order is the machine's: netlink is not a wire protocol.
var order = binary.NativeEndian

// attr is one netlink attribute: its type without the nested and byte-order flags, and its payload.
type attr struct {
	kind uint16
	data []byte
}

// attrs reads the attributes packed in b. One that claims more than is left ends the reading, with
// what came before it.
func attrs(b []byte) []attr {
	var out []attr
	for len(b) >= attrHdrLen {
		n := int(order.Uint16(b))
		if n < attrHdrLen || n > len(b) {
			break
		}
		out = append(out, attr{kind: order.Uint16(b[2:]) &^ 0xc000, data: b[attrHdrLen:n]})
		b = b[min(align(n), len(b)):]
	}
	return out
}

func align(n int) int { return (n + 3) &^ 3 }

// find is the first attribute of kind in b.
func find(b []byte, kind uint16) ([]byte, bool) {
	for _, a := range attrs(b) {
		if a.kind == kind {
			return a.data, true
		}
	}
	return nil, false
}

// putAttr appends one attribute, padded to the next four bytes.
func putAttr(b []byte, kind uint16, data []byte) []byte {
	b = order.AppendUint16(b, uint16(attrHdrLen+len(data)))
	b = order.AppendUint16(b, kind)
	b = append(b, data...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// request is one generic netlink message: its header, the family's command, and the attributes.
func request(family uint16, flags uint16, seq uint32, cmd uint8, payload []byte) []byte {
	b := make([]byte, 0, nlmsgHdrLen+genlHdrLen+len(payload))
	b = order.AppendUint32(b, uint32(nlmsgHdrLen+genlHdrLen+len(payload)))
	b = order.AppendUint16(b, family)
	b = order.AppendUint16(b, nlmRequest|flags)
	b = order.AppendUint32(b, seq)
	b = order.AppendUint32(b, 0) // the kernel fills in who asked
	b = append(b, cmd, 1, 0, 0)  // genlmsghdr: command, version, reserved
	return append(b, payload...)
}

// associated is the address of the network a scan result says the radio is joined to, from the
// result's attributes: its NL80211_ATTR_BSS names the address and, for the one in use, a status.
func associated(msg []byte) ([]byte, bool) {
	bss, ok := find(msg, attrBSS)
	if !ok {
		return nil, false
	}
	status, ok := find(bss, bssStatus)
	if !ok || len(status) < 4 {
		return nil, false
	}
	if s := order.Uint32(status); s != bssAssociated && s != bssIBSSJoined {
		return nil, false
	}
	addr, ok := find(bss, bssBSSID)
	if !ok || len(addr) != 6 {
		return nil, false
	}
	return addr, true
}

// stationSignal is the signal a station's attributes carry, in dBm: a signed byte.
func stationSignal(msg []byte) (int, bool) {
	info, ok := find(msg, attrStaInfo)
	if !ok {
		return 0, false
	}
	sig, ok := find(info, staInfoSignal)
	if !ok || len(sig) < 1 {
		return 0, false
	}
	return int(int8(sig[0])), true
}

// asker sends one request and gives back the payloads of the answers, each after its generic netlink
// header: the socket, or a test's stand-in.
type asker interface {
	ask(family uint16, flags uint16, cmd uint8, payload []byte) ([][]byte, error)
}

// signal is Signal over a: the family, the interface, the network it is joined to, its station.
func signal(a asker, ifindex int) (int, error) {
	name := append([]byte("nl80211"), 0)
	got, err := a.ask(genlCtrl, 0, ctrlGetFamily, putAttr(nil, ctrlAttrName, name))
	if err != nil || len(got) == 0 {
		return 0, notWireless(err)
	}
	id, ok := find(got[0], ctrlAttrID)
	if !ok || len(id) < 2 {
		return 0, ErrNotWireless
	}
	family := order.Uint16(id)

	dev := putAttr(nil, attrIfindex, order.AppendUint32(nil, uint32(ifindex)))
	if _, err := a.ask(family, 0, cmdGetInterface, dev); err != nil {
		return 0, notWireless(err)
	}
	found, err := a.ask(family, nlmDump, cmdGetScan, dev)
	if err != nil {
		return 0, notWireless(err)
	}
	var bssid []byte
	for _, m := range found {
		if addr, ok := associated(m); ok {
			bssid = addr
			break
		}
	}
	if bssid == nil {
		return 0, ErrNotJoined
	}
	sta, err := a.ask(family, 0, cmdGetStation, putAttr(dev, attrMAC, bssid))
	if err != nil {
		if unsupported(err) {
			return 0, ErrNoSignal
		}
		// The network went between the two questions.
		return 0, ErrNotJoined
	}
	for _, m := range sta {
		if dbm, ok := stationSignal(m); ok {
			return dbm, nil
		}
	}
	return 0, ErrNoSignal
}
