//go:build linux

package bluez

import (
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// fakeMedia is bluetoothd's Media1: it keeps the player registered with it and who owns it.
type fakeMedia struct {
	status chan string
	owner  chan dbus.Sender
}

func (m *fakeMedia) RegisterPlayer(from dbus.Sender, path dbus.ObjectPath, props map[string]dbus.Variant) *dbus.Error {
	s, _ := props[statusProperty].Value().(string)
	m.status <- string(path) + " " + s
	m.owner <- from
	return nil
}

func within[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("no %s", what)
		panic("unreachable")
	}
}

// The device's player is registered stopped, says a change of what it does once, takes what bluetoothd
// asks of it, and is registered again, as it is by then, when the adapter comes back (#1128).
func TestOfferPlayer(t *testing.T) {
	addr := privateBus(t)
	bt := connect(t, addr)
	if _, err := bt.RequestName(service, 0); err != nil {
		t.Fatal(err)
	}
	const adapter = dbus.ObjectPath("/org/bluez/hci0")
	m := &fakeMedia{status: make(chan string, 4), owner: make(chan dbus.Sender, 4)}
	if err := bt.Export(m, adapter, mediaIfc); err != nil {
		t.Fatal(err)
	}
	if err := bt.AddMatchSignal(dbus.WithMatchObjectPath(ourPlayerPath), dbus.WithMatchInterface(propsIfc)); err != nil {
		t.Fatal(err)
	}
	signals := make(chan *dbus.Signal, 8)
	bt.Signal(signals)

	a := &Adapter{conn: connect(t, addr), path: adapter}
	a.SetPlayback(PlaybackPlaying) // no player yet: nothing to say it of
	asked := make(chan string, 4)
	if err := a.OfferPlayer(func(method string) { asked <- method }); err != nil {
		t.Fatal(err)
	}
	if got := within(t, "registration", m.status); got != string(ourPlayerPath)+" Stopped" {
		t.Errorf("registered as %q", got)
	}
	owner := within(t, "owner", m.owner)

	a.SetPlayback(PlaybackPlaying)
	a.SetPlayback(PlaybackPlaying)
	a.SetPlayback(PlaybackPaused)
	for _, want := range []string{PlaybackPlaying, PlaybackPaused} {
		var got string
		for got == "" { // the bus's own signals come here too
			s := within(t, "change to "+want, signals)
			if s.Path == ourPlayerPath && len(s.Body) == 3 {
				got, _ = s.Body[1].(map[string]dbus.Variant)[statusProperty].Value().(string)
			}
		}
		if got != want {
			t.Errorf("said %s, want %s", got, want)
		}
	}

	if err := bt.Object(string(owner), ourPlayerPath).Call(mprisIfc+".Pause", 0).Err; err != nil {
		t.Fatal(err)
	}
	if got := within(t, "control", asked); got != "Pause" {
		t.Errorf("asked %q", got)
	}

	a.Returned.Emit(struct{}{})
	if got := within(t, "second registration", m.status); got != string(ourPlayerPath)+" Paused" {
		t.Errorf("registered again as %q", got)
	}
}
