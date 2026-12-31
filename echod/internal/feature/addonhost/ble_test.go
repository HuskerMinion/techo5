package addonhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/ble"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeRadio is the proxy's watch: what is heard is what a test sends to its watcher.
type fakeRadio struct {
	mu      sync.Mutex
	watcher func(ble.Advertisement)
	watches int
}

func (f *fakeRadio) Watch(fn func(ble.Advertisement)) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watcher, f.watches = fn, f.watches+1
	return func() { f.mu.Lock(); f.watcher = nil; f.mu.Unlock() }
}

func (f *fakeRadio) hear(a ble.Advertisement) {
	f.mu.Lock()
	fn := f.watcher
	f.mu.Unlock()
	if fn != nil {
		fn(a)
	}
}

func (f *fakeRadio) watching() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.watcher != nil }

// The scale's UUIDs, whole.
const (
	scaleService = "00001a10-0000-1000-8000-00805f9b34fb"
	scaleWrite   = "00001a11-0000-1000-8000-00805f9b34fb"
	scaleNotify  = "00001a12-0000-1000-8000-00805f9b34fb"
)

// fakeLink is a scale with one service: 1a11 to write to and 1a12 that notifies.
type fakeLink struct {
	mu      sync.Mutex
	wrote   [][]byte
	notify  map[uint16]bool
	closed  bool
	address string
}

func (l *fakeLink) Address() string { return l.address }
func (l *fakeLink) Handle(service, uuid string) (uint16, bool) {
	if service != scaleService {
		return 0, false
	}
	switch uuid {
	case scaleWrite:
		return 0x11, true
	case scaleNotify:
		return 0x12, true
	}
	return 0, false
}
func (l *fakeLink) Write(_ context.Context, _ uint16, data []byte, _ bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.wrote = append(l.wrote, data)
	return nil
}
func (l *fakeLink) Notify(_ context.Context, h uint16, on bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.notify[h] = on
	return nil
}
func (l *fakeLink) Close(context.Context) error {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	return nil
}
func (l *fakeLink) isClosed() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.closed }

// scaleAd is the scale's advertisement, its name in the scan response.
func scaleAd() ble.Advertisement {
	return ble.Advertisement{Address: [6]byte{0x05, 0x04, 0x03, 0x02, 0x01, 0xD0}, AddressType: 1, RSSI: -60,
		Data: []byte{9, 0x09, 'E', 'S', '-', 'S', 'N', 'G', '0', '1'}}
}

func next(t *testing.T, c *addonapi.Client, name string) addonapi.Event {
	t.Helper()
	for {
		select {
		case e := <-c.Events():
			if e.Event == name {
				return e
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s event", name)
		}
	}
}

// An add-on granted ble.connect with a name is told of the device with that name, connects to it, writes
// to it and hears its notifications; the radio is watched only while such an add-on is connected, and
// the link ends with "stopped" when the owner takes the name away.
func TestAddonBLE(t *testing.T) {
	skipWithoutAddons(t)
	r := newHostRig(t)
	r.g.Man.Capabilities = append(r.g.Man.Capabilities, addonapi.CapBLEConnect)
	r.g.Man.BLE = []string{"ES-SNG01"}
	r.g.Agreed.Capabilities, r.g.Agreed.BLE = r.g.Man.Capabilities, []string{"ES-SNG01"}

	radio := &fakeRadio{}
	var lmu sync.Mutex
	var link *fakeLink
	var value func(uint16, []byte)
	b := &hostBLE{h: r.h, radio: radio, links: map[string]*addonLink{}}
	b.connect = func(_ context.Context, address string, random bool, v func(uint16, []byte), _ func()) (bleLink, []string, error) {
		if !random {
			return nil, nil, errors.New("connected with the wrong address type")
		}
		lmu.Lock()
		defer lmu.Unlock()
		link, value = &fakeLink{address: address, notify: map[uint16]bool{}}, v
		return link, []string{scaleService}, nil
	}
	r.h.srv.SetBLE(b)

	b.follow()
	if radio.watching() {
		t.Fatal("the radio is watched with no add-on connected")
	}
	path, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	b.follow()
	if !radio.watching() {
		t.Fatal("the radio is not watched for a connected add-on")
	}

	other := scaleAd()
	other.Data = []byte{6, 0x09, 'P', 'h', 'o', 'n', 'e'}
	radio.hear(other)
	radio.hear(scaleAd())
	var seen addonapi.BLESeen
	if err := next(t, c, addonapi.EventBLESeen).Decode(&seen); err != nil || seen.Address != "D0:01:02:03:04:05" || !seen.Random || seen.Name != "ES-SNG01" {
		t.Fatalf("seen %+v, %v", seen, err)
	}
	if err := c.BLEConnect(ctx, seen.Address); err != nil {
		t.Fatal(err)
	}
	var st addonapi.BLEState
	if err := next(t, c, addonapi.EventBLEState).Decode(&st); err != nil || !st.Connected {
		t.Fatalf("state %+v, %v", st, err)
	}
	tare := []byte{0x55, 0xAA, 0x97, 0x00, 0x01, 0x01, 0x98}
	if err := c.BLEWrite(ctx, "1a10", "1a11", tare, true); err != nil {
		t.Fatal(err)
	}
	if err := c.BLEWrite(ctx, "1a10", "2a00", tare, true); addonapi.CodeOf(err) != addonapi.CodeNotFound {
		t.Errorf("a write to a characteristic the device lacks: %v", err)
	}
	if err := c.BLESubscribe(ctx, "1a10", "1a12"); err != nil {
		t.Fatal(err)
	}
	lmu.Lock()
	l, v := link, value
	lmu.Unlock()
	l.mu.Lock()
	ok := len(l.wrote) == 1 && bytes.Equal(l.wrote[0], tare) && l.notify[0x12]
	l.mu.Unlock()
	if !ok {
		t.Errorf("wrote %x, notifying %v", l.wrote, l.notify)
	}
	v(0x11, []byte{1}) // not subscribed: not passed on
	v(0x12, []byte{0x55, 0xAA, 0x14})
	var val addonapi.BLEValue
	if err := next(t, c, addonapi.EventBLEValue).Decode(&val); err != nil || !bytes.Equal(val.Data, []byte{0x55, 0xAA, 0x14}) ||
		val.Characteristic != scaleNotify {
		t.Errorf("value %+v, %v", val, err)
	}

	r.mu.Lock()
	r.g.Agreed.BLE = nil
	r.mu.Unlock()
	b.follow()
	if err := next(t, c, addonapi.EventBLEState).Decode(&st); err != nil || st.Connected || st.Why != addonapi.BLEWhyStopped {
		t.Errorf("after the name was taken away: %+v, %v", st, err)
	}
	if !l.isClosed() {
		t.Error("the link stayed open")
	}
	if radio.watching() {
		t.Error("the radio is still watched for nobody")
	}
}

// All add-ons together hold at most maxAddonLinks connections; one that has ended does not count.
func TestAddonBLELinksAreFewInAll(t *testing.T) {
	links := map[string]*addonLink{"gone": {gone: true}}
	for i := range maxAddonLinks {
		links[fmt.Sprint("addon", i)] = &addonLink{}
	}
	b := &hostBLE{links: links}
	if err := b.BLEConnect("another", "D0:01:02:03:04:05", true); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("a connection past %d in all: %v, want busy", maxAddonLinks, err)
	}
}

// A connection let go while it was being made counts until it has ended.
func TestAddonBLELettingGoDoesNotMakeRoomAtOnce(t *testing.T) {
	ended := make(chan struct{})
	b := &hostBLE{links: map[string]*addonLink{}}
	b.connect = func(context.Context, string, bool, func(uint16, []byte), func()) (bleLink, []string, error) {
		<-ended
		return nil, nil, context.Canceled
	}
	const address = "D0:01:02:03:04:05"
	for i := range maxAddonLinks {
		if err := b.BLEConnect("meals", address, true); err != nil {
			t.Fatalf("connection %d: %v", i+1, err)
		}
		b.BLEDisconnect("meals")
	}
	if err := b.BLEConnect("meals", address, true); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("with %d still ending: %v, want busy", maxAddonLinks, err)
	}
	close(ended)
	links := func() int { b.mu.Lock(); defer b.mu.Unlock(); return b.linksLocked() }
	for deadline := time.Now().Add(5 * time.Second); links() != 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if n := links(); n != 0 {
		t.Errorf("%d still counted after they ended", n)
	}
}
