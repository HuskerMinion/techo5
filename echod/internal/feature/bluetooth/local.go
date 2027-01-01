package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/ble"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
)

// Local use of the radio: something on the device itself that looks for a BLE device and connects to
// it, with no Home Assistant in the way (an add-on's ble.connect, feature/addonhost). It shares the proxy's
// scan and its GATT client, so the two never fight over the controller: what the radio hears goes to
// watchers as well as to Home Assistant, and a local link is made the way the proxy makes Home
// Assistant's, with the scan paused while the kernel connects.

// watcher is one Watch: fn is told every advertisement the radio hears.
type watcher struct {
	fn func(ble.Advertisement)
}

var (
	watchMu sync.Mutex
	// watchers is replaced and never changed in place: tell reads it without the lock.
	watchers []*watcher
)

// Watch tells fn every advertisement the radio hears, until stop is called. The radio scans while
// anything watches, the proxy switched off or not. fn runs on the radio's reader: it must not block,
// and must copy Data if it keeps it.
func (b *Proxy) Watch(fn func(ble.Advertisement)) (stop func()) {
	w := &watcher{fn: fn}
	watchMu.Lock()
	watchers = append(slices.Clone(watchers), w)
	watchMu.Unlock()
	b.apply()
	var once sync.Once
	return func() {
		once.Do(func() {
			watchMu.Lock()
			for i, x := range watchers {
				if x == w {
					watchers = slices.Concat(watchers[:i], watchers[i+1:])
					break
				}
			}
			watchMu.Unlock()
			b.apply()
		})
	}
}

// watched reports whether anything watches the radio.
func watched() bool {
	watchMu.Lock()
	defer watchMu.Unlock()
	return len(watchers) > 0
}

// tell passes an advertisement to every watcher.
func tell(a ble.Advertisement) {
	watchMu.Lock()
	ws := watchers
	watchMu.Unlock()
	for _, w := range ws {
		w.fn(a)
	}
}

// CanConnect is whether this build makes Bluetooth LE connections: false on the Echo Dot 3rd gen, the
// Echo Input and the Echo Plus 2nd gen, which have no GATT client (central_donut.go).
func CanConnect() bool { return openCentral != nil }

// ErrNoCentral is a device with no GATT client to connect with.
var ErrNoCentral = errors.New("bluetooth: no GATT client on this device")

// ErrHeld is the radio held (Hold), by pairing or by something that needs the adapter itself: no
// connection is made for the device until it is given back.
var ErrHeld = errors.New("bluetooth: the radio is held")

// Link is a connection the device made for itself. Its address is not lent to Home Assistant while
// it is up, and Home Assistant's connections do not count it against their slots.
type Link struct {
	c       *connections
	ct      central
	address string
	value   func(handle uint16, data []byte)
	lost    func()

	once sync.Once
	// Under c.mu. up is that Connect has it to hand over, dropped that the device went before that, and
	// closing that Close is ending it: lost is told only of a link that is up and not being closed.
	up, dropped, closing bool
}

// Connect connects to the device at address (12:34:56:78:9A:BC), random saying its address is a
// random one, and reads its services. value is told each notification it sends once Notify has turned
// them on, and lost once if it drops the connection itself; both run on the GATT client's goroutine
// and must not block.
//
// It answers ErrHeld while the radio is held.
func (b *Proxy) Connect(ctx context.Context, address string, random bool, value func(handle uint16, data []byte), lost func()) (*Link, error) {
	if b.holding() {
		return nil, ErrHeld
	}
	return b.links.local(ctx, address, random, value, lost)
}

func (c *connections) local(ctx context.Context, address string, random bool, value func(uint16, []byte), lost func()) (*Link, error) {
	address = strings.ToUpper(address)
	a, ok := addressValue(address)
	if !ok {
		return nil, fmt.Errorf("bluetooth: %q is not an address", address)
	}
	c.mu.Lock()
	if _, ok := c.peers[a]; ok {
		c.mu.Unlock()
		return nil, fmt.Errorf("bluetooth: %s is connected for Home Assistant", address)
	}
	if _, ok := c.locals[a]; ok {
		c.mu.Unlock()
		return nil, fmt.Errorf("bluetooth: %s is already connected", address)
	}
	if c.open == nil {
		c.mu.Unlock()
		return nil, ErrNoCentral
	}
	ct, err := c.centralLocked()
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	l := &Link{c: c, ct: ct, address: address, value: value, lost: lost}
	if c.locals == nil {
		c.locals = map[uint64]*Link{}
	}
	c.locals[a] = l
	c.mu.Unlock()

	if _, err := c.connect(ctx, ct, address, random); err != nil {
		c.dropLocal(a, l)
		return nil, err
	}
	// Gone again already? A drop can also be of an earlier try's connection, so the client is asked, until
	// no drop came while it was.
	for {
		c.mu.Lock()
		dropped := l.dropped
		l.up, l.dropped = !dropped, false
		c.mu.Unlock()
		if !dropped {
			break
		}
		if _, err := ct.Services(address); err != nil {
			c.dropLocal(a, l)
			return nil, fmt.Errorf("bluetooth: %s went as it was connected: %w", address, err)
		}
	}
	slog.Info("ble: connected for the device itself", "address", address)
	return l, nil
}

// dropLocal forgets l, if it is still the link to a.
func (c *connections) dropLocal(a uint64, l *Link) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.locals[a] != l {
		return false
	}
	delete(c.locals, a)
	return true
}

// localValue passes a notification to the local link to address; false when there is none.
func (c *connections) localValue(a uint64, handle uint16, data []byte) bool {
	c.mu.Lock()
	l, ok := c.locals[a]
	c.mu.Unlock()
	if !ok {
		return false
	}
	if l.value != nil {
		l.value(handle, data)
	}
	return true
}

// localLost tells the local link to address that the device dropped it; false when there is none.
func (c *connections) localLost(a uint64) bool {
	c.mu.Lock()
	l, ok := c.locals[a]
	if !ok {
		c.mu.Unlock()
		return false
	}
	tell := l.up && !l.closing
	if tell {
		delete(c.locals, a)
	} else {
		l.dropped = true // local's to answer for, or Close's to finish
	}
	c.mu.Unlock()
	if tell {
		slog.Info("ble: device dropped the device's own connection", "address", l.address)
		if l.lost != nil {
			l.lost()
		}
	}
	return true
}

// Address is the device's address.
func (l *Link) Address() string { return l.address }

// Services are the device's services, as its GATT server has them.
func (l *Link) Services() ([]bluez.Service, error) { return l.ct.Services(l.address) }

// Handle is the value handle of the characteristic uuid (lower case, 128-bit) in service, from
// Services; false when the device has none.
func (l *Link) Handle(service, uuid string) (uint16, bool) {
	ss, err := l.Services()
	if err != nil {
		return 0, false
	}
	for _, s := range ss {
		if !strings.EqualFold(s.UUID, service) {
			continue
		}
		for _, ch := range s.Characteristics {
			if strings.EqualFold(ch.UUID, uuid) {
				return ch.Handle, true
			}
		}
	}
	return 0, false
}

// Write writes data to the characteristic at handle, waiting for the device's answer when response is
// set.
func (l *Link) Write(ctx context.Context, handle uint16, data []byte, response bool) error {
	return l.ct.Write(ctx, l.address, handle, data, response)
}

// Notify turns the characteristic at handle's notifications on or off.
func (l *Link) Notify(ctx context.Context, handle uint16, on bool) error {
	return l.ct.Notify(ctx, l.address, handle, on)
}

// Close disconnects. lost is not told. A link the device dropped already is left at that: the address can
// have a newer connection by now, the device's own or Home Assistant's. The link keeps its address until
// it is disconnected, so none is made meanwhile either.
func (l *Link) Close(ctx context.Context) error {
	var err error
	l.once.Do(func() {
		a, _ := addressValue(l.address)
		l.c.mu.Lock()
		held := l.c.locals[a] == l
		l.closing = true
		l.c.mu.Unlock()
		if !held {
			return
		}
		err = l.ct.Disconnect(ctx, l.address)
		l.c.dropLocal(a, l)
	})
	return err
}
