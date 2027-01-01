package addonhost

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/bluetooth"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/ble"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Bluetooth LE devices for add-ons (ble1, pkg/addonapi/ble.go): the device's side. The radio is the
// Bluetooth proxy's (feature/bluetooth): what it hears is passed on while a running add-on lists a name
// (Watch, which scans actively meanwhile), and an add-on's connection is a link the device makes for
// itself (Proxy.Connect), so Home Assistant never gets it, and the add-on never one Home Assistant
// holds. Which add-on may hear of and connect to what is the server's (serve/ble.go).

const (
	// bleConnectFor is how long a connection may take to come up, services read.
	bleConnectFor = 20 * time.Second
	// bleOpFor is how long a write or a subscription may take.
	bleOpFor = 5 * time.Second
	// bleFollowEvery is how often the names the running add-ons list are looked at again.
	bleFollowEvery = 3 * time.Second
)

// bleRadio is the radio's watch, as the add-ons use it: an interface for tests.
type bleRadio interface {
	Watch(fn func(ble.Advertisement)) (stop func())
}

// bleLink is what a link of an add-on's does: a variable for tests.
type bleLink interface {
	Address() string
	Handle(service, uuid string) (uint16, bool)
	Write(ctx context.Context, handle uint16, data []byte, response bool) error
	Notify(ctx context.Context, handle uint16, on bool) error
	Close(ctx context.Context) error
}

// hostBLE is the add-ons' Bluetooth LE devices.
type hostBLE struct {
	h       *Host
	radio   bleRadio
	connect func(ctx context.Context, address string, random bool, value func(uint16, []byte), lost func()) (bleLink, []string, error)

	mu    sync.Mutex
	names map[string]bool // every name a running add-on lists
	stop  func()          // the watch, while names has any
	links map[string]*addonLink
	// leaving is how many connections were let go while they were being made and have not ended yet: they
	// are the controller's still, so they count.
	leaving int
}

// addonLink is an add-on's connection, or the one being made.
type addonLink struct {
	address string
	cancel  context.CancelFunc
	link    bleLink                               // nil while it is being made
	subs    map[uint16]addonapi.BLECharacteristic // by value handle: what notifications are of
	gone    bool                                  // ended: nothing more is told of it
	leaving bool                                  // counted in hostBLE.leaving
}

// startBLE offers Bluetooth LE devices to the add-ons, where the device has the radio and makes
// connections. Elsewhere (the Echo Dot 3rd gen, the Echo Input, the Echo Plus 2nd gen) the server has no
// BLE, so every ble.* op answers unavailable, and nothing scans for an add-on.
func (h *Host) startBLE() {
	if !bluetooth.Here || !bluetooth.CanConnect() {
		return
	}
	p := bluetooth.Get()
	b := &hostBLE{h: h, radio: p, links: map[string]*addonLink{}}
	b.connect = func(ctx context.Context, address string, random bool, value func(uint16, []byte), lost func()) (bleLink, []string, error) {
		l, err := p.Connect(ctx, address, random, value, lost)
		if err != nil {
			return nil, nil, err
		}
		services, err := l.Services()
		if err != nil {
			ctx, cancel := context.WithTimeout(context.Background(), bleOpFor)
			defer cancel()
			_ = l.Close(ctx)
			return nil, nil, err
		}
		var uuids []string
		for _, s := range services {
			uuids = append(uuids, strings.ToLower(s.UUID))
		}
		return l, uuids, nil
	}
	h.srv.SetBLE(b)
	safe.Go("addon ble follow", func() {
		for {
			b.follow()
			time.Sleep(bleFollowEvery)
		}
	})
}

// follow watches the radio while a running add-on granted ble.connect lists a name, and not otherwise:
// a watch makes the radio scan, actively, which nothing else may want.
//
// It also ends the link of an add-on no longer allowed any device (the owner took the tick away, or the
// add-on was removed), telling it why.
func (b *hostBLE) follow() {
	names := map[string]bool{}
	allowed := map[string]bool{}
	for _, g := range b.h.grants() {
		if b.h.srv.Connected(g.ID) == 0 {
			continue
		}
		for _, n := range bleNames(g) {
			names[n], allowed[g.ID] = true, true
		}
	}
	var stopped []string
	b.mu.Lock()
	for id, l := range b.links {
		if !allowed[id] && !l.gone {
			stopped = append(stopped, id)
		}
	}
	b.mu.Unlock()
	for _, id := range stopped {
		b.mu.Lock()
		l := b.links[id]
		ended := l == nil || l.gone // meanwhile, and told so
		b.mu.Unlock()
		if ended {
			continue
		}
		b.BLEDisconnect(id)
		slog.Info("addonhost: an add-on may no longer use its Bluetooth device", "addon", id)
		b.h.srv.BLEChanged(id, addonapi.BLEState{Address: l.address, Why: addonapi.BLEWhyStopped})
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.names = names
	switch {
	case len(names) > 0 && b.stop == nil:
		b.stop = b.radio.Watch(b.heard)
		slog.Info("addonhost: listening for add-ons' Bluetooth devices", "names", len(names))
	case len(names) == 0 && b.stop != nil:
		b.stop()
		b.stop = nil
		slog.Info("addonhost: no add-on listens for Bluetooth devices any more")
	}
}

// heard is an advertisement: one whose name a running add-on lists goes to the server, which tells
// the add-ons that list it. It runs on the radio's reader, and only looks things up.
func (b *hostBLE) heard(a ble.Advertisement) {
	name := a.Name()
	if name == "" {
		return
	}
	b.mu.Lock()
	wanted := b.names[name]
	b.mu.Unlock()
	if !wanted {
		return
	}
	b.h.srv.BLESeen(addonapi.BLESeen{Address: a.Printed(), Random: a.AddressType == 1, Name: name, RSSI: int(a.RSSI)})
}

// maxAddonLinks is how many connections all add-ons together hold at most, beside Home Assistant's: the
// controller's connections are few, and the proxy's scan pauses while each is made.
const maxAddonLinks = 2

// linksLocked is how many connections add-ons hold or are making, under b.mu.
func (b *hostBLE) linksLocked() int {
	n := b.leaving
	for _, l := range b.links {
		if !l.gone {
			n++
		}
	}
	return n
}

// BLEConnect starts the add-on's connection; how it went is told with the server's BLEChanged.
func (b *hostBLE) BLEConnect(id, address string, random bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), bleConnectFor)
	l := &addonLink{address: address, cancel: cancel, subs: map[uint16]addonapi.BLECharacteristic{}}
	b.mu.Lock()
	if old := b.links[id]; old != nil && !old.gone {
		b.mu.Unlock()
		cancel()
		return addonapi.Errorf(addonapi.CodeBusy, "the add-on holds a connection already")
	}
	if b.linksLocked() >= maxAddonLinks {
		b.mu.Unlock()
		cancel()
		return addonapi.Errorf(addonapi.CodeBusy, "add-ons hold %d Bluetooth connections already, the most this device makes for them", maxAddonLinks)
	}
	b.links[id] = l
	b.mu.Unlock()
	safe.Go("addon ble connect", func() {
		defer cancel()
		link, services, err := b.connect(ctx, address, random,
			func(handle uint16, data []byte) { b.value(id, l, handle, data) },
			func() { b.lost(id, l) })
		b.mu.Lock()
		if l.gone {
			// Let go while it was being made: nobody wants it.
			b.mu.Unlock()
			if link != nil {
				ctx, cancel := context.WithTimeout(context.Background(), bleOpFor)
				_ = link.Close(ctx)
				cancel()
			}
			b.mu.Lock()
			if l.leaving {
				b.leaving--
			}
			b.mu.Unlock()
			return
		}
		if err != nil {
			l.gone = true
			b.mu.Unlock()
			why := addonapi.BLEWhyFailed
			if errors.Is(err, bluetooth.ErrHeld) {
				why = addonapi.BLEWhyStopped
			} else if strings.Contains(err.Error(), "connected for Home Assistant") || strings.Contains(err.Error(), "already connected") {
				why = addonapi.BLEWhyTaken
			}
			slog.Info("addonhost: an add-on's Bluetooth device did not connect", "addon", id, "err", err)
			b.h.srv.BLEChanged(id, addonapi.BLEState{Address: address, Why: why})
			return
		}
		l.link = link
		b.mu.Unlock()
		slog.Info("addonhost: an add-on's Bluetooth device is connected", "addon", id)
		b.h.srv.BLEChanged(id, addonapi.BLEState{Address: address, Connected: true, Services: services})
	})
	return nil
}

// value is a notification on the add-on's link: one of a characteristic it subscribed to goes to it.
func (b *hostBLE) value(id string, l *addonLink, handle uint16, data []byte) {
	b.mu.Lock()
	ch, ok := l.subs[handle]
	gone := l.gone
	b.mu.Unlock()
	if !ok || gone {
		return
	}
	b.h.srv.BLEValue(id, addonapi.BLEValue{BLECharacteristic: ch, Data: slices.Clone(data)})
}

// lost is the device dropping the add-on's link.
func (b *hostBLE) lost(id string, l *addonLink) {
	b.mu.Lock()
	was := !l.gone
	l.gone = true
	if b.links[id] == l {
		delete(b.links, id)
	}
	b.mu.Unlock()
	if was {
		slog.Info("addonhost: an add-on's Bluetooth device went", "addon", id)
		b.h.srv.BLEChanged(id, addonapi.BLEState{Address: l.address, Why: addonapi.BLEWhyLost})
	}
}

// BLEDisconnect ends the add-on's link, or the one being made, telling no one.
func (b *hostBLE) BLEDisconnect(id string) {
	b.mu.Lock()
	l := b.links[id]
	delete(b.links, id)
	if l != nil {
		if l.link == nil && !l.gone {
			l.leaving = true
			b.leaving++
		}
		l.gone = true
	}
	b.mu.Unlock()
	if l == nil {
		return
	}
	l.cancel()
	if l.link != nil {
		ctx, cancel := context.WithTimeout(context.Background(), bleOpFor)
		defer cancel()
		if err := l.link.Close(ctx); err != nil {
			slog.Debug("addonhost: closing an add-on's Bluetooth link", "addon", id, "err", err)
		}
	}
}

// up is the add-on's link while it is connected.
func (b *hostBLE) up(id string) (*addonLink, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := b.links[id]
	if l == nil || l.gone || l.link == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the add-on's device is not connected")
	}
	return l, nil
}

// handle is ch's value handle on l's device.
func handle(l *addonLink, ch addonapi.BLECharacteristic) (uint16, error) {
	h, ok := l.link.Handle(ch.Service, ch.Characteristic)
	if !ok {
		return 0, addonapi.Errorf(addonapi.CodeNotFound, "the device has no such characteristic")
	}
	return h, nil
}

// BLEWrite writes to a characteristic of the add-on's device.
func (b *hostBLE) BLEWrite(id string, ch addonapi.BLECharacteristic, data []byte, response bool) error {
	l, err := b.up(id)
	if err != nil {
		return err
	}
	h, err := handle(l, ch)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), bleOpFor)
	defer cancel()
	if err := l.link.Write(ctx, h, data, response); err != nil {
		return bleFailed(err)
	}
	return nil
}

// BLESubscribe turns a characteristic's notifications on, for the add-on.
func (b *hostBLE) BLESubscribe(id string, ch addonapi.BLECharacteristic) error {
	l, err := b.up(id)
	if err != nil {
		return err
	}
	h, err := handle(l, ch)
	if err != nil {
		return err
	}
	b.mu.Lock()
	l.subs[h] = ch
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), bleOpFor)
	defer cancel()
	if err := l.link.Notify(ctx, h, true); err != nil {
		b.mu.Lock()
		delete(l.subs, h)
		b.mu.Unlock()
		return bleFailed(err)
	}
	return nil
}

// bleFailed is what an add-on is told of the device failing a write or a subscription: that it failed,
// and nothing of the radio's own words.
func bleFailed(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return addonapi.Errorf(addonapi.CodeUnavailable, "the device did not answer in time")
	}
	slog.Debug("addonhost: an add-on's Bluetooth device refused", "err", err)
	return addonapi.Errorf(addonapi.CodeUnavailable, "the device refused it")
}
