package serve

import (
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Bluetooth LE devices (ble1, addonapi/ble.go): which devices an add-on hears of and may connect to, and
// the limits. The radio, the connection and its characteristics are the device's (BLE). A device that
// never registers one answers every ble.* op unavailable.
//
// An add-on may connect only to a device it was told of (ble.seen, which names only what its "ble"
// lists) within addonapi.BLESeenFor: what it was told is kept here, by add-on, so no address it guessed
// or learned elsewhere is ever connected to.

// BLE is the device's side of Bluetooth LE devices. Its methods are called outside the server's lock.
type BLE interface {
	// BLEConnect starts a connection for the add-on to the device at address, the one ble.seen named
	// (random as it said). It returns once it has started, or why it cannot; how it went is told with
	// Server.BLEChanged. One connection an add-on: the server asks for no second one.
	BLEConnect(id, address string, random bool) error
	// BLEDisconnect ends the add-on's connection, or the one it is making, if any, telling no one.
	BLEDisconnect(id string)
	// BLEWrite writes data to a characteristic of the add-on's device (with a response when asked).
	BLEWrite(id string, ch addonapi.BLECharacteristic, data []byte, response bool) error
	// BLESubscribe turns a characteristic's notifications on; each comes with Server.BLEValue.
	BLESubscribe(id string, ch addonapi.BLECharacteristic) error
}

var errNoBLE = addonapi.Errorf(addonapi.CodeUnavailable, "this device has no Bluetooth for add-ons")

// bleState is an add-on's side of Bluetooth LE devices, under s.mu.
type bleState struct {
	// asks is held while the device is asked to make or end the add-on's connection, before Server.mu and
	// never under it: an end asked for as a connection is being asked for comes after it, and before the next.
	asks     sync.Mutex
	seen     map[string]bleSeen // by address: the devices it was told of, and when
	linked   string             // the address it is connected to or connecting to, "" for none
	subs     int                // characteristics subscribed on this connection
	second   time.Time          // the second values are counted in
	values   int                // ble.value events sent in it
	connects bucket             // ble.connect
	writes   bucket             // ble.write
	fresh    bucket             // addresses not in seen yet, told of with ble.seen
}

type bleSeen struct {
	at     time.Time // when it was last seen
	told   time.Time // when the add-on was last told
	random bool
}

func newBLEState() bleState {
	return bleState{
		connects: bucket{rate: 1 / addonapi.BLEConnectEvery.Seconds(), burst: addonapi.BLEConnectBurst},
		writes:   bucket{rate: 1 / addonapi.BLEWriteEvery.Seconds(), burst: addonapi.BLEWriteBurst},
		fresh:    bucket{rate: 1 / addonapi.BLENewEvery.Seconds(), burst: addonapi.BLENewBurst},
	}
}

// SetBLE connects the server to the device's Bluetooth. Passing nil detaches it.
func (s *Server) SetBLE(b BLE) {
	s.mu.Lock()
	s.ble = b
	s.mu.Unlock()
}

func (s *Server) bleSink() BLE {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ble
}

// BLESeen is the radio hearing a Bluetooth LE device advertise: each running add-on granted ble.connect
// whose "ble" lists its name is told, at most once every addonapi.BLESeenEvery for one device. An add-on
// keeps at most addonapi.MaxBLESeen devices, and hears of new addresses no faster than
// addonapi.BLENewBurst at once, then one every addonapi.BLENewEvery.
func (s *Server) BLESeen(seen addonapi.BLESeen) {
	if seen.Address == "" || seen.Name == "" {
		return
	}
	s.mu.Lock()
	now := s.Now()
	var tell []string
	for id, a := range s.addons {
		if !a.grant.Has(addonapi.CapBLEConnect) || !containsString(a.grant.BLE, seen.Name) {
			continue
		}
		if a.ble.seen == nil {
			a.ble.seen = map[string]bleSeen{}
		}
		was, known := a.ble.seen[seen.Address]
		if !known && !a.ble.fresh.take(now) {
			continue // too many new addresses: this one is told of when it is heard again
		}
		was.at, was.random = now, seen.Random
		if was.told.IsZero() || now.Sub(was.told) >= addonapi.BLESeenEvery {
			was.told = now
			tell = append(tell, id)
		}
		a.ble.seen[seen.Address] = was
		// Forget what has not been seen for long, so the map stays as small as what is near, and past
		// MaxBLESeen what was seen longest ago. The one connected to is never dropped.
		for addr, d := range a.ble.seen {
			if now.Sub(d.at) > addonapi.BLESeenFor && addr != a.ble.linked {
				delete(a.ble.seen, addr)
			}
		}
		for len(a.ble.seen) > addonapi.MaxBLESeen {
			oldest := ""
			for addr, d := range a.ble.seen {
				if addr != a.ble.linked && (oldest == "" || d.at.Before(a.ble.seen[oldest].at)) {
					oldest = addr
				}
			}
			if oldest == "" {
				break
			}
			delete(a.ble.seen, oldest)
		}
	}
	s.mu.Unlock()
	for _, id := range tell {
		s.Emit(id, addonapi.EventBLESeen, seen)
	}
}

// BLEChanged is the device saying what became of the add-on's connection: sent to it as ble.state. A
// connection that ended frees the add-on to make another.
func (s *Server) BLEChanged(id string, st addonapi.BLEState) {
	s.mu.Lock()
	a := s.addons[id]
	granted := a != nil && a.grant.Has(addonapi.CapBLEConnect)
	if a != nil && !st.Connected && a.ble.linked == st.Address {
		a.ble.linked, a.ble.subs = "", 0
	}
	s.mu.Unlock()
	if granted {
		s.Emit(id, addonapi.EventBLEState, st)
	}
}

// BLEValue is a notification from a characteristic the add-on subscribed to: sent to it as ble.value,
// at most addonapi.BLEValuesPerSecond a second.
func (s *Server) BLEValue(id string, v addonapi.BLEValue) {
	s.mu.Lock()
	a := s.addons[id]
	if a == nil || !a.grant.Has(addonapi.CapBLEConnect) || a.ble.linked == "" {
		s.mu.Unlock()
		return
	}
	now := s.Now()
	if now.Sub(a.ble.second) >= time.Second {
		a.ble.second, a.ble.values = now, 0
	}
	a.ble.values++
	over := a.ble.values > addonapi.BLEValuesPerSecond
	s.mu.Unlock()
	if !over {
		s.Emit(id, addonapi.EventBLEValue, v)
	}
}

// bleDrop ends the add-on's connection as its last connection to the API goes, or as it stops.
func (s *Server) bleDrop(a *addon) {
	a.ble.asks.Lock()
	defer a.ble.asks.Unlock()
	s.mu.Lock()
	linked := a.ble.linked
	a.ble.linked, a.ble.subs = "", 0
	s.mu.Unlock()
	if sink := s.bleSink(); sink != nil && linked != "" {
		sink.BLEDisconnect(a.grant.ID)
	}
}

// bleOp answers ble.connect, ble.disconnect, ble.write and ble.subscribe.
func (s *Server) bleOp(a *addon, req addonapi.Request) (any, error) {
	var (
		connect addonapi.BLEConnect
		write   addonapi.BLEWrite
		sub     addonapi.BLECharacteristic
		err     error
	)
	switch req.Op {
	case addonapi.OpBLEConnect:
		err = args(req, &connect)
	case addonapi.OpBLEWrite:
		err = args(req, &write)
	case addonapi.OpBLESubscribe:
		err = args(req, &sub)
	default:
		err = args(req, &addonapi.None{})
	}
	if err != nil {
		return nil, err
	}
	sink := s.bleSink()
	if sink == nil {
		return nil, errNoBLE
	}
	id := a.grant.ID
	switch req.Op {
	case addonapi.OpBLEConnect:
		// Before asks is held: the strike that bans the add-on closes its connections here, and that
		// takes asks to drop its link (bleDrop).
		s.mu.Lock()
		ok := a.ble.connects.take(s.Now())
		s.mu.Unlock()
		if !ok {
			s.strike(a)
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "ble.connect %d at once, then once every %v",
				addonapi.BLEConnectBurst, addonapi.BLEConnectEvery)
		}
		a.ble.asks.Lock()
		defer a.ble.asks.Unlock()
		s.mu.Lock()
		now := s.Now()
		seen, ok := a.ble.seen[connect.Address]
		switch {
		case len(a.conns) == 0:
			// It went while this waited for asks, and its link was dropped: nothing would end a new one.
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on is no longer connected")
		case !ok || now.Sub(seen.at) > addonapi.BLESeenFor:
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeNotFound, "ble.connect names a device ble.seen told of in the last %v", addonapi.BLESeenFor)
		case a.ble.linked != "":
			s.mu.Unlock()
			return nil, addonapi.Errorf(addonapi.CodeBusy, "the add-on holds a connection already; ble.disconnect it first")
		}
		a.ble.linked, a.ble.subs = connect.Address, 0
		s.mu.Unlock()
		if err := sink.BLEConnect(id, connect.Address, seen.random); err != nil {
			s.mu.Lock()
			if a.ble.linked == connect.Address {
				a.ble.linked = ""
			}
			s.mu.Unlock()
			return nil, err
		}
		return nil, nil

	case addonapi.OpBLEDisconnect:
		a.ble.asks.Lock()
		defer a.ble.asks.Unlock()
		s.mu.Lock()
		linked := a.ble.linked
		a.ble.linked, a.ble.subs = "", 0
		s.mu.Unlock()
		if linked != "" {
			sink.BLEDisconnect(id)
			s.Emit(id, addonapi.EventBLEState, addonapi.BLEState{Address: linked, Why: addonapi.BLEWhyAddon})
		}
		return nil, nil

	case addonapi.OpBLEWrite:
		ch, err := bleCharacteristic(write.BLECharacteristic)
		if err != nil {
			return nil, err
		}
		if len(write.Data) == 0 || len(write.Data) > addonapi.MaxBLEWrite {
			return nil, bad("ble.write sends 1 to %d bytes", addonapi.MaxBLEWrite)
		}
		s.mu.Lock()
		if !a.ble.writes.take(s.Now()) {
			s.mu.Unlock()
			s.strike(a)
			return nil, addonapi.Errorf(addonapi.CodeRateLimited, "ble.write %d at once, then once every %v",
				addonapi.BLEWriteBurst, addonapi.BLEWriteEvery)
		}
		linked := a.ble.linked
		s.mu.Unlock()
		if linked == "" {
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on holds no connection")
		}
		return nil, sink.BLEWrite(id, ch, write.Data, write.Response)

	case addonapi.OpBLESubscribe:
		ch, err := bleCharacteristic(sub)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		linked := a.ble.linked
		full := a.ble.subs >= addonapi.MaxBLESubscriptions
		if linked != "" && !full {
			a.ble.subs++
		}
		s.mu.Unlock()
		switch {
		case linked == "":
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on holds no connection")
		case full:
			return nil, addonapi.Errorf(addonapi.CodeTooLarge, "a connection hears at most %d characteristics", addonapi.MaxBLESubscriptions)
		}
		if err := sink.BLESubscribe(id, ch); err != nil {
			s.mu.Lock()
			if a.ble.linked == linked && a.ble.subs > 0 {
				a.ble.subs--
			}
			s.mu.Unlock()
			return nil, err
		}
		return nil, nil
	}
	return nil, addonapi.Errorf(addonapi.CodeUnknownOp, "there is no op %q at API level %d", req.Op, addonapi.Version)
}

// bleCharacteristic is ch with both UUIDs in their 128-bit lower-case form.
func bleCharacteristic(ch addonapi.BLECharacteristic) (addonapi.BLECharacteristic, error) {
	service, ok1 := addonapi.BLEUUID(ch.Service)
	char, ok2 := addonapi.BLEUUID(ch.Characteristic)
	if !ok1 || !ok2 {
		return ch, bad("a characteristic is named by its service's UUID and its own, each 16-bit (\"1a10\") or 128-bit")
	}
	return addonapi.BLECharacteristic{Service: service, Characteristic: char}, nil
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
