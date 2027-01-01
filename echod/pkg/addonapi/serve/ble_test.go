package serve

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeBLE is a radio that records what was asked of it and connects at once.
type fakeBLE struct {
	mu          sync.Mutex
	s           *Server
	connects    []string
	randoms     []bool
	disconnects int
	writes      [][]byte
	subs        []addonapi.BLECharacteristic
	during      func() // runs before the radio knows of the connection
	order       []string
}

func (f *fakeBLE) BLEConnect(id, address string, random bool) error {
	if f.during != nil {
		f.during()
	}
	f.mu.Lock()
	f.connects, f.randoms = append(f.connects, address), append(f.randoms, random)
	f.order = append(f.order, "connect")
	f.mu.Unlock()
	go f.s.BLEChanged(id, addonapi.BLEState{Address: address, Connected: true, Services: []string{"1a10"}})
	return nil
}

func (f *fakeBLE) BLEDisconnect(string) {
	f.mu.Lock()
	f.disconnects++
	f.order = append(f.order, "disconnect")
	f.mu.Unlock()
}

func (f *fakeBLE) BLEWrite(_ string, _ addonapi.BLECharacteristic, data []byte, _ bool) error {
	f.mu.Lock()
	f.writes = append(f.writes, data)
	f.mu.Unlock()
	return nil
}

func (f *fakeBLE) BLESubscribe(_ string, ch addonapi.BLECharacteristic) error {
	f.mu.Lock()
	f.subs = append(f.subs, ch)
	f.mu.Unlock()
	return nil
}

func (f *fakeBLE) disconnected() int { f.mu.Lock(); defer f.mu.Unlock(); return f.disconnects }

// scale is a grant that may connect to the kitchen scale.
func scale(dir string) Grant {
	g := everything(dir)
	g.BLE = []string{"ES-SNG01"}
	return g
}

const scaleAddr = "D0:01:02:03:04:05"

// Without ble.connect every op is denied, and on a device without the radio every one is unavailable.
func TestBLENeedsCapabilityAndRadio(t *testing.T) {
	for _, c := range []struct {
		caps []string
		sink bool
		want string
	}{
		{[]string{addonapi.CapScreen}, true, addonapi.CodeDenied},
		{[]string{addonapi.CapBLEConnect}, false, addonapi.CodeUnavailable},
	} {
		r := newRig(t, func(dir string) Grant { g := scale(dir); g.Caps = c.caps; return g })
		if c.sink {
			r.s.SetBLE(&fakeBLE{s: r.s})
		}
		cl := r.dial()
		for op, err := range map[string]error{
			"connect":    cl.BLEConnect(ctx(t), scaleAddr),
			"disconnect": cl.BLEDisconnect(ctx(t)),
			"write":      cl.BLEWrite(ctx(t), "1a10", "1a11", []byte{1}, false),
			"subscribe":  cl.BLESubscribe(ctx(t), "1a10", "1a12"),
		} {
			if code(err) != c.want {
				t.Errorf("ble.%s with %v: %v, want %s", op, c.caps, err, c.want)
			}
		}
	}
}

// An add-on hears only of devices whose name its "ble" lists, once every BLESeenEvery for one device,
// and connects only to one it heard of in the last BLESeenFor.
func TestBLEOnlyWhatItListsAndHeardOf(t *testing.T) {
	r := newRig(t, scale)
	f := &fakeBLE{s: r.s}
	r.s.SetBLE(f)
	r.freeze()
	c := r.dial()

	if err := c.BLEConnect(ctx(t), scaleAddr); code(err) != addonapi.CodeNotFound {
		t.Fatalf("connecting to a device it was never told of: %v", err)
	}
	r.s.BLESeen(addonapi.BLESeen{Address: "AA:BB:CC:DD:EE:FF", Name: "Somebody's phone", RSSI: -50})
	r.s.BLESeen(addonapi.BLESeen{Address: scaleAddr, Name: "ES-SNG01", RSSI: -60, Random: true})
	e := nextEvent(t, c, addonapi.EventBLESeen)
	var seen addonapi.BLESeen
	if err := json.Unmarshal(e.Data, &seen); err != nil || seen.Address != scaleAddr || seen.Name != "ES-SNG01" {
		t.Fatalf("ble.seen = %s, %v", e.Data, err)
	}
	r.s.BLESeen(addonapi.BLESeen{Address: scaleAddr, Name: "ES-SNG01", RSSI: -61})
	noEvent(t, c, addonapi.EventBLESeen, 100*time.Millisecond)
	if err := c.BLEConnect(ctx(t), "AA:BB:CC:DD:EE:FF"); code(err) != addonapi.CodeNotFound {
		t.Errorf("connecting to a device it does not list: %v", err)
	}

	r.advance(addonapi.BLESeenFor + time.Second)
	if err := c.BLEConnect(ctx(t), scaleAddr); code(err) != addonapi.CodeNotFound {
		t.Errorf("connecting to a device seen too long ago: %v", err)
	}
	r.s.BLESeen(addonapi.BLESeen{Address: scaleAddr, Name: "ES-SNG01", RSSI: -60, Random: true})
	nextEvent(t, c, addonapi.EventBLESeen)
	if err := c.BLEConnect(ctx(t), scaleAddr); err != nil {
		t.Fatalf("connecting to a device it was just told of: %v", err)
	}
	var st addonapi.BLEState
	if err := json.Unmarshal(nextEvent(t, c, addonapi.EventBLEState).Data, &st); err != nil || !st.Connected || st.Address != scaleAddr {
		t.Fatalf("ble.state = %+v, %v", st, err)
	}
	f.mu.Lock()
	random := slices.Equal(f.randoms, []bool{true})
	f.mu.Unlock()
	if !random {
		t.Errorf("connected with random %v, want as it was seen", f.randoms)
	}
}

// One connection at a time; writes and subscriptions go to it, by 128-bit UUID, and notifications come
// back as ble.value, at most BLEValuesPerSecond a second. Disconnecting tells the add-on and frees it.
func TestBLEOneConnectionWritesAndValues(t *testing.T) {
	r := newRig(t, scale)
	f := &fakeBLE{s: r.s}
	r.s.SetBLE(f)
	r.freeze()
	c := r.dial()
	if err := c.BLEWrite(ctx(t), "1a10", "1a11", []byte{1}, false); code(err) != addonapi.CodeUnavailable {
		t.Errorf("a write with no connection: %v", err)
	}
	r.s.BLESeen(addonapi.BLESeen{Address: scaleAddr, Name: "ES-SNG01"})
	if err := c.BLEConnect(ctx(t), scaleAddr); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, c, addonapi.EventBLEState)
	if err := c.BLEConnect(ctx(t), scaleAddr); code(err) != addonapi.CodeBusy {
		t.Errorf("a second connection: %v", err)
	}
	tare := []byte{0x55, 0xAA, 0x97, 0x00, 0x01, 0x01, 0x98}
	if err := c.BLEWrite(ctx(t), "1A10", "1a11", tare, false); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct{ service, char string }{{"1a1", "1a11"}, {"1a10", "nope"}} {
		if err := c.BLEWrite(ctx(t), bad.service, bad.char, tare, false); code(err) != addonapi.CodeBadRequest {
			t.Errorf("a write to %v: %v", bad, err)
		}
	}
	if err := c.BLEWrite(ctx(t), "1a10", "1a11", make([]byte, addonapi.MaxBLEWrite+1), false); code(err) != addonapi.CodeBadRequest {
		t.Errorf("a write too long: %v", err)
	}
	if err := c.BLESubscribe(ctx(t), "1a10", "1a12"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	wrote := len(f.writes) == 1 && bytes.Equal(f.writes[0], tare)
	sub := f.subs[0]
	f.mu.Unlock()
	if !wrote || sub.Service != "00001a10-0000-1000-8000-00805f9b34fb" || sub.Characteristic != "00001a12-0000-1000-8000-00805f9b34fb" {
		t.Errorf("wrote %v, subscribed %+v", f.writes, sub)
	}

	for i := range addonapi.BLEValuesPerSecond + 5 {
		r.s.BLEValue("meals", addonapi.BLEValue{BLECharacteristic: sub, Data: []byte{byte(i)}})
	}
	got := 0
	for {
		select {
		case e := <-c.Events():
			if e.Event == addonapi.EventBLEValue {
				got++
			}
			continue
		case <-time.After(200 * time.Millisecond):
		}
		break
	}
	if got != addonapi.BLEValuesPerSecond {
		t.Errorf("%d values in a second, want %d", got, addonapi.BLEValuesPerSecond)
	}

	if err := c.BLEDisconnect(ctx(t)); err != nil {
		t.Fatal(err)
	}
	var st addonapi.BLEState
	if err := json.Unmarshal(nextEvent(t, c, addonapi.EventBLEState).Data, &st); err != nil || st.Connected || st.Why != addonapi.BLEWhyAddon {
		t.Errorf("after ble.disconnect: %+v, %v", st, err)
	}
	if f.disconnected() != 1 {
		t.Errorf("%d disconnects", f.disconnected())
	}
	r.s.BLESeen(addonapi.BLESeen{Address: scaleAddr, Name: "ES-SNG01"})
	if err := c.BLEConnect(ctx(t), scaleAddr); err != nil {
		t.Errorf("connecting again after a disconnect: %v", err)
	}
}

// A connection the device lost frees the add-on to make another; one it holds as its last connection
// to the API goes is ended.
func TestBLELostAndDropped(t *testing.T) {
	r := newRig(t, scale)
	f := &fakeBLE{s: r.s}
	r.s.SetBLE(f)
	c := r.dial()
	r.s.BLESeen(addonapi.BLESeen{Address: scaleAddr, Name: "ES-SNG01"})
	if err := c.BLEConnect(ctx(t), scaleAddr); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, c, addonapi.EventBLEState)
	r.s.BLEChanged("meals", addonapi.BLEState{Address: scaleAddr, Why: addonapi.BLEWhyLost})
	nextEvent(t, c, addonapi.EventBLEState)
	if err := c.BLEConnect(ctx(t), scaleAddr); err != nil {
		t.Fatalf("connecting again after the link was lost: %v", err)
	}
	nextEvent(t, c, addonapi.EventBLEState)
	c.Close()
	deadline := time.Now().Add(5 * time.Second)
	for f.disconnected() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if f.disconnected() != 1 {
		t.Errorf("the add-on's link was not ended as it went: %d", f.disconnected())
	}
}

// An add-on that goes while its connection is being asked for leaves none behind, and one asked for after
// that is not the one ended.
func TestBLEDroppedWhileConnecting(t *testing.T) {
	r := newRig(t, scale)
	f := &fakeBLE{s: r.s}
	dropped := make(chan struct{})
	var once sync.Once
	f.during = func() {
		once.Do(func() {
			r.s.mu.Lock()
			a := r.s.addons["meals"]
			r.s.mu.Unlock()
			go func() { defer close(dropped); r.s.bleDrop(a) }()
			time.Sleep(50 * time.Millisecond) // the drop is asked for by now, and waits
		})
	}
	r.s.SetBLE(f)
	c := r.dial()
	r.s.BLESeen(addonapi.BLESeen{Address: scaleAddr, Name: "ES-SNG01"})
	if err := c.BLEConnect(ctx(t), scaleAddr); err != nil {
		t.Fatal(err)
	}
	<-dropped
	if err := c.BLEConnect(ctx(t), scaleAddr); err != nil {
		t.Fatalf("connecting again: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if want := []string{"connect", "disconnect", "connect"}; !slices.Equal(f.order, want) {
		t.Errorf("the radio was asked to %v, want %v", f.order, want)
	}
}

// The names in "ble" are checked: printable, at most 29 bytes, each once, at most MaxBLENames.

func TestValidBLENames(t *testing.T) {
	for _, ok := range [][]string{nil, {"ES-SNG01"}, {"Flower care", "LYWSD03MMC"}} {
		if err := addonapi.ValidBLENames(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range [][]string{{""}, {" lead"}, {"a\x01b"}, {"same", "same"}, {"012345678901234567890123456789"},
		{"1", "2", "3", "4", "5", "6", "7", "8", "9"}} {
		if err := addonapi.ValidBLENames(bad); err == nil {
			t.Errorf("%q passed", bad)
		}
	}
}

// A device that keeps changing its address is told of BLENewBurst at once, then one every BLENewEvery,
// and the add-on keeps at most MaxBLESeen of them, the one seen longest ago dropped first.
func TestBLESeenKeepsFewAndNewSlowly(t *testing.T) {
	r := newRig(t, scale)
	r.s.SetBLE(&fakeBLE{s: r.s})
	r.freeze()
	c := r.dial()
	addr := func(i int) string { return fmt.Sprintf("D0:01:02:03:%02X:%02X", i>>8, i&0xff) }

	for i := range addonapi.BLENewBurst + 4 {
		r.s.BLESeen(addonapi.BLESeen{Address: addr(i), Name: "ES-SNG01", RSSI: -60})
	}
	for range addonapi.BLENewBurst {
		nextEvent(t, c, addonapi.EventBLESeen)
	}
	noEvent(t, c, addonapi.EventBLESeen, 100*time.Millisecond)

	// One new address a second from here on, past MaxBLESeen in all.
	for i := addonapi.BLENewBurst; i < addonapi.MaxBLESeen+10; i++ {
		r.advance(addonapi.BLENewEvery)
		r.s.BLESeen(addonapi.BLESeen{Address: addr(i), Name: "ES-SNG01", RSSI: -60})
		nextEvent(t, c, addonapi.EventBLESeen)
	}
	r.s.mu.Lock()
	var kept int
	for _, a := range r.s.addons {
		kept = len(a.ble.seen)
	}
	r.s.mu.Unlock()
	if kept != addonapi.MaxBLESeen {
		t.Errorf("%d devices kept, want %d", kept, addonapi.MaxBLESeen)
	}
	if err := c.BLEConnect(ctx(t), addr(0)); code(err) != addonapi.CodeNotFound {
		t.Errorf("connecting to the device seen longest ago, dropped: %v", err)
	}
	if err := c.BLEConnect(ctx(t), addr(addonapi.MaxBLESeen+9)); err != nil {
		t.Errorf("connecting to the device seen last: %v", err)
	}
}

// An add-on that keeps asking for connections past the limit is banned, and what it holds is dropped, as
// the ban closes its connections from inside the request that went too far.
func TestBLEConnectPastTheLimitIsBanned(t *testing.T) {
	was := strikeLimit.Swap(3)
	t.Cleanup(func() { strikeLimit.Store(was) })
	r := newRig(t, scale)
	f := &fakeBLE{s: r.s}
	r.s.SetBLE(f)
	r.freeze()
	c := r.dial()
	r.s.BLESeen(addonapi.BLESeen{Address: scaleAddr, Name: "ES-SNG01"})
	if err := c.BLEConnect(ctx(t), scaleAddr); err != nil {
		t.Fatal(err)
	}
	for range addonapi.BLEConnectBurst - 1 + 3 {
		_ = c.BLEConnect(ctx(t), scaleAddr)
	}
	if _, banned := r.s.Banned("meals"); !banned {
		t.Fatal("not banned")
	}
	deadline := time.Now().Add(5 * time.Second)
	for f.disconnected() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := f.disconnected(); n != 1 {
		t.Errorf("the radio was asked to disconnect %d times as the add-on was banned, want 1", n)
	}
}

// A connection asked for as the add-on went, answered only after its link was dropped, is refused:
// nothing would end it.
func TestBLEConnectAfterTheAddonWent(t *testing.T) {
	r := newRig(t, scale)
	f := &fakeBLE{s: r.s}
	r.s.SetBLE(f)
	c := r.dial()
	r.s.BLESeen(addonapi.BLESeen{Address: scaleAddr, Name: "ES-SNG01"})
	if err := c.BLEConnect(ctx(t), scaleAddr); err != nil {
		t.Fatal(err)
	}
	r.s.mu.Lock()
	a := r.s.addons["meals"]
	r.s.mu.Unlock()
	c.Close()
	deadline := time.Now().Add(5 * time.Second)
	for f.disconnected() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	_, err := r.s.bleOp(a, addonapi.Request{Op: addonapi.OpBLEConnect, Args: json.RawMessage(`{"address":"` + scaleAddr + `"}`)})
	if code(err) != addonapi.CodeUnavailable {
		t.Errorf("connecting for an add-on that went: %v, want %s", err, addonapi.CodeUnavailable)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if want := []string{"connect", "disconnect"}; !slices.Equal(f.order, want) {
		t.Errorf("the radio was asked to %v, want %v", f.order, want)
	}
}
