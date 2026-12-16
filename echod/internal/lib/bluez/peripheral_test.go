//go:build linux

package bluez

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

// privateBus starts a dbus-daemon of the test's own, or skips where there is none.
func privateBus(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("no dbus-daemon")
	}
	cmd := exec.Command(path, "--session", "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Skip("dbus-daemon will not start:", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(addr)
}

func connect(t *testing.T, addr string) *dbus.Conn {
	t.Helper()
	c, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// What bluetoothd does with a registered application, done by hand: read the objects through the
// ObjectManager, write and read a characteristic, and hear a value change as PropertiesChanged.
func TestPeripheralAsBluetoothdSeesIt(t *testing.T) {
	addr := privateBus(t)
	server := connect(t, addr)
	client := connect(t, addr)

	var written [][]byte
	got := make(chan []byte, 1)
	root := dbus.ObjectPath("/org/techo5/test")
	p := &Peripheral{
		conn:    server,
		root:    root,
		advert:  root + "/advert",
		objects: map[dbus.ObjectPath]map[string]map[string]*prop.Prop{},
		chars:   map[string]*charObj{},
		props:   map[dbus.ObjectPath]*prop.Properties{},
	}
	err := p.export("0000aaaa-0000-1000-8000-00805f9b34fb", []CharSpec{
		{UUID: "0000aaa1-0000-1000-8000-00805f9b34fb", Flags: []string{"read", "notify"}, Value: []byte("hello")},
		{UUID: "0000aaa2-0000-1000-8000-00805f9b34fb", Flags: []string{"write"}, Write: func(b []byte) {
			written = append(written, b)
			got <- b
		}},
	}, AdvertSpec{
		ServiceUUIDs: []string{"0000aaaa-0000-1000-8000-00805f9b34fb"},
		ServiceData:  map[string][]byte{"00004677-0000-1000-8000-00805f9b34fb": {2, 7, 0, 0, 0, 0}},
		LocalName:    "Kitchen",
	})
	if err != nil {
		t.Fatal(err)
	}
	name := server.Names()[0]

	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := client.Object(name, root).Call(objMgrIfc+".GetManagedObjects", 0).Store(&objs); err != nil {
		t.Fatal(err)
	}
	svc := objs[root+"/service0"][gattServiceIfc]
	if svc["UUID"].Value() != "0000aaaa-0000-1000-8000-00805f9b34fb" || svc["Primary"].Value() != true {
		t.Fatalf("service %v", svc)
	}
	c0 := objs[root+"/service0/char0"][gattCharIfc]
	if c0["Service"].Value() != root+"/service0" || !bytes.Equal(c0["Value"].Value().([]byte), []byte("hello")) {
		t.Fatalf("char0 %v", c0)
	}

	// Read, whole and from an offset.
	var b []byte
	if err := client.Object(name, root+"/service0/char0").Call(gattCharIfc+".ReadValue", 0, map[string]dbus.Variant{}).Store(&b); err != nil || string(b) != "hello" {
		t.Fatalf("read %q %v", b, err)
	}
	if err := client.Object(name, root+"/service0/char0").Call(gattCharIfc+".ReadValue", 0,
		map[string]dbus.Variant{"offset": dbus.MakeVariant(uint16(2))}).Store(&b); err != nil || string(b) != "llo" {
		t.Fatalf("read at offset %q %v", b, err)
	}

	// Write reaches the callback; a characteristic without one refuses.
	if err := client.Object(name, root+"/service0/char1").Call(gattCharIfc+".WriteValue", 0, []byte{1, 2, 3}, map[string]dbus.Variant{}).Err; err != nil {
		t.Fatal(err)
	}
	select {
	case w := <-got:
		if !bytes.Equal(w, []byte{1, 2, 3}) {
			t.Fatalf("written % x", w)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("write never arrived")
	}
	if err := client.Object(name, root+"/service0/char0").Call(gattCharIfc+".WriteValue", 0, []byte{9}, map[string]dbus.Variant{}).Err; err == nil {
		t.Fatal("a read-only characteristic took a write")
	}

	// Set is the notification: PropertiesChanged on the characteristic, and the new value read back.
	if err := client.AddMatchSignal(dbus.WithMatchInterface(propsIfc), dbus.WithMatchMember("PropertiesChanged")); err != nil {
		t.Fatal(err)
	}
	sigs := make(chan *dbus.Signal, 4)
	client.Signal(sigs)
	p.Set("0000AAA1-0000-1000-8000-00805f9b34fb", []byte("bye"))
	select {
	case s := <-sigs:
		changed := s.Body[1].(map[string]dbus.Variant)
		if s.Path != root+"/service0/char0" || string(changed["Value"].Value().([]byte)) != "bye" {
			t.Fatalf("signal %v %v", s.Path, changed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no PropertiesChanged")
	}
	if err := client.Object(name, root+"/service0/char0").Call(gattCharIfc+".ReadValue", 0, map[string]dbus.Variant{}).Store(&b); err != nil || string(b) != "bye" {
		t.Fatalf("read after set %q %v", b, err)
	}

	// The advertisement, as LEAdvertisingManager1 reads it.
	var all map[string]dbus.Variant
	if err := client.Object(name, p.advert).Call(propsIfc+".GetAll", 0, advertIfc).Store(&all); err != nil {
		t.Fatal(err)
	}
	if all["Type"].Value() != "peripheral" || all["LocalName"].Value() != "Kitchen" {
		t.Fatalf("advert %v", all)
	}
	if all["Discoverable"].Value() != true {
		t.Fatalf("advert Discoverable=%v, want true", all["Discoverable"])
	}
	if _, ok := all["MinInterval"]; ok {
		t.Fatalf("advert unexpectedly set MinInterval: %v", all["MinInterval"])
	}
	if _, ok := all["MaxInterval"]; ok {
		t.Fatalf("advert unexpectedly set MaxInterval: %v", all["MaxInterval"])
	}
	sd := all["ServiceData"].Value().(map[string]dbus.Variant)
	if !bytes.Equal(sd["00004677-0000-1000-8000-00805f9b34fb"].Value().([]byte), []byte{2, 7, 0, 0, 0, 0}) {
		t.Fatalf("service data %v", sd)
	}
	if len(written) != 1 {
		t.Fatalf("%d writes", len(written))
	}
}

// An adapter with LEAdvertisingManager1 is taken first; one without, as bluetoothd has it on a 3.18
// kernel, still serves the service and is reported as not advertising.
func TestPickAdapter(t *testing.T) {
	ifcs := func(names ...string) map[string]map[string]dbus.Variant {
		m := map[string]map[string]dbus.Variant{}
		for _, n := range names {
			m[n] = nil
		}
		return m
	}
	objs := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
		"/org/bluez/hci0": ifcs(adapterIfc, gattMgrIfc),
		"/org/bluez/hci2": ifcs(adapterIfc, gattMgrIfc, advertMgrIfc),
		"/org/bluez/hci1": ifcs(adapterIfc, gattMgrIfc, advertMgrIfc),
	}
	if got, adv, err := pickAdapter(objs); err != nil || got != "/org/bluez/hci1" || !adv {
		t.Fatalf("got %q %v %v, want hci1 advertising", got, adv, err)
	}

	old := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{"/org/bluez/hci0": ifcs(adapterIfc, gattMgrIfc)}
	if got, adv, err := pickAdapter(old); err != nil || got != "/org/bluez/hci0" || adv {
		t.Fatalf("no advertising manager: got %q %v %v", got, adv, err)
	}

	if _, _, err := pickAdapter(map[dbus.ObjectPath]map[string]map[string]dbus.Variant{"/org/bluez/hci0": ifcs(adapterIfc)}); err == nil {
		t.Fatal("an adapter without GATT was taken")
	}
}

// fakePairBluez is a minimal org.bluez D-Bus service on a private test bus for testing Peripheral,
// Adapter, AgentManager1, and ClearPairable end-to-end over D-Bus.
type fakePairBluez struct {
	conn        *dbus.Conn
	adapterPath dbus.ObjectPath

	mu                sync.Mutex
	props             map[string]dbus.Variant
	agents            map[dbus.ObjectPath]string // path -> capability
	defaultAgent      dbus.ObjectPath
	apps              map[dbus.ObjectPath]bool
	adverts           map[dbus.ObjectPath]bool
	devices           map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	removed           []dbus.ObjectPath
	failSetProp       string
	failSetCount      int // 0: always fail while failSetProp matches; >0: fail that many times
	failGetProp       string
	failGetCount      int // 0: always fail while failGetProp matches; >0: fail that many times
	failRegisterAgent bool
	failDefaultAgent  bool
	blockSetPropName  string
	blockSetProp      chan struct{}
	onSetProp         func(name string, val dbus.Variant)
	afterSetProp      func(name string, val dbus.Variant)
}

func startFakeBluez(t *testing.T, initialProps map[string]dbus.Variant) *fakePairBluez {
	t.Helper()
	addr := privateBus(t)
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", addr)
	conn := connect(t, addr)
	reply, err := conn.RequestName(service, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("request %s: reply=%v err=%v", service, reply, err)
	}
	props := map[string]dbus.Variant{
		"Address":             dbus.MakeVariant("AA:BB:CC:DD:EE:FF"),
		"Powered":             dbus.MakeVariant(true),
		"Pairable":            dbus.MakeVariant(false),
		"PairableTimeout":     dbus.MakeVariant(uint32(180)),
		"Discoverable":        dbus.MakeVariant(false),
		"DiscoverableTimeout": dbus.MakeVariant(uint32(180)),
	}
	for k, v := range initialProps {
		props[k] = v
	}
	f := &fakePairBluez{
		conn:        conn,
		adapterPath: "/org/bluez/hci0",
		props:       props,
		agents:      map[dbus.ObjectPath]string{},
		apps:        map[dbus.ObjectPath]bool{},
		adverts:     map[dbus.ObjectPath]bool{},
		devices:     map[dbus.ObjectPath]map[string]map[string]dbus.Variant{},
	}
	if err := conn.Export(fakeObjMgr{f}, "/", objMgrIfc); err != nil {
		t.Fatal(err)
	}
	if err := conn.Export(fakeAgentMgr{f}, "/org/bluez", agentMgrIfc); err != nil {
		t.Fatal(err)
	}
	if err := conn.Export(fakeProps{f}, f.adapterPath, propsIfc); err != nil {
		t.Fatal(err)
	}
	if err := conn.Export(fakeImprovAdapter{f}, f.adapterPath, adapterIfc); err != nil {
		t.Fatal(err)
	}
	if err := conn.Export(fakeGattMgr{f}, f.adapterPath, gattMgrIfc); err != nil {
		t.Fatal(err)
	}
	if err := conn.Export(fakeAdvertMgr{f}, f.adapterPath, advertMgrIfc); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fakePairBluez) addDevice(t *testing.T, path dbus.ObjectPath, ifcs map[string]map[string]dbus.Variant) {
	t.Helper()
	cp := map[string]map[string]dbus.Variant{}
	for ifc, props := range ifcs {
		m := map[string]dbus.Variant{}
		for k, v := range props {
			m[k] = v
		}
		cp[ifc] = m
	}
	f.mu.Lock()
	f.devices[path] = cp
	f.mu.Unlock()
	if err := f.conn.Export(fakeDevProps{f: f, path: path}, path, propsIfc); err != nil {
		t.Fatal(err)
	}
}

func (f *fakePairBluez) removedDevices() []dbus.ObjectPath {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]dbus.ObjectPath(nil), f.removed...)
}

func (f *fakePairBluez) propBool(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.props[name]
	if !ok {
		return false
	}
	b, _ := v.Value().(bool)
	return b
}

func (f *fakePairBluez) propUint32(name string) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.props[name]
	if !ok {
		return 0
	}
	n, _ := v.Value().(uint32)
	return n
}

func (f *fakePairBluez) setProp(name string, v any) {
	f.mu.Lock()
	f.props[name] = dbus.MakeVariant(v)
	f.mu.Unlock()
}

type fakeObjMgr struct{ f *fakePairBluez }

func (m fakeObjMgr) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	ap := map[string]dbus.Variant{}
	for k, v := range m.f.props {
		ap[k] = v
	}
	out := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
		m.f.adapterPath: {
			adapterIfc:   ap,
			gattMgrIfc:   {},
			advertMgrIfc: {},
		},
	}
	for path, ifcs := range m.f.devices {
		devIfcs := map[string]map[string]dbus.Variant{}
		for ifc, props := range ifcs {
			pm := map[string]dbus.Variant{}
			for k, v := range props {
				pm[k] = v
			}
			devIfcs[ifc] = pm
		}
		out[path] = devIfcs
	}
	return out, nil
}

type fakeImprovAdapter struct{ f *fakePairBluez }

func (a fakeImprovAdapter) RemoveDevice(path dbus.ObjectPath) *dbus.Error {
	a.f.mu.Lock()
	_, ok := a.f.devices[path]
	if ok {
		delete(a.f.devices, path)
		a.f.removed = append(a.f.removed, path)
	}
	a.f.mu.Unlock()
	if !ok {
		return dbus.NewError("org.bluez.Error.DoesNotExist", []any{"Does Not Exist"})
	}
	_ = a.f.conn.Export(nil, path, propsIfc)
	return nil
}

type fakeDevProps struct {
	f    *fakePairBluez
	path dbus.ObjectPath
}

func (p fakeDevProps) Get(ifc, name string) (dbus.Variant, *dbus.Error) {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	ifcs, ok := p.f.devices[p.path]
	if !ok {
		return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownObject", nil)
	}
	props, ok := ifcs[ifc]
	if !ok {
		return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownInterface", nil)
	}
	v, ok := props[name]
	if !ok {
		return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{"unknown property " + name})
	}
	return v, nil
}

func (p fakeDevProps) GetAll(ifc string) (map[string]dbus.Variant, *dbus.Error) {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	ifcs, ok := p.f.devices[p.path]
	if !ok {
		return nil, dbus.NewError("org.freedesktop.DBus.Error.UnknownObject", nil)
	}
	props, ok := ifcs[ifc]
	if !ok {
		return nil, dbus.NewError("org.freedesktop.DBus.Error.UnknownInterface", nil)
	}
	out := map[string]dbus.Variant{}
	for k, v := range props {
		out[k] = v
	}
	return out, nil
}

func (p fakeDevProps) Set(ifc, name string, val dbus.Variant) *dbus.Error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	ifcs, ok := p.f.devices[p.path]
	if !ok {
		return dbus.NewError("org.freedesktop.DBus.Error.UnknownObject", nil)
	}
	props, ok := ifcs[ifc]
	if !ok {
		return dbus.NewError("org.freedesktop.DBus.Error.UnknownInterface", nil)
	}
	props[name] = val
	return nil
}

type fakeProps struct{ f *fakePairBluez }

func (p fakeProps) Get(ifc, name string) (dbus.Variant, *dbus.Error) {
	if ifc != adapterIfc {
		return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownInterface", nil)
	}
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	if p.f.failGetProp == name {
		if p.f.failGetCount == 0 {
			return dbus.Variant{}, dbus.NewError("org.bluez.Error.Failed", []any{"injected get failure on " + name})
		}
		p.f.failGetCount--
		if p.f.failGetCount == 0 {
			p.f.failGetProp = ""
		}
		return dbus.Variant{}, dbus.NewError("org.bluez.Error.Failed", []any{"injected get failure on " + name})
	}
	v, ok := p.f.props[name]
	if !ok {
		return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{"unknown property " + name})
	}
	return v, nil
}

func (p fakeProps) Set(ifc, name string, val dbus.Variant) *dbus.Error {
	if ifc != adapterIfc {
		return dbus.NewError("org.freedesktop.DBus.Error.UnknownInterface", nil)
	}
	p.f.mu.Lock()
	var blockCh chan struct{}
	if p.f.blockSetPropName == name {
		blockCh = p.f.blockSetProp
	}
	cb := p.f.onSetProp
	p.f.mu.Unlock()

	if blockCh != nil {
		<-blockCh
	}
	if cb != nil {
		cb(name, val)
	}

	p.f.mu.Lock()
	if p.f.failSetProp == name {
		if p.f.failSetCount == 0 {
			p.f.mu.Unlock()
			return dbus.NewError("org.bluez.Error.Failed", []any{"injected failure on " + name})
		}
		p.f.failSetCount--
		if p.f.failSetCount == 0 {
			p.f.failSetProp = ""
		}
		p.f.mu.Unlock()
		return dbus.NewError("org.bluez.Error.Failed", []any{"injected failure on " + name})
	}
	p.f.props[name] = val
	after := p.f.afterSetProp
	p.f.mu.Unlock()
	if after != nil {
		after(name, val)
	}
	return nil
}

func (p fakeProps) GetAll(ifc string) (map[string]dbus.Variant, *dbus.Error) {
	if ifc != adapterIfc {
		return nil, dbus.NewError("org.freedesktop.DBus.Error.UnknownInterface", nil)
	}
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	out := map[string]dbus.Variant{}
	for k, v := range p.f.props {
		out[k] = v
	}
	return out, nil
}

type fakeAgentMgr struct{ f *fakePairBluez }

func (m fakeAgentMgr) RegisterAgent(path dbus.ObjectPath, capability string) *dbus.Error {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	if m.f.failRegisterAgent {
		return dbus.NewError("org.bluez.Error.Failed", []any{"injected register agent failure"})
	}
	if _, exists := m.f.agents[path]; exists {
		return dbus.NewError("org.bluez.Error.AlreadyExists", []any{"Already Exists"})
	}
	m.f.agents[path] = capability
	return nil
}

func (m fakeAgentMgr) RequestDefaultAgent(path dbus.ObjectPath) *dbus.Error {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	if m.f.failDefaultAgent {
		return dbus.NewError("org.bluez.Error.Failed", []any{"injected default agent failure"})
	}
	if _, exists := m.f.agents[path]; !exists {
		return dbus.NewError("org.bluez.Error.DoesNotExist", []any{"Does Not Exist"})
	}
	m.f.defaultAgent = path
	return nil
}

func (m fakeAgentMgr) UnregisterAgent(path dbus.ObjectPath) *dbus.Error {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	if _, exists := m.f.agents[path]; !exists {
		return dbus.NewError("org.bluez.Error.DoesNotExist", []any{"Does Not Exist"})
	}
	delete(m.f.agents, path)
	if m.f.defaultAgent == path {
		m.f.defaultAgent = ""
	}
	return nil
}

type fakeGattMgr struct{ f *fakePairBluez }

func (m fakeGattMgr) RegisterApplication(app dbus.ObjectPath, _ map[string]dbus.Variant) *dbus.Error {
	m.f.mu.Lock()
	m.f.apps[app] = true
	m.f.mu.Unlock()
	return nil
}

func (m fakeGattMgr) UnregisterApplication(app dbus.ObjectPath) *dbus.Error {
	m.f.mu.Lock()
	delete(m.f.apps, app)
	m.f.mu.Unlock()
	return nil
}

type fakeAdvertMgr struct{ f *fakePairBluez }

func (m fakeAdvertMgr) RegisterAdvertisement(ad dbus.ObjectPath, _ map[string]dbus.Variant) *dbus.Error {
	m.f.mu.Lock()
	m.f.adverts[ad] = true
	m.f.mu.Unlock()
	return nil
}

func (m fakeAdvertMgr) UnregisterAdvertisement(ad dbus.ObjectPath) *dbus.Error {
	m.f.mu.Lock()
	delete(m.f.adverts, ad)
	m.f.mu.Unlock()
	return nil
}

func testOpenPeripheral(t *testing.T, root dbus.ObjectPath) *Peripheral {
	t.Helper()
	p, err := OpenPeripheral(root, "0000aaaa-0000-1000-8000-00805f9b34fb", []CharSpec{
		{UUID: "0000aaa1-0000-1000-8000-00805f9b34fb", Flags: []string{"read", "notify"}, Value: []byte{1}},
	}, AdvertSpec{
		ServiceUUIDs: []string{"0000aaaa-0000-1000-8000-00805f9b34fb"},
		LocalName:    "Echo Dot",
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func testAgentPath(p *Peripheral) dbus.ObjectPath {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.agent
}

// EnablePairing registers a NoInputNoOutput default agent and turns Pairable on (without making
// the adapter Discoverable); Close turns Pairable off again, restores PairableTimeout, and
// unregisters the agent.
func TestPeripheralEnablePairingLifecycle(t *testing.T) {
	f := startFakeBluez(t, nil)
	root := dbus.ObjectPath("/org/techo5/improv")
	p := testOpenPeripheral(t, root)
	defer p.Close()

	// Merely opening a Peripheral does not register an agent or make the adapter pairable.
	f.mu.Lock()
	agentCount := len(f.agents)
	f.mu.Unlock()
	if agentCount != 0 || f.propBool("Pairable") {
		t.Fatalf("before EnablePairing: agents=%d pairable=%v", agentCount, f.propBool("Pairable"))
	}

	if err := p.EnablePairing(); err != nil {
		t.Fatalf("EnablePairing: %v", err)
	}
	wantAgent := testAgentPath(p)
	if !strings.HasPrefix(string(wantAgent), string(root)+"/agent") {
		t.Fatalf("unexpected peripheral agent path %q", wantAgent)
	}
	f.mu.Lock()
	capGot := f.agents[wantAgent]
	defGot := f.defaultAgent
	f.mu.Unlock()
	if capGot != "NoInputNoOutput" || defGot != wantAgent {
		t.Fatalf("agent cap=%q default=%q, want NoInputNoOutput %q", capGot, defGot, wantAgent)
	}
	if !f.propBool("Pairable") || f.propUint32("PairableTimeout") != peripheralPairableTimeout || f.propBool("Discoverable") {
		t.Fatalf("adapter props: pairable=%v timeout=%d discoverable=%v",
			f.propBool("Pairable"), f.propUint32("PairableTimeout"), f.propBool("Discoverable"))
	}

	// Exercise the exported Agent1 methods over the real bus with an LE peer.
	peer := dbus.ObjectPath("/org/bluez/hci0/dev_11_22_33_44_55_66")
	f.addDevice(t, peer, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":     dbus.MakeVariant("11:22:33:44:55:66"),
			"AddressType": dbus.MakeVariant("random"),
		},
	})
	agObj := f.conn.Object(p.conn.Names()[0], wantAgent)
	if err := agObj.Call(agentIfc+".RequestAuthorization", 0, peer).Err; err != nil {
		t.Fatalf("RequestAuthorization refused for LE peer: %v", err)
	}
	if err := agObj.Call(agentIfc+".RequestConfirmation", 0, peer, uint32(0)).Err; err != nil {
		t.Fatalf("RequestConfirmation(0) refused for LE peer: %v", err)
	}
	if err := agObj.Call(agentIfc+".RequestConfirmation", 0, peer, uint32(123456)).Err; err == nil {
		t.Fatal("RequestConfirmation(123456) accepted on NoInputNoOutput agent")
	}
	if err := agObj.Call(agentIfc+".Release", 0).Err; err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := agObj.Call(agentIfc+".Cancel", 0).Err; err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	var pin string
	if err := agObj.Call(agentIfc+".RequestPinCode", 0, peer).Store(&pin); err == nil {
		t.Fatal("RequestPinCode accepted on NoInputNoOutput agent")
	}
	if err := agObj.Call(agentIfc+".DisplayPinCode", 0, peer, "0000").Err; err == nil {
		t.Fatal("DisplayPinCode accepted on NoInputNoOutput agent")
	}
	var pk uint32
	if err := agObj.Call(agentIfc+".RequestPasskey", 0, peer).Store(&pk); err == nil {
		t.Fatal("RequestPasskey accepted on NoInputNoOutput agent")
	}
	if err := agObj.Call(agentIfc+".DisplayPasskey", 0, peer, uint32(123456), uint16(0)).Err; err == nil {
		t.Fatal("DisplayPasskey accepted on NoInputNoOutput agent")
	}
	if err := agObj.Call(agentIfc+".AuthorizeService", 0, peer, AudioSink).Err; err == nil {
		t.Fatal("AuthorizeService accepted on peripheral agent")
	}

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if f.propBool("Pairable") || f.propBool("Discoverable") || f.propUint32("PairableTimeout") != defaultPairableTimeout {
		t.Fatalf("after Close: pairable=%v discoverable=%v timeout=%d",
			f.propBool("Pairable"), f.propBool("Discoverable"), f.propUint32("PairableTimeout"))
	}
	f.mu.Lock()
	_, stillReg := f.agents[wantAgent]
	defAfter := f.defaultAgent
	appsLeft := len(f.apps)
	advsLeft := len(f.adverts)
	f.mu.Unlock()
	if stillReg || defAfter != "" || appsLeft != 0 || advsLeft != 0 {
		t.Fatalf("after Close: stillReg=%v default=%q apps=%d advs=%d", stillReg, defAfter, appsLeft, advsLeft)
	}
}

// Peripheral pairing coordinates with an active btaudio Adapter: refuses AuthorizeService during
// the Improv window, resists Adapter.Pairing(false) clearing Pairable mid-window, restores
// /org/techo5/agent (with intact audio profile authorization) on Close, reclaims /org/techo5/agent
// when btaudio enters Discoverable pairing mode, and leaves Pairable on while Discoverable is active.
func TestPeripheralPairingCoordinatesWithAdapter(t *testing.T) {
	f := startFakeBluez(t, nil)
	a, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()
	if err := a.RegisterAgent(func() bool { return false }, nil, nil); err != nil {
		t.Fatalf("RegisterAgent: %v", err)
	}

	root := dbus.ObjectPath("/org/techo5/improv")
	p := testOpenPeripheral(t, root)
	defer p.Close()
	if err := p.EnablePairing(); err != nil {
		t.Fatalf("EnablePairing: %v", err)
	}

	// During the Improv window, justWorksAgent refuses AuthorizeService unconditionally (even audio).
	peer := dbus.ObjectPath("/org/bluez/hci0/dev_11_22_33_44_55_66")
	agObj := f.conn.Object(p.conn.Names()[0], testAgentPath(p))
	if err := agObj.Call(agentIfc+".AuthorizeService", 0, peer, AudioSink).Err; err == nil {
		t.Fatal("AuthorizeService(AudioSink) accepted on peripheral agent during Improv window")
	}
	if err := agObj.Call(agentIfc+".AuthorizeService", 0, peer, HIDClassic).Err; err == nil {
		t.Fatal("AuthorizeService(HIDClassic) accepted on peripheral agent")
	}

	// btaudio.open() calling Pairing(false) during an Improv window must not clear Pairable.
	if err := a.Pairing(false); err != nil {
		t.Fatalf("Adapter.Pairing(false): %v", err)
	}
	if !f.propBool("Pairable") || f.propBool("Discoverable") {
		t.Fatalf("after Adapter.Pairing(false) mid-window: pairable=%v discoverable=%v",
			f.propBool("Pairable"), f.propBool("Discoverable"))
	}

	// Closing the peripheral turns Pairable off, restores /org/techo5/agent as default, and keeps
	// btaudio's audio authorization behavior intact outside the window.
	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if f.propBool("Pairable") {
		t.Fatal("Pairable stayed true after Peripheral.Close")
	}
	f.mu.Lock()
	defAfter := f.defaultAgent
	f.mu.Unlock()
	if defAfter != agentPath {
		t.Fatalf("default agent after Close = %q, want %q", defAfter, agentPath)
	}
	btAgObj := f.conn.Object(a.conn.Names()[0], agentPath)
	if err := btAgObj.Call(agentIfc+".AuthorizeService", 0, peer, AudioSink).Err; err != nil {
		t.Fatalf("btaudio AuthorizeService(AudioSink) refused outside Improv window: %v", err)
	}
	if err := btAgObj.Call(agentIfc+".AuthorizeService", 0, peer, HIDClassic).Err; err == nil {
		t.Fatal("btaudio AuthorizeService(HIDClassic) accepted for unapproved device")
	}

	// If btaudio pairing mode (Discoverable) starts during Improv, btaudio reclaims /org/techo5/agent
	// and Pairable stays on when Improv closes.
	p2 := testOpenPeripheral(t, root)
	defer p2.Close()
	if err := p2.EnablePairing(); err != nil {
		t.Fatalf("p2.EnablePairing: %v", err)
	}
	if err := a.Pairing(true); err != nil {
		t.Fatalf("Adapter.Pairing(true): %v", err)
	}
	f.mu.Lock()
	defWhileDisc := f.defaultAgent
	f.mu.Unlock()
	if defWhileDisc != agentPath {
		t.Fatalf("default agent while Discoverable = %q, want %q", defWhileDisc, agentPath)
	}
	if err := p2.Close(); err != nil {
		t.Fatalf("p2.Close: %v", err)
	}
	if !f.propBool("Pairable") || !f.propBool("Discoverable") {
		t.Fatalf("Discoverable pairing mode lost Pairable on Peripheral.Close: pairable=%v discoverable=%v",
			f.propBool("Pairable"), f.propBool("Discoverable"))
	}
	f.mu.Lock()
	defAfter2 := f.defaultAgent
	f.mu.Unlock()
	if defAfter2 != agentPath {
		t.Fatalf("default agent after p2.Close = %q, want %q", defAfter2, agentPath)
	}
	if err := a.Pairing(false); err != nil {
		t.Fatalf("Adapter.Pairing(false) after p2.Close: %v", err)
	}
	if f.propBool("Pairable") || f.propBool("Discoverable") || f.propUint32("PairableTimeout") != defaultPairableTimeout {
		t.Fatalf("after Adapter.Pairing(false): pairable=%v discoverable=%v timeout=%d",
			f.propBool("Pairable"), f.propBool("Discoverable"), f.propUint32("PairableTimeout"))
	}
	// The reverse order: owner pairing starts and ends while a window stays open. The window gets
	// its own bounded timeout back and its agent as default; closing it then ends Pairable.
	p3 := testOpenPeripheral(t, root)
	defer p3.Close()
	if err := p3.EnablePairing(); err != nil {
		t.Fatalf("p3.EnablePairing: %v", err)
	}
	if err := a.Pairing(true); err != nil {
		t.Fatalf("Adapter.Pairing(true) in p3's window: %v", err)
	}
	if got := f.propUint32("PairableTimeout"); got != 0 {
		t.Fatalf("PairableTimeout during owner pairing = %d, want 0", got)
	}
	if err := a.Pairing(false); err != nil {
		t.Fatalf("Adapter.Pairing(false) in p3's window: %v", err)
	}
	if !f.propBool("Pairable") || f.propUint32("PairableTimeout") != peripheralPairableTimeout {
		t.Fatalf("window after owner pairing ended: pairable=%v timeout=%d, want true and %d",
			f.propBool("Pairable"), f.propUint32("PairableTimeout"), peripheralPairableTimeout)
	}
	f.mu.Lock()
	defP3 := f.defaultAgent
	f.mu.Unlock()
	if defP3 != testAgentPath(p3) {
		t.Fatalf("default agent after owner pairing ended in a window = %q, want the window's %q", defP3, testAgentPath(p3))
	}
	if err := p3.Close(); err != nil {
		t.Fatalf("p3.Close: %v", err)
	}
	if f.propBool("Pairable") || f.propUint32("PairableTimeout") != defaultPairableTimeout {
		t.Fatalf("after p3.Close: pairable=%v timeout=%d", f.propBool("Pairable"), f.propUint32("PairableTimeout"))
	}
}

// If enabling Pairable fails midway, PairableTimeout is restored, no peripheral agent is left
// registered, and any prior default agent remains active.
func TestPeripheralEnablePairingRollbackOnFailure(t *testing.T) {
	f := startFakeBluez(t, nil)
	a, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()
	if err := a.RegisterAgent(func() bool { return false }, nil, nil); err != nil {
		t.Fatalf("RegisterAgent: %v", err)
	}

	f.mu.Lock()
	f.failSetProp = "Pairable"
	f.mu.Unlock()

	root := dbus.ObjectPath("/org/techo5/improv")
	p := testOpenPeripheral(t, root)
	defer p.Close()
	if err := p.EnablePairing(); err == nil {
		t.Fatal("EnablePairing succeeded despite injected Pairable failure")
	}
	f.mu.Lock()
	agentCount := len(f.agents)
	defGot := f.defaultAgent
	f.mu.Unlock()
	if agentCount != 1 || defGot != agentPath || f.propBool("Pairable") || f.propUint32("PairableTimeout") != defaultPairableTimeout {
		t.Fatalf("after rollback: agents=%d default=%q pairable=%v timeout=%d",
			agentCount, defGot, f.propBool("Pairable"), f.propUint32("PairableTimeout"))
	}
}

// ClearPairable clears leftover Pairable state and restores PairableTimeout after a crash, leaves
// active Discoverable pairing mode alone, and returns ErrPairingActive when an in-process pairing
// window holds Pairable.
func TestClearPairableOnStartup(t *testing.T) {
	f := startFakeBluez(t, map[string]dbus.Variant{
		"Pairable":        dbus.MakeVariant(true),
		"PairableTimeout": dbus.MakeVariant(uint32(0)),
		"Discoverable":    dbus.MakeVariant(false),
	})

	if err := ClearPairable(context.Background()); err != nil {
		t.Fatalf("ClearPairable: %v", err)
	}
	if f.propBool("Pairable") || f.propUint32("PairableTimeout") != defaultPairableTimeout {
		t.Fatalf("after ClearPairable: pairable=%v timeout=%d", f.propBool("Pairable"), f.propUint32("PairableTimeout"))
	}

	// Repairs a leftover PairableTimeout=0 even if Pairable is already false.
	f.setProp("PairableTimeout", uint32(0))
	if err := ClearPairable(context.Background()); err != nil {
		t.Fatalf("ClearPairable timeout repair: %v", err)
	}
	if f.propUint32("PairableTimeout") != defaultPairableTimeout {
		t.Fatalf("PairableTimeout = %d, want %d", f.propUint32("PairableTimeout"), defaultPairableTimeout)
	}

	// Active Discoverable (btaudio pairing mode) is preserved.
	f.setProp("Pairable", true)
	f.setProp("Discoverable", true)
	if err := ClearPairable(context.Background()); err != nil {
		t.Fatalf("ClearPairable while Discoverable: %v", err)
	}
	if !f.propBool("Pairable") {
		t.Fatal("ClearPairable cleared Pairable during Discoverable pairing mode")
	}

	// Active Peripheral pairing window is preserved and reports ErrPairingActive so callers retry.
	f.setProp("Discoverable", false)
	f.setProp("Pairable", false)
	p := testOpenPeripheral(t, "/org/techo5/improv")
	defer p.Close()
	if err := p.EnablePairing(); err != nil {
		t.Fatalf("EnablePairing: %v", err)
	}
	if err := ClearPairable(context.Background()); !errors.Is(err, ErrPairingActive) {
		t.Fatalf("ClearPairable while Peripheral active = %v, want ErrPairingActive", err)
	}
	if !f.propBool("Pairable") {
		t.Fatal("ClearPairable cleared Pairable during active Peripheral pairing window")
	}
}

// If btaudio opens and registers its agent while an Improv peripheral window is already active,
// it must not steal the default agent or clear Pairable; once the peripheral closes, btaudio's
// agent is promoted to default.
func TestAdapterRegisterAgentDuringPeripheralWindow(t *testing.T) {
	f := startFakeBluez(t, nil)
	root := dbus.ObjectPath("/org/techo5/improv")
	p := testOpenPeripheral(t, root)
	defer p.Close()
	if err := p.EnablePairing(); err != nil {
		t.Fatalf("EnablePairing: %v", err)
	}
	wantAgent := testAgentPath(p)

	a, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()
	if err := a.RegisterAgent(func() bool { return false }, nil, nil); err != nil {
		t.Fatalf("RegisterAgent: %v", err)
	}
	if err := a.Pairing(false); err != nil {
		t.Fatalf("Pairing(false): %v", err)
	}

	f.mu.Lock()
	defDuring := f.defaultAgent
	f.mu.Unlock()
	if defDuring != wantAgent || !f.propBool("Pairable") {
		t.Fatalf("during window after btaudio open: default=%q want=%q pairable=%v", defDuring, wantAgent, f.propBool("Pairable"))
	}

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	f.mu.Lock()
	defAfter := f.defaultAgent
	f.mu.Unlock()
	if defAfter != agentPath || f.propBool("Pairable") {
		t.Fatalf("after Peripheral.Close: default=%q pairable=%v", defAfter, f.propBool("Pairable"))
	}
}

// H1: During the Improv window, justWorksAgent accepts only LE peers (rejecting BR/EDR by bearer
// interface or Device1 Class/LegacyPairing/UUIDs and failing closed on unknown devices), refuses
// AuthorizeService unconditionally, and DisablePairing removes any non-LE device bonded during the
// window while keeping pre-existing bonds, LE bonds, and btaudio-approved pairings.
func TestPeripheralJustWorksLEOnlyAndBREDRCleanup(t *testing.T) {
	f := startFakeBluez(t, nil)

	preSpeaker := dbus.ObjectPath("/org/bluez/hci0/dev_AA_00_00_00_00_01")
	f.addDevice(t, preSpeaker, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":     dbus.MakeVariant("AA:00:00:00:00:01"),
			"AddressType": dbus.MakeVariant("public"),
			"Class":       dbus.MakeVariant(uint32(0x240404)),
			"Paired":      dbus.MakeVariant(true),
			"Bonded":      dbus.MakeVariant(true),
		},
	})

	a, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()
	if err := a.RegisterAgent(func() bool { return false }, nil, nil); err != nil {
		t.Fatalf("RegisterAgent: %v", err)
	}

	p := testOpenPeripheral(t, "/org/techo5/improv")
	defer p.Close()
	if err := p.EnablePairing(); err != nil {
		t.Fatalf("EnablePairing: %v", err)
	}
	agObj := f.conn.Object(p.conn.Names()[0], testAgentPath(p))

	// Register test devices covering both non-experimental Device1 and experimental Bearer.*1.
	leRandom := dbus.ObjectPath("/org/bluez/hci0/dev_10_00_00_00_00_01")
	f.addDevice(t, leRandom, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":     dbus.MakeVariant("10:00:00:00:00:01"),
			"AddressType": dbus.MakeVariant("random"),
		},
	})
	lePublic := dbus.ObjectPath("/org/bluez/hci0/dev_10_00_00_00_00_02")
	f.addDevice(t, lePublic, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":     dbus.MakeVariant("10:00:00:00:00:02"),
			"AddressType": dbus.MakeVariant("public"),
			"UUIDs":       dbus.MakeVariant([]string{"00001800-0000-1000-8000-00805f9b34fb", "00467768-6228-2272-4663-277478268000"}),
		},
	})
	bredrClass := dbus.ObjectPath("/org/bluez/hci0/dev_20_00_00_00_00_01")
	f.addDevice(t, bredrClass, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":     dbus.MakeVariant("20:00:00:00:00:01"),
			"AddressType": dbus.MakeVariant("public"),
			"Class":       dbus.MakeVariant(uint32(0x5a020c)),
		},
	})
	bredrUUID := dbus.ObjectPath("/org/bluez/hci0/dev_20_00_00_00_00_02")
	f.addDevice(t, bredrUUID, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":     dbus.MakeVariant("20:00:00:00:00:02"),
			"AddressType": dbus.MakeVariant("public"),
			"UUIDs":       dbus.MakeVariant([]string{AudioSink}),
		},
	})
	bredrLegacy := dbus.ObjectPath("/org/bluez/hci0/dev_20_00_00_00_00_03")
	f.addDevice(t, bredrLegacy, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":       dbus.MakeVariant("20:00:00:00:00:03"),
			"AddressType":   dbus.MakeVariant("public"),
			"LegacyPairing": dbus.MakeVariant(true),
		},
	})
	dualBREDR := dbus.ObjectPath("/org/bluez/hci0/dev_30_00_00_00_00_01")
	f.addDevice(t, dualBREDR, map[string]map[string]dbus.Variant{
		deviceIfc:      {"Address": dbus.MakeVariant("30:00:00:00:00:01"), "AddressType": dbus.MakeVariant("public")},
		bearerBREDRIfc: {"Connected": dbus.MakeVariant(true)},
		bearerLEIfc:    {"Connected": dbus.MakeVariant(false)},
	})
	dualLE := dbus.ObjectPath("/org/bluez/hci0/dev_30_00_00_00_00_02")
	f.addDevice(t, dualLE, map[string]map[string]dbus.Variant{
		deviceIfc:      {"Address": dbus.MakeVariant("30:00:00:00:00:02"), "AddressType": dbus.MakeVariant("public")},
		bearerBREDRIfc: {"Connected": dbus.MakeVariant(false)},
		bearerLEIfc:    {"Connected": dbus.MakeVariant(true)},
	})
	unknownDev := dbus.ObjectPath("/org/bluez/hci0/dev_FF_FF_FF_FF_FF_FF")

	for _, okPeer := range []dbus.ObjectPath{leRandom, lePublic, dualLE} {
		if err := agObj.Call(agentIfc+".RequestAuthorization", 0, okPeer).Err; err != nil {
			t.Fatalf("RequestAuthorization(%s) refused: %v", okPeer, err)
		}
		if err := agObj.Call(agentIfc+".RequestConfirmation", 0, okPeer, uint32(0)).Err; err != nil {
			t.Fatalf("RequestConfirmation(%s, 0) refused: %v", okPeer, err)
		}
		if err := agObj.Call(agentIfc+".AuthorizeService", 0, okPeer, AudioSink).Err; err == nil {
			t.Fatalf("AuthorizeService(%s, AudioSink) accepted on peripheral agent", okPeer)
		}
	}
	for _, badPeer := range []dbus.ObjectPath{bredrClass, bredrUUID, bredrLegacy, dualBREDR, unknownDev} {
		if err := agObj.Call(agentIfc+".RequestAuthorization", 0, badPeer).Err; err == nil {
			t.Fatalf("RequestAuthorization(%s) accepted for non-LE/unknown peer", badPeer)
		}
		if err := agObj.Call(agentIfc+".RequestConfirmation", 0, badPeer, uint32(0)).Err; err == nil {
			t.Fatalf("RequestConfirmation(%s, 0) accepted for non-LE/unknown peer", badPeer)
		}
	}

	// Simulate bonds formed during the window: LE peer kept, rogue BR/EDR devices removed,
	// pre-existing BR/EDR speaker kept, and an intentionally approved wallclock/btaudio peer kept.
	f.addDevice(t, leRandom, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":     dbus.MakeVariant("10:00:00:00:00:01"),
			"AddressType": dbus.MakeVariant("random"),
			"Paired":      dbus.MakeVariant(true),
			"Bonded":      dbus.MakeVariant(true),
		},
	})
	bredrRogue := dbus.ObjectPath("/org/bluez/hci0/dev_20_00_00_00_00_99")
	f.addDevice(t, bredrRogue, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":     dbus.MakeVariant("20:00:00:00:00:99"),
			"AddressType": dbus.MakeVariant("public"),
			"Class":       dbus.MakeVariant(uint32(0x5a020c)),
			"Paired":      dbus.MakeVariant(true),
			"Bonded":      dbus.MakeVariant(true),
		},
	})
	bearerBREDRRogue := dbus.ObjectPath("/org/bluez/hci0/dev_30_00_00_00_00_99")
	f.addDevice(t, bearerBREDRRogue, map[string]map[string]dbus.Variant{
		deviceIfc:      {"Address": dbus.MakeVariant("30:00:00:00:00:99"), "AddressType": dbus.MakeVariant("public"), "Paired": dbus.MakeVariant(true)},
		bearerBREDRIfc: {"Bonded": dbus.MakeVariant(true)},
		bearerLEIfc:    {"Bonded": dbus.MakeVariant(false)},
	})
	approvedClock := dbus.ObjectPath("/org/bluez/hci0/dev_40_00_00_00_00_01")
	f.addDevice(t, approvedClock, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":     dbus.MakeVariant("40:00:00:00:00:01"),
			"AddressType": dbus.MakeVariant("public"),
			"Class":       dbus.MakeVariant(uint32(0x001f00)),
			"Paired":      dbus.MakeVariant(true),
			"Bonded":      dbus.MakeVariant(true),
		},
	})
	doneAllow := AllowPairing(approvedClock)
	btAgObj := f.conn.Object(a.conn.Names()[0], agentPath)
	if err := btAgObj.Call(agentIfc+".RequestAuthorization", 0, approvedClock).Err; err != nil {
		doneAllow()
		t.Fatalf("btaudio RequestAuthorization(approvedClock): %v", err)
	}
	doneAllow()

	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	removed := map[dbus.ObjectPath]bool{}
	for _, r := range f.removedDevices() {
		removed[r] = true
	}
	// Every bond the window made goes, an LE one too (it may carry a derived Classic link key);
	// only a device bonded before the window or one approved meanwhile stays.
	if !removed[bredrRogue] || !removed[bearerBREDRRogue] || !removed[leRandom] {
		t.Fatalf("expected every bond made during the window removed, got %v", f.removedDevices())
	}
	for _, kept := range []dbus.ObjectPath{preSpeaker, approvedClock} {
		if removed[kept] {
			t.Fatalf("device %s should not have been removed on window close", kept)
		}
	}

	// Entering and exiting btaudio pairing mode during an open peripheral window switches the
	// default agent to /org/techo5/agent and then restores the peripheral agent.
	p2 := testOpenPeripheral(t, "/org/techo5/improv")
	defer p2.Close()
	if err := p2.EnablePairing(); err != nil {
		t.Fatalf("p2.EnablePairing: %v", err)
	}
	p2Agent := testAgentPath(p2)
	if err := a.Pairing(true); err != nil {
		t.Fatalf("a.Pairing(true): %v", err)
	}
	f.mu.Lock()
	defInBT := f.defaultAgent
	f.mu.Unlock()
	if defInBT != agentPath {
		t.Fatalf("default agent during btaudio pairing = %q, want %q", defInBT, agentPath)
	}
	if err := a.Pairing(false); err != nil {
		t.Fatalf("a.Pairing(false): %v", err)
	}
	f.mu.Lock()
	defRestored := f.defaultAgent
	f.mu.Unlock()
	if defRestored != p2Agent || !f.propBool("Pairable") {
		t.Fatalf("after btaudio pairing ended: default=%q want=%q pairable=%v", defRestored, p2Agent, f.propBool("Pairable"))
	}
}

// H2: DisablePairing retries transient Pairable teardown failures synchronously and in a bounded
// background goroutine after Close, and Adapter.Pairing(true) rolls back Pairable if Discoverable fails.
func TestDisablePairingRetriesAndRestoresTimeout(t *testing.T) {
	origRetries := disablePairableRetries
	origDelay := disablePairableRetryDelay
	origBgRetry := disablePairableBgRetry
	origBgLimit := disablePairableBgLimit
	t.Cleanup(func() {
		disablePairableRetries = origRetries
		disablePairableRetryDelay = origDelay
		disablePairableBgRetry = origBgRetry
		disablePairableBgLimit = origBgLimit
	})
	disablePairableRetries = 3
	disablePairableRetryDelay = 10 * time.Millisecond
	disablePairableBgRetry = 15 * time.Millisecond
	disablePairableBgLimit = time.Second

	t.Run("synchronous retry", func(t *testing.T) {
		f := startFakeBluez(t, nil)
		p := testOpenPeripheral(t, "/org/techo5/improv")
		defer p.Close()
		if err := p.EnablePairing(); err != nil {
			t.Fatalf("EnablePairing: %v", err)
		}
		f.mu.Lock()
		f.failSetProp = "Pairable"
		f.failSetCount = 2 // fail initial DisablePairing + 1st retry, succeed on 2nd retry
		f.mu.Unlock()
		if err := p.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if f.propBool("Pairable") || f.propUint32("PairableTimeout") != defaultPairableTimeout {
			t.Fatalf("after sync retry: pairable=%v timeout=%d", f.propBool("Pairable"), f.propUint32("PairableTimeout"))
		}
	})

	t.Run("background retry after Close", func(t *testing.T) {
		f := startFakeBluez(t, nil)
		p := testOpenPeripheral(t, "/org/techo5/improv")
		defer p.Close()
		if err := p.EnablePairing(); err != nil {
			t.Fatalf("EnablePairing: %v", err)
		}
		f.mu.Lock()
		f.failSetProp = "Pairable"
		f.failSetCount = 5 // fail initial + 3 sync retries + 1 bg retry, succeed on 2nd bg retry
		f.mu.Unlock()
		if err := p.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			pairingMu.Lock()
			busy := pairableCleanupBusy[f.adapterPath]
			pairingMu.Unlock()
			if !f.propBool("Pairable") && !busy {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if f.propBool("Pairable") || f.propUint32("PairableTimeout") != defaultPairableTimeout {
			t.Fatalf("after background retry: pairable=%v timeout=%d", f.propBool("Pairable"), f.propUint32("PairableTimeout"))
		}
	})

	t.Run("Adapter.Pairing rollback on Discoverable failure", func(t *testing.T) {
		f := startFakeBluez(t, nil)
		a, err := Open(context.Background())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer a.Close()
		f.mu.Lock()
		f.failSetProp = "Discoverable"
		f.mu.Unlock()
		if err := a.Pairing(true); err == nil {
			t.Fatal("Adapter.Pairing(true) succeeded despite Discoverable failure")
		}
		if f.propBool("Pairable") {
			t.Fatal("Adapter.Pairing(true) left Pairable true after Discoverable failure")
		}
	})
}

// H4: Adapter.SetPairable (used by wallclock) shares pairingMu and ref-counting with Peripheral
// pairing windows in both interleaving orders.
func TestSetPairableCoordinatesWithPeripheral(t *testing.T) {
	t.Run("wallclock finishes during Improv", func(t *testing.T) {
		f := startFakeBluez(t, nil)
		a, err := Open(context.Background())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer a.Close()
		p := testOpenPeripheral(t, "/org/techo5/improv")
		defer p.Close()
		if err := p.EnablePairing(); err != nil {
			t.Fatalf("EnablePairing: %v", err)
		}
		was, err := a.SetPairable(true)
		if err != nil || !was {
			t.Fatalf("SetPairable(true): was=%v err=%v", was, err)
		}
		if _, err := a.SetPairable(false); err != nil {
			t.Fatalf("SetPairable(false): %v", err)
		}
		if !f.propBool("Pairable") {
			t.Fatal("SetPairable(false) cleared Pairable while Improv window was still active")
		}
		if err := p.Close(); err != nil {
			t.Fatalf("p.Close: %v", err)
		}
		if f.propBool("Pairable") || f.propUint32("PairableTimeout") != defaultPairableTimeout {
			t.Fatalf("after p.Close: pairable=%v timeout=%d", f.propBool("Pairable"), f.propUint32("PairableTimeout"))
		}
	})

	t.Run("Improv closes while wallclock holds Pairable", func(t *testing.T) {
		f := startFakeBluez(t, nil)
		a, err := Open(context.Background())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer a.Close()
		p := testOpenPeripheral(t, "/org/techo5/improv")
		defer p.Close()
		if err := p.EnablePairing(); err != nil {
			t.Fatalf("EnablePairing: %v", err)
		}
		if _, err := a.SetPairable(true); err != nil {
			t.Fatalf("SetPairable(true): %v", err)
		}
		if err := p.Close(); err != nil {
			t.Fatalf("p.Close: %v", err)
		}
		if !f.propBool("Pairable") {
			t.Fatal("p.Close cleared Pairable while SetPairable holder was still active")
		}
		if err := ClearPairable(context.Background()); !errors.Is(err, ErrPairingActive) {
			t.Fatalf("ClearPairable while SetPairable active = %v, want ErrPairingActive", err)
		}
		if _, err := a.SetPairable(false); err != nil {
			t.Fatalf("SetPairable(false): %v", err)
		}
		if f.propBool("Pairable") || f.propUint32("PairableTimeout") != defaultPairableTimeout {
			t.Fatalf("after SetPairable(false): pairable=%v timeout=%d", f.propBool("Pairable"), f.propUint32("PairableTimeout"))
		}
	})
}

// M1: RegisterAgent matches AlreadyExists by D-Bus error name (not strings.Contains on the spaced
// message body "Already Exists"), and concurrent peripherals get distinct agent paths.
func TestAlreadyExistsWithBluetoothdBodyAndUniqueAgentPaths(t *testing.T) {
	f := startFakeBluez(t, nil)
	f.mu.Lock()
	f.agents[agentPath] = "DisplayYesNo" // triggers org.bluez.Error.AlreadyExists ("Already Exists")
	f.mu.Unlock()

	a, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()
	if err := a.RegisterAgent(func() bool { return false }, nil, nil); err != nil {
		t.Fatalf("RegisterAgent failed on AlreadyExists with spaced body: %v", err)
	}

	root := dbus.ObjectPath("/org/techo5/improv")
	p1 := testOpenPeripheral(t, root)
	defer p1.Close()
	p2 := testOpenPeripheral(t, root)
	defer p2.Close()
	if err := p1.EnablePairing(); err != nil {
		t.Fatalf("p1.EnablePairing: %v", err)
	}
	if err := p2.EnablePairing(); err != nil {
		t.Fatalf("p2.EnablePairing: %v", err)
	}
	a1, a2 := testAgentPath(p1), testAgentPath(p2)
	if a1 == "" || a2 == "" || a1 == a2 {
		t.Fatalf("expected distinct agent paths, got %q and %q", a1, a2)
	}
	if err := p2.Close(); err != nil {
		t.Fatalf("p2.Close: %v", err)
	}
	f.mu.Lock()
	defMid := f.defaultAgent
	f.mu.Unlock()
	if defMid != a1 || !f.propBool("Pairable") {
		t.Fatalf("after p2.Close: default=%q want=%q pairable=%v", defMid, a1, f.propBool("Pairable"))
	}
	if err := p1.Close(); err != nil {
		t.Fatalf("p1.Close: %v", err)
	}
	f.mu.Lock()
	defEnd := f.defaultAgent
	f.mu.Unlock()
	if defEnd != agentPath || f.propBool("Pairable") {
		t.Fatalf("after p1.Close: default=%q want=%q pairable=%v", defEnd, agentPath, f.propBool("Pairable"))
	}
}

// M2: EnablePairing configures the adapter before registering its agent, rolls back on
// RequestDefaultAgent failure, and an unopened justWorksAgent rejects pairing callbacks.
func TestEnablePairingRegistersAgentAfterSetup(t *testing.T) {
	f := startFakeBluez(t, nil)
	a, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()
	if err := a.RegisterAgent(func() bool { return false }, nil, nil); err != nil {
		t.Fatalf("RegisterAgent: %v", err)
	}

	sawPairableSet := false
	agentPresentDuringSet := false
	f.mu.Lock()
	f.onSetProp = func(name string, val dbus.Variant) {
		if name == "Pairable" && val.Value() == true {
			f.mu.Lock()
			sawPairableSet = true
			for path := range f.agents {
				if path != agentPath {
					agentPresentDuringSet = true
				}
			}
			f.mu.Unlock()
		}
	}
	f.mu.Unlock()

	p := testOpenPeripheral(t, "/org/techo5/improv")
	defer p.Close()
	if err := p.EnablePairing(); err != nil {
		t.Fatalf("EnablePairing: %v", err)
	}
	f.mu.Lock()
	sawSet := sawPairableSet
	agentDuringSet := agentPresentDuringSet
	f.mu.Unlock()
	if !sawSet || agentDuringSet {
		t.Fatalf("sawPairableSet=%v agentPresentDuringSet=%v, want true false", sawSet, agentDuringSet)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("p.Close: %v", err)
	}

	// Failure in RequestDefaultAgent rolls back Pairable, PairableTimeout, and agent registration.
	f.mu.Lock()
	f.onSetProp = nil
	f.failDefaultAgent = true
	f.mu.Unlock()
	p2 := testOpenPeripheral(t, "/org/techo5/improv")
	defer p2.Close()
	if err := p2.EnablePairing(); err == nil {
		t.Fatal("EnablePairing succeeded despite RequestDefaultAgent failure")
	}
	f.mu.Lock()
	f.failDefaultAgent = false
	agentCount := len(f.agents)
	defGot := f.defaultAgent
	f.mu.Unlock()
	if agentCount != 1 || defGot != agentPath || f.propBool("Pairable") || f.propUint32("PairableTimeout") != defaultPairableTimeout {
		t.Fatalf("after default agent rollback: agents=%d default=%q pairable=%v timeout=%d",
			agentCount, defGot, f.propBool("Pairable"), f.propUint32("PairableTimeout"))
	}

	// An unopened justWorksAgent refuses pairing callbacks even for an LE peer.
	peer := dbus.ObjectPath("/org/bluez/hci0/dev_11_22_33_44_55_66")
	f.addDevice(t, peer, map[string]map[string]dbus.Variant{
		deviceIfc: {"Address": dbus.MakeVariant("11:22:33:44:55:66"), "AddressType": dbus.MakeVariant("random")},
	})
	closedAg := &justWorksAgent{conn: f.conn}
	if err := closedAg.RequestAuthorization(peer); err == nil {
		t.Fatal("unopened justWorksAgent accepted RequestAuthorization")
	}
	if err := closedAg.RequestConfirmation(peer, 0); err == nil {
		t.Fatal("unopened justWorksAgent accepted RequestConfirmation")
	}
}

// M4: D-Bus calls made under pairingMu are bounded by dbusCallTimeout so a stalled bluetoothd
// cannot hang EnablePairing, Adapter.Pairing, or Adapter.SetPairable indefinitely.
func TestPairingDBusCallsBoundedByTimeout(t *testing.T) {
	origTimeout := dbusCallTimeout
	origRetries := disablePairableRetries
	origDelay := disablePairableRetryDelay
	origBgRetry := disablePairableBgRetry
	origBgLimit := disablePairableBgLimit
	t.Cleanup(func() {
		dbusCallTimeout = origTimeout
		disablePairableRetries = origRetries
		disablePairableRetryDelay = origDelay
		disablePairableBgRetry = origBgRetry
		disablePairableBgLimit = origBgLimit
	})
	dbusCallTimeout = 80 * time.Millisecond
	disablePairableRetries = 1
	disablePairableRetryDelay = 10 * time.Millisecond
	disablePairableBgRetry = 15 * time.Millisecond
	disablePairableBgLimit = time.Second

	f := startFakeBluez(t, nil)
	blockCh := make(chan struct{})
	t.Cleanup(func() {
		f.mu.Lock()
		f.blockSetPropName = ""
		f.mu.Unlock()
		close(blockCh)
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			pairingMu.Lock()
			busy := pairableCleanupBusy[f.adapterPath]
			pairingMu.Unlock()
			if !busy {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	})

	a, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()
	p := testOpenPeripheral(t, "/org/techo5/improv")
	defer p.Close()

	f.mu.Lock()
	f.blockSetPropName = "Pairable"
	f.blockSetProp = blockCh
	f.mu.Unlock()

	if err := p.EnablePairing(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("p.EnablePairing = %v, want context.DeadlineExceeded", err)
	}
	if err := a.Pairing(true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a.Pairing(true) = %v, want context.DeadlineExceeded", err)
	}
	if _, err := a.SetPairable(true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a.SetPairable(true) = %v, want context.DeadlineExceeded", err)
	}
}

// L2: RegisterAgent rolls back agent registration if RequestDefaultAgent fails, and DisablePairing
// does not clear Pairable when reading Discoverable fails transiently while Discoverable is true.
func TestRegisterAgentRollbackAndDiscoverableGetError(t *testing.T) {
	t.Run("RegisterAgent rolls back on RequestDefaultAgent failure", func(t *testing.T) {
		f := startFakeBluez(t, nil)
		f.mu.Lock()
		f.failDefaultAgent = true
		f.mu.Unlock()

		a, err := Open(context.Background())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer a.Close()
		if err := a.RegisterAgent(func() bool { return false }, nil, nil); err == nil {
			t.Fatal("RegisterAgent succeeded despite RequestDefaultAgent failure")
		}
		f.mu.Lock()
		_, stillReg := f.agents[agentPath]
		f.mu.Unlock()
		pairingMu.Lock()
		regAdapter := registeredAdapter
		pairingMu.Unlock()
		if stillReg || a.agent != nil || regAdapter != nil {
			t.Fatalf("after RegisterAgent rollback: stillReg=%v agent=%v registeredAdapter=%v", stillReg, a.agent, regAdapter)
		}
	})

	t.Run("Discoverable Get error does not clear Pairable", func(t *testing.T) {
		origDelay := disablePairableRetryDelay
		t.Cleanup(func() { disablePairableRetryDelay = origDelay })
		disablePairableRetryDelay = 10 * time.Millisecond

		f := startFakeBluez(t, map[string]dbus.Variant{
			"Discoverable": dbus.MakeVariant(true),
		})
		p := testOpenPeripheral(t, "/org/techo5/improv")
		defer p.Close()
		if err := p.EnablePairing(); err != nil {
			t.Fatalf("EnablePairing: %v", err)
		}
		f.mu.Lock()
		f.failGetProp = "Discoverable"
		f.failGetCount = 1 // fail initial check in DisablePairing, succeed on 1st retry
		f.mu.Unlock()

		if err := p.Close(); err != nil {
			t.Fatalf("p.Close: %v", err)
		}
		if !f.propBool("Pairable") {
			t.Fatal("DisablePairing cleared Pairable on Discoverable Get error while Discoverable was true")
		}
	})
}

// EnablePairing routes rollback through the holder-aware disable path with retries and background
// cleanup: a transient Pairable=false failure after agent registration fails still clears Pairable
// with the holder counter at zero, and a timed-out Pairable=true enable schedules cleanup so a
// late-applied Pairable=true ends off.
func TestEnablePairingRollbackRetriesAndTimeout(t *testing.T) {
	origRetries := disablePairableRetries
	origDelay := disablePairableRetryDelay
	origBgRetry := disablePairableBgRetry
	origBgLimit := disablePairableBgLimit
	t.Cleanup(func() {
		disablePairableRetries = origRetries
		disablePairableRetryDelay = origDelay
		disablePairableBgRetry = origBgRetry
		disablePairableBgLimit = origBgLimit
	})
	disablePairableRetries = 2
	disablePairableRetryDelay = 10 * time.Millisecond
	disablePairableBgRetry = 15 * time.Millisecond
	disablePairableBgLimit = 2 * time.Second

	t.Run("agent registration failure with transient Pairable=false failure", func(t *testing.T) {
		f := startFakeBluez(t, nil)
		a, err := Open(context.Background())
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer a.Close()
		if err := a.RegisterAgent(func() bool { return false }, nil, nil); err != nil {
			t.Fatalf("RegisterAgent: %v", err)
		}

		failedFirstDisable := false
		f.mu.Lock()
		f.failRegisterAgent = true
		f.onSetProp = func(name string, val dbus.Variant) {
			if name == "Pairable" && val.Value() == false {
				f.mu.Lock()
				if !failedFirstDisable {
					failedFirstDisable = true
					f.failSetProp = "Pairable"
					f.failSetCount = 1
				}
				f.mu.Unlock()
			}
		}
		f.mu.Unlock()

		p := testOpenPeripheral(t, "/org/techo5/improv")
		defer p.Close()
		if err := p.EnablePairing(); err == nil {
			t.Fatal("EnablePairing succeeded despite injected RegisterAgent failure")
		}

		f.mu.Lock()
		sawTransientFailure := failedFirstDisable
		agentCount := len(f.agents)
		defGot := f.defaultAgent
		f.mu.Unlock()
		pairingMu.Lock()
		holds := pairableHolders[f.adapterPath]
		pairingMu.Unlock()

		if !sawTransientFailure {
			t.Fatal("rollback did not attempt Pairable=false")
		}
		if f.propBool("Pairable") || f.propUint32("PairableTimeout") != defaultPairableTimeout {
			t.Fatalf("after rollback retry: pairable=%v timeout=%d, want false %d",
				f.propBool("Pairable"), f.propUint32("PairableTimeout"), defaultPairableTimeout)
		}
		if holds != 0 {
			t.Fatalf("pairableHolders[%s] = %d, want 0", f.adapterPath, holds)
		}
		if agentCount != 1 || defGot != agentPath {
			t.Fatalf("agents=%d default=%q, want 1 %q", agentCount, defGot, agentPath)
		}
		if err := p.Close(); err != nil {
			t.Fatalf("p.Close: %v", err)
		}
		pairingMu.Lock()
		holdsAfterClose := pairableHolders[f.adapterPath]
		pairingMu.Unlock()
		if f.propBool("Pairable") || holdsAfterClose != 0 {
			t.Fatalf("after Close: pairable=%v holds=%d, want false 0", f.propBool("Pairable"), holdsAfterClose)
		}
	})

	t.Run("timed-out Pairable=true schedules cleanup", func(t *testing.T) {
		origTimeout := dbusCallTimeout
		t.Cleanup(func() { dbusCallTimeout = origTimeout })
		dbusCallTimeout = 50 * time.Millisecond

		f := startFakeBluez(t, nil)
		blockCh := make(chan struct{})
		blockClosed := false
		t.Cleanup(func() {
			f.mu.Lock()
			f.blockSetPropName = ""
			f.blockSetProp = nil
			f.failGetProp = ""
			f.afterSetProp = nil
			f.mu.Unlock()
			if !blockClosed {
				close(blockCh)
			}
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				pairingMu.Lock()
				busy := pairableCleanupBusy[f.adapterPath]
				pairingMu.Unlock()
				if !busy {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		})

		p := testOpenPeripheral(t, "/org/techo5/improv")
		defer p.Close()

		f.mu.Lock()
		f.blockSetPropName = "Pairable"
		f.blockSetProp = blockCh
		// Keep disableAdapterPairableLocked failing until after the late Pairable=true lands so
		// EnablePairing exercises both sync retries and scheduled background cleanup.
		f.failGetProp = "Discoverable"
		f.mu.Unlock()

		if err := p.EnablePairing(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("EnablePairing = %v, want context.DeadlineExceeded", err)
		}

		pairingMu.Lock()
		holds := pairableHolders[f.adapterPath]
		busy := pairableCleanupBusy[f.adapterPath]
		pairingMu.Unlock()
		if holds != 0 {
			t.Fatalf("pairableHolders[%s] = %d, want 0", f.adapterPath, holds)
		}
		if !busy {
			t.Fatal("expected background pairable cleanup to be scheduled after timed-out enable")
		}

		// Let the timed-out Pairable=true RPC finish and apply Pairable=true on the adapter.
		trueApplied := make(chan struct{})
		var trueOnce sync.Once
		f.mu.Lock()
		f.blockSetPropName = ""
		f.blockSetProp = nil
		f.afterSetProp = func(name string, val dbus.Variant) {
			if name == "Pairable" && val.Value() == true {
				trueOnce.Do(func() { close(trueApplied) })
			}
		}
		f.mu.Unlock()

		close(blockCh)
		blockClosed = true
		select {
		case <-trueApplied:
		case <-time.After(time.Second):
			t.Fatal("timed-out Pairable=true call never unblocked")
		}
		if !f.propBool("Pairable") {
			t.Fatal("expected late timed-out Pairable=true call to leave Pairable true before cleanup")
		}

		// Allow scheduled background cleanup to clear Pairable and restore PairableTimeout.
		f.mu.Lock()
		f.failGetProp = ""
		f.afterSetProp = nil
		f.mu.Unlock()

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			pairingMu.Lock()
			stillBusy := pairableCleanupBusy[f.adapterPath]
			pairingMu.Unlock()
			if !f.propBool("Pairable") && f.propUint32("PairableTimeout") == defaultPairableTimeout && !stillBusy {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		pairingMu.Lock()
		holdsEnd := pairableHolders[f.adapterPath]
		stillBusy := pairableCleanupBusy[f.adapterPath]
		pairingMu.Unlock()
		if f.propBool("Pairable") || f.propUint32("PairableTimeout") != defaultPairableTimeout || holdsEnd != 0 || stillBusy {
			t.Fatalf("after timed-out enable cleanup: pairable=%v timeout=%d holds=%d busy=%v",
				f.propBool("Pairable"), f.propUint32("PairableTimeout"), holdsEnd, stillBusy)
		}
	})
}

// A device bonded during the window keeps its bond, and its link, through DisablePairing (the setup
// central reads the result after it) and loses it at Close.
func TestPeripheralBondRemovalWaitsForClose(t *testing.T) {
	f := startFakeBluez(t, nil)
	p := testOpenPeripheral(t, "/org/techo5/improv")
	if err := p.EnablePairing(); err != nil {
		t.Fatalf("EnablePairing: %v", err)
	}
	central := dbus.ObjectPath("/org/bluez/hci0/dev_20_00_00_00_00_02")
	f.addDevice(t, central, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":     dbus.MakeVariant("20:00:00:00:00:02"),
			"AddressType": dbus.MakeVariant("random"),
			"Paired":      dbus.MakeVariant(true),
			"Bonded":      dbus.MakeVariant(true),
			"Connected":   dbus.MakeVariant(true),
		},
	})
	p.DisablePairing()
	if f.propBool("Pairable") {
		t.Fatal("Pairable stayed on after DisablePairing")
	}
	if got := f.removedDevices(); len(got) != 0 {
		t.Fatalf("bond removed at DisablePairing (would disconnect the central reading the result): %v", got)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	removed := false
	for _, r := range f.removedDevices() {
		removed = removed || r == central
	}
	if !removed {
		t.Fatalf("bond made during the window survived Close: %v", f.removedDevices())
	}
}

// A pairing the owner approves after the window stopped taking its own, but before it closed,
// is the owner's and survives the window's sweep at Close.
func TestPeripheralSweepHonorsApprovalsAfterDisable(t *testing.T) {
	f := startFakeBluez(t, nil)
	a, err := Open(context.Background())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()
	if err := a.RegisterAgent(func() bool { return false }, nil, nil); err != nil {
		t.Fatalf("RegisterAgent: %v", err)
	}
	p := testOpenPeripheral(t, "/org/techo5/improv")
	if err := p.EnablePairing(); err != nil {
		t.Fatalf("EnablePairing: %v", err)
	}
	p.DisablePairing()
	if err := a.Pairing(true); err != nil {
		t.Fatalf("a.Pairing(true): %v", err)
	}
	speaker := dbus.ObjectPath("/org/bluez/hci0/dev_40_00_00_00_00_02")
	f.addDevice(t, speaker, map[string]map[string]dbus.Variant{
		deviceIfc: {
			"Address":     dbus.MakeVariant("40:00:00:00:00:02"),
			"AddressType": dbus.MakeVariant("public"),
			"Class":       dbus.MakeVariant(uint32(0x240404)),
			"Paired":      dbus.MakeVariant(true),
			"Bonded":      dbus.MakeVariant(true),
		},
	})
	doneAllow := AllowPairing(speaker)
	btAgObj := f.conn.Object(a.conn.Names()[0], agentPath)
	if err := btAgObj.Call(agentIfc+".RequestAuthorization", 0, speaker).Err; err != nil {
		doneAllow()
		t.Fatalf("btaudio RequestAuthorization(speaker): %v", err)
	}
	doneAllow()
	if err := a.Pairing(false); err != nil {
		t.Fatalf("a.Pairing(false): %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for _, r := range f.removedDevices() {
		if r == speaker {
			t.Fatalf("an owner-approved pairing made after DisablePairing was swept at Close: %v", f.removedDevices())
		}
	}
}
