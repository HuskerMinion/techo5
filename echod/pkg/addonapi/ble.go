package addonapi

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Bluetooth LE devices (ble1): an add-on granted ble.connect is told when the device's radio sees a
// Bluetooth LE device whose advertised name is one its addon.json lists in "ble", and may hold one GATT
// connection to such a device: write to its characteristics and hear their notifications. It never sees
// any other device, never scans or pairs, and never reaches Bluetooth itself: the daemon owns the radio
// (the Bluetooth proxy, pairing, speakers) and does the connecting.
//
// Connecting takes seconds and the radio's scan pauses meanwhile, so ble.connect only starts it: the
// outcome comes as a ble.state event. A device the add-on holds is refused to Home Assistant's active
// connections, and one Home Assistant holds is refused to the add-on.

// LevelBLE1 is the catalog requires level for Bluetooth LE devices (ble.connect).
const LevelBLE1 = "ble1"

// CapBLEConnect ("ble1") lets an add-on hear of the Bluetooth LE devices its "ble" names and connect to
// one of them. Its consent line names them, in bold.
const CapBLEConnect = "ble.connect"

// Bluetooth LE ops and events, with the ble.connect capability.
const (
	OpBLEConnect    = "ble.connect"
	OpBLEDisconnect = "ble.disconnect"
	OpBLEWrite      = "ble.write"
	OpBLESubscribe  = "ble.subscribe"
	EventBLESeen    = "ble.seen"
	EventBLEState   = "ble.state"
	EventBLEValue   = "ble.value"
)

// Limits of Bluetooth LE devices.
const (
	// MaxBLENames is how many device names an add-on may list, and MaxBLEName how long one may be: an
	// advertisement holds at most 29 bytes of name.
	MaxBLENames = 8
	MaxBLEName  = 29
	// MaxBLEWrite is the most bytes one ble.write sends, and MaxBLESubscriptions how many
	// characteristics one connection may hear.
	MaxBLEWrite         = 512
	MaxBLESubscriptions = 8
	// BLESeenEvery is how often ble.seen is sent for one device at most, however often it advertises,
	// and BLESeenFor how long after it was last seen a ble.connect may name it.
	BLESeenEvery = 2 * time.Second
	BLESeenFor   = 2 * time.Minute
	// MaxBLESeen is how many devices the daemon keeps for an add-on to connect to, the one seen longest
	// ago dropped for a new one. BLENewBurst addresses not kept yet are told of at once, then one every
	// BLENewEvery; one past that is not told of or kept, until it is heard again. A device that keeps
	// changing its address takes no more than that.
	MaxBLESeen  = 64
	BLENewBurst = 8
	BLENewEvery = time.Second
	// BLEWriteBurst writes at once, then one every BLEWriteEvery; BLEConnectBurst connects at once, then
	// one every BLEConnectEvery.
	BLEWriteBurst   = 20
	BLEWriteEvery   = 50 * time.Millisecond
	BLEConnectBurst = 3
	BLEConnectEvery = 5 * time.Second
	// BLEValuesPerSecond is the most ble.value events one connection sends a second; past it the rest of
	// that second's notifications are dropped.
	BLEValuesPerSecond = 50
)

// BLEState.Why values: why a connection ended or did not come about.
const (
	BLEWhyFailed  = "failed"  // the device did not answer, or refused
	BLEWhyLost    = "lost"    // the link dropped
	BLEWhyAddon   = "addon"   // the add-on asked (ble.disconnect)
	BLEWhyTaken   = "taken"   // Home Assistant or another add-on holds the device
	BLEWhyStopped = "stopped" // the radio was turned off, or the add-on's grant changed
)

// BLESeen is the data of a ble.seen event: a device whose advertised name the add-on lists, by its
// address (random says it is a random one), its name as advertised, and how strong it was heard.
type BLESeen struct {
	Address string `json:"address"`
	Random  bool   `json:"random,omitempty"`
	Name    string `json:"name"`
	RSSI    int    `json:"rssi"`
}

// BLEConnect is the arguments to ble.connect: a device's address as ble.seen gave it.
type BLEConnect struct {
	Address string `json:"address"`
}

// BLECharacteristic names a characteristic by its service's UUID and its own, each 16-bit ("1a10") or
// 128-bit ("0000180f-0000-1000-8000-00805f9b34fb"), any case.
type BLECharacteristic struct {
	Service        string `json:"service"`
	Characteristic string `json:"characteristic"`
}

// BLEWrite is the arguments to ble.write: what to write (base64 in the message), and to which
// characteristic. Response asks for a write with response; without it the write is a command.
type BLEWrite struct {
	BLECharacteristic
	Data     []byte `json:"data"`
	Response bool   `json:"response,omitempty"`
}

// BLEState is the data of a ble.state event: the add-on's connection came up (Connected, with the
// device's address and the services it offers), or ended or did not come about, and why (BLEWhy*).
type BLEState struct {
	Address   string   `json:"address"`
	Connected bool     `json:"connected"`
	Services  []string `json:"services,omitempty"`
	Why       string   `json:"why,omitempty"`
}

// BLEValue is the data of a ble.value event: a notification from a characteristic the add-on
// subscribed to, as the device sent it.
type BLEValue struct {
	BLECharacteristic
	Data []byte `json:"data"`
}

// ValidBLENames checks a manifest's or a catalog entry's "ble": at most MaxBLENames names, each once,
// of 1 to MaxBLEName bytes, printable and without spaces at either end.
func ValidBLENames(names []string) error {
	if len(names) > MaxBLENames {
		return fmt.Errorf("it lists %d Bluetooth devices, more than %d", len(names), MaxBLENames)
	}
	for i, n := range names {
		if n == "" || len(n) > MaxBLEName || !utf8.ValidString(n) || strings.TrimSpace(n) != n {
			return fmt.Errorf("the Bluetooth device name %q is empty, longer than %d bytes, or has spaces at an end", n, MaxBLEName)
		}
		for _, r := range n {
			if !unicode.IsPrint(r) {
				return fmt.Errorf("the Bluetooth device name %q has a character that is not printable", n)
			}
		}
		for _, m := range names[:i] {
			if m == n {
				return fmt.Errorf("the Bluetooth device name %q is listed twice", n)
			}
		}
	}
	return nil
}

var (
	uuid16  = regexp.MustCompile(`^[0-9a-fA-F]{4}$`)
	uuid128 = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// BLEUUID is a UUID as a characteristic or service is named, in its 128-bit lower-case form; ok is
// false for anything that is not a 16-bit or 128-bit UUID.
func BLEUUID(u string) (string, bool) {
	switch {
	case uuid16.MatchString(u):
		return "0000" + strings.ToLower(u) + "-0000-1000-8000-00805f9b34fb", true
	case uuid128.MatchString(u):
		return strings.ToLower(u), true
	}
	return "", false
}

// BLEConnect starts a connection to a device ble.seen named, with the ble.connect capability (ble1).
// It answers at once; the connection's outcome comes as a ble.state event. busy while the add-on
// already holds or is making one.
func (c *Client) BLEConnect(ctx context.Context, address string) error {
	return c.Call(ctx, OpBLEConnect, BLEConnect{Address: address}, nil)
}

// BLEDisconnect ends the add-on's connection, with the ble.connect capability (ble1). It answers ok when
// there is none.
func (c *Client) BLEDisconnect(ctx context.Context) error {
	return c.Call(ctx, OpBLEDisconnect, None{}, nil)
}

// BLEWrite writes data to a characteristic of the connected device, with the ble.connect capability
// (ble1). response asks for a write the device acknowledges.
func (c *Client) BLEWrite(ctx context.Context, service, characteristic string, data []byte, response bool) error {
	return c.Call(ctx, OpBLEWrite, BLEWrite{BLECharacteristic: BLECharacteristic{Service: service, Characteristic: characteristic},
		Data: data, Response: response}, nil)
}

// BLESubscribe turns on the notifications of a characteristic of the connected device, with the
// ble.connect capability (ble1); they come as ble.value events.
func (c *Client) BLESubscribe(ctx context.Context, service, characteristic string) error {
	return c.Call(ctx, OpBLESubscribe, BLECharacteristic{Service: service, Characteristic: characteristic}, nil)
}
