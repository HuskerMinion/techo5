//go:build linux

package bluez

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

type fakeLink struct{ connects, disconnects atomic.Int32 }

func (f *fakeLink) Connect() *dbus.Error    { f.connects.Add(1); return nil }
func (f *fakeLink) Disconnect() *dbus.Error { f.disconnects.Add(1); return nil }

type fakeTree map[dbus.ObjectPath]map[string]map[string]dbus.Variant

func (f fakeTree) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	return f, nil
}

// bluetoothd says the services are resolved also when it dropped all of them. That connection is ended and
// reported as failed, so Home Assistant can try another proxy; one with services is kept, with its MTU.
func TestAConnectionWithoutServicesIsAFailedOne(t *testing.T) {
	const addr, path = "C0:FF:EE:12:34:56", dbus.ObjectPath("/org/bluez/hci0/dev_C0_FF_EE_12_34_56")
	svc, char := path+"/service0010", path+"/service0010/char0011"
	full := fakeTree{
		svc:  {gattServiceIfc: {"UUID": dbus.MakeVariant("0000aaaa-0000-1000-8000-00805f9b34fb")}},
		char: {gattCharIfc: {"UUID": dbus.MakeVariant("0000aaa1-0000-1000-8000-00805f9b34fb"), "Flags": dbus.MakeVariant([]string{"read"})}},
	}
	for name, tc := range map[string]struct {
		tree    fakeTree
		wantErr string
	}{
		"none":     {fakeTree{}, "no services were found"},
		"services": {full, ""},
	} {
		t.Run(name, func(t *testing.T) {
			bus := privateBus(t)
			daemon := connect(t, bus)
			dev := &fakeLink{}
			for _, err := range []error{
				daemon.Export(dev, path, deviceIfc),
				daemon.Export(tc.tree, "/", objMgrIfc),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := prop.Export(daemon, path, map[string]map[string]*prop.Prop{deviceIfc: {
				"Address": {Value: addr}, "Connected": {Value: true}, "ServicesResolved": {Value: true},
			}}); err != nil {
				t.Fatal(err)
			}
			if _, err := prop.Export(daemon, char, map[string]map[string]*prop.Prop{gattCharIfc: {"MTU": {Value: uint16(247)}}}); err != nil {
				t.Fatal(err)
			}
			if r, err := daemon.RequestName(service, dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
				t.Fatal(r, err)
			}
			c := &Central{conn: connect(t, bus), adapter: "/org/bluez/hci0", links: map[string]*link{}}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			mtu, err := c.Connect(ctx, addr, false)
			if tc.wantErr == "" {
				if err != nil || mtu != 247 || !c.Connected(addr) || dev.disconnects.Load() != 0 {
					t.Errorf("mtu %d, %v, connected %v, disconnected %d times", mtu, err, c.Connected(addr), dev.disconnects.Load())
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("connected: mtu %d, %v", mtu, err)
			}
			if c.Connected(addr) || dev.disconnects.Load() != 1 {
				t.Errorf("connected %v, disconnected %d times", c.Connected(addr), dev.disconnects.Load())
			}
		})
	}
}
