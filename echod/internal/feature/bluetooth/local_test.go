package bluetooth

import (
	"context"
	"errors"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/ble"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
)

func TestALocalLinkGetsItsDevicesValuesAndNotHomeAssistant(t *testing.T) {
	c, f, conn := newFakes()
	type got struct {
		handle uint16
		data   string
	}
	values := make(chan got, 4)
	lost := make(chan struct{}, 1)
	l, err := c.local(context.Background(), "c0:ff:ee:12:34:56", false,
		func(h uint16, d []byte) { values <- got{h, string(d)} },
		func() { lost <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	if !f.connected["C0:FF:EE:12:34:56"] {
		t.Fatalf("central not asked: %v", f.connected)
	}
	if h, ok := l.Handle("F00DCAFE-0000-4000-8000-000000000001", "f00dcafe-0000-4000-8000-000000000002"); !ok || h != 0x0d {
		t.Fatalf("handle %#x %v", h, ok)
	}
	if free := c.free(); free.Free != slots {
		t.Errorf("a local link took a slot of Home Assistant's: %v", free)
	}

	f.value("C0:FF:EE:12:34:56", 0x0d, []byte("hi"))
	if v := <-values; v.handle != 0x0d || v.data != "hi" {
		t.Errorf("value %+v", v)
	}
	select {
	case m := <-conn.got:
		t.Errorf("Home Assistant was sent %v", m)
	default:
	}

	// Home Assistant may not take the address while it is the device's own.
	r := connect(t, c, conn, testAddr)
	if r.Connected {
		t.Error("Home Assistant connected over a local link")
	}

	f.lost("C0:FF:EE:12:34:56")
	<-lost
	if _, err := c.local(context.Background(), "C0:FF:EE:12:34:56", false, nil, nil); err != nil {
		t.Errorf("connecting again after the device went: %v", err)
	}
}

func TestALocalLinkRefusesADeviceHomeAssistantHolds(t *testing.T) {
	c, _, conn := newFakes()
	if r := connect(t, c, conn, testAddr); !r.Connected {
		t.Fatalf("%v", r)
	}
	if _, err := c.local(context.Background(), "C0:FF:EE:12:34:56", false, nil, nil); err == nil {
		t.Error("connected locally over Home Assistant's link")
	}
}

func TestClosingALocalLinkDisconnectsWithoutTellingLost(t *testing.T) {
	c, f, _ := newFakes()
	called := false
	l, err := c.local(context.Background(), "C0:FF:EE:12:34:56", false, nil, func() { called = true })
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.connected["C0:FF:EE:12:34:56"] {
		t.Error("still connected")
	}
	f.lost("C0:FF:EE:12:34:56")
	if called {
		t.Error("lost told after Close")
	}
}

func TestWatchersHearTheRadioAndKeepItScanning(t *testing.T) {
	if watched() {
		t.Fatal("watched before anything watches")
	}
	heard := 0
	b := &Proxy{wanted: make(chan struct{}, 1)}
	stop := b.Watch(func(ble.Advertisement) { heard++ })
	if !watched() {
		t.Error("not watched")
	}
	tell(ble.Advertisement{})
	stop()
	stop()
	tell(ble.Advertisement{})
	if heard != 1 {
		t.Errorf("heard %d, want 1", heard)
	}
	if watched() {
		t.Error("still watched after stop")
	}
}

// While the radio is held (pairing, or something that needs the adapter itself), nothing connects for
// the device.
func TestNoLocalLinkWhileHeld(t *testing.T) {
	b := &Proxy{held: 1}
	if _, err := b.Connect(t.Context(), "12:34:56:78:9A:BC", false, nil, nil); !errors.Is(err, ErrHeld) {
		t.Fatalf("Connect while held: %v, want ErrHeld", err)
	}
}

// Closing a link the device dropped already leaves the newer connection to the same device alone.
func TestClosingALostLinkLeavesTheNewerOne(t *testing.T) {
	const address = "C0:FF:EE:12:34:56"
	c, f, _ := newFakes()
	told := 0
	old, err := c.local(context.Background(), address, false, nil, func() { told++ })
	if err != nil {
		t.Fatal(err)
	}
	f.lost(address)
	if told != 1 {
		t.Fatalf("lost told %d times, want once", told)
	}
	if _, err := c.local(context.Background(), address, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !f.connected[address] {
		t.Error("closing the lost link ended the newer connection")
	}
}

// droppy is a central whose device is lost during its connect calls, and only stays from the kept-th on.
type droppy struct {
	*fakeCentral
	calls, kept int
	fail        bool // the call the device is lost in fails too
}

func (d *droppy) Connect(ctx context.Context, a string, random bool) (int, error) {
	d.calls++
	if d.calls >= d.kept {
		return d.fakeCentral.Connect(ctx, a, random)
	}
	d.lost(a)
	if d.fail {
		return 0, errors.New("went")
	}
	return 247, nil
}

func (d *droppy) Services(a string) ([]bluez.Service, error) {
	if !d.connected[a] {
		return nil, errors.New("not connected")
	}
	return d.fakeCentral.Services(a)
}

// A device lost while it is being connected is Connect's error alone, or nothing when a later try holds.
func TestALinkLostWhileConnectingIsNotAlsoToldAsLost(t *testing.T) {
	const address = "C0:FF:EE:12:34:56"
	for _, l := range []struct {
		name string
		kept int
		fail bool
		ok   bool
	}{
		{"lost as the call succeeded", 99, false, false},
		{"lost in a try that failed, then connected", 2, true, true},
	} {
		t.Run(l.name, func(t *testing.T) {
			f := &fakeCentral{connected: map[string]bool{}}
			d := &droppy{fakeCentral: f, kept: l.kept, fail: l.fail}
			c := newConnections(func(v func(string, uint16, []byte), lost func(string)) (central, error) {
				f.value, f.lost = v, lost
				return d, nil
			})
			told := 0
			link, err := c.local(context.Background(), address, false, nil, func() { told++ })
			if (err == nil) != l.ok || told != 0 {
				t.Fatalf("err %v, lost told %d times", err, told)
			}
			if !l.ok {
				if len(c.locals) != 0 {
					t.Error("the address is still taken")
				}
				return
			}
			f.lost(address)
			if told != 1 {
				t.Errorf("lost told %d times once it was up, want once", told)
			}
			_ = link
		})
	}
}
