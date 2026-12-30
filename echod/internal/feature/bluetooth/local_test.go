package bluetooth

import (
	"context"
	"errors"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/ble"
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
