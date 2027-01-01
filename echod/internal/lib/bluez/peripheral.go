//go:build linux

package bluez

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

const (
	gattMgrIfc     = "org.bluez.GattManager1"
	advertMgrIfc   = "org.bluez.LEAdvertisingManager1"
	advertIfc      = "org.bluez.LEAdvertisement1"
	bearerLEIfc    = "org.bluez.Bearer.LE1"
	bearerBREDRIfc = "org.bluez.Bearer.BREDR1"

	// peripheralPairableTimeout bounds Adapter1.PairableTimeout while an Improv setup window is
	// open (matching Improv's 15-minute maximum) so even a hard crash cannot leave Pairable on
	// indefinitely. defaultPairableTimeout restores BlueZ's own default on teardown: 0, no timeout
	// (180 s is the discoverable default, and left here it turned Pairable off under a phone or
	// earbuds pairing that was still discoverable).
	peripheralPairableTimeout uint32 = 15 * 60
	defaultPairableTimeout    uint32 = 0
)

// ErrPairingActive is returned by ClearPairable when an active pairing holder (an open Peripheral
// window or Adapter.SetPairable) owns Pairable on an adapter, so callers know cleanup was deferred
// rather than completed.
var ErrPairingActive = errors.New("bluez: pairing window active")

var (
	// dbusCallTimeout bounds D-Bus calls made while holding pairingMu or inside Just Works agent
	// callbacks so a stalled bluetoothd cannot block btaudio or ClearPairable.
	dbusCallTimeout = 5 * time.Second

	// Bounded retry parameters when DisablePairing fails to clear Pairable transiently.
	disablePairableRetries    = 3
	disablePairableRetryDelay = 200 * time.Millisecond
	disablePairableBgRetry    = 5 * time.Second
	disablePairableBgLimit    = 3 * time.Minute

	peripheralAgentSeq atomic.Uint64
)

// CharSpec is one characteristic a Peripheral serves. Flags are bluetoothd's names for its
// properties ("read", "write", "write-without-response", "notify"). Value is its first value; Write,
// when set, hears every write, on the bus's goroutine, and must not block.
type CharSpec struct {
	UUID  string
	Flags []string
	Value []byte
	Write func(value []byte)
}

// AdvertSpec is what the Peripheral advertises while it is up: the service UUIDs and service data a
// central finds it by. LocalName goes to the scan response where bluetoothd has room for it.
type AdvertSpec struct {
	ServiceUUIDs []string
	ServiceData  map[string][]byte
	LocalName    string
}

// Peripheral is one GATT service of this device's own, with the advertisement that leads to it: the
// device as the thing a phone connects to, rather than the one connecting. It has its own bus
// connection, so its objects and Adapter's or Central's do not mix.
type Peripheral struct {
	conn    *dbus.Conn
	adapter dbus.ObjectPath
	root    dbus.ObjectPath
	advert  dbus.ObjectPath
	// advertising is bluetoothd advertising the service; without it, someone else has to (Advertising).
	advertising bool

	mu        sync.Mutex
	objects   map[dbus.ObjectPath]map[string]map[string]*prop.Prop
	chars     map[string]*charObj // by lower-case UUID
	props     map[dbus.ObjectPath]*prop.Properties
	closed    bool
	pairing   bool
	agent     dbus.ObjectPath
	agentObj  *justWorksAgent
	preBonded map[dbus.ObjectPath]bool
	// sweep removes the devices bonded during the window. DisablePairing leaves it for Close: the
	// central that did the setup may still be reading the result over its link, and removing its
	// bond disconnects it.
	sweep func(context.Context)
}

type charObj struct {
	p     *Peripheral
	path  dbus.ObjectPath
	write func([]byte)
}

// OpenPeripheral connects to bluetoothd, exports the service under root (a path of this process's
// own, such as /org/techo5/improv) and registers it and its advertisement with the first adapter,
// turning the adapter on if it is off. Close takes it all down again.
//
// An adapter that can serve GATT but not advertise (a kernel before Add Advertising, such as 3.18)
// still gets the service: Advertising then reports false, and the caller advertises it some other
// way or closes it.
func OpenPeripheral(root dbus.ObjectPath, serviceUUID string, chars []CharSpec, ad AdvertSpec) (*Peripheral, error) {
	if err := starting(time.Now()); err != nil {
		return nil, err
	}
	conn, err := SystemBus()
	if err != nil {
		return nil, fmt.Errorf("system bus: %w", err)
	}
	p := &Peripheral{
		conn:    conn,
		root:    root,
		advert:  root + "/advert",
		objects: map[dbus.ObjectPath]map[string]map[string]*prop.Prop{},
		chars:   map[string]*charObj{},
		props:   map[dbus.ObjectPath]*prop.Properties{},
	}
	if err := p.findAdapter(); err != nil {
		conn.Close()
		return nil, err
	}
	if err := p.export(serviceUUID, chars, ad); err != nil {
		conn.Close()
		return nil, err
	}
	adapter := conn.Object(service, p.adapter)
	_ = adapter.Call(propsIfc+".Set", 0, adapterIfc, "Powered", dbus.MakeVariant(true)).Err
	if err := adapter.Call(gattMgrIfc+".RegisterApplication", 0, root, map[string]dbus.Variant{}).Err; err != nil {
		conn.Close()
		return nil, fmt.Errorf("bluez: register application: %w", err)
	}
	if !p.advertising {
		return p, nil
	}
	if err := adapter.Call(advertMgrIfc+".RegisterAdvertisement", 0, p.advert, map[string]dbus.Variant{}).Err; err != nil {
		_ = adapter.Call(gattMgrIfc+".UnregisterApplication", 0, root).Err
		conn.Close()
		return nil, fmt.Errorf("bluez: register advertisement: %w", err)
	}
	return p, nil
}

// Advertising reports whether bluetoothd advertises the service. bluetoothd only offers
// LEAdvertisingManager1 when the kernel's management interface has the Add Advertising commands, which
// came after 3.18.
func (p *Peripheral) Advertising() bool { return p.advertising }

func (p *Peripheral) findAdapter() error {
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := p.conn.Object(service, "/").Call(objMgrIfc+".GetManagedObjects", 0).Store(&objs); err != nil {
		return fmt.Errorf("bluez: managed objects: %w", err)
	}
	adapter, advertising, err := pickAdapter(objs)
	p.adapter, p.advertising = adapter, advertising
	return err
}

// pickAdapter is the first adapter, by path, that can serve GATT and advertise; failing that, the
// first that can serve GATT, which advertising reports.
func pickAdapter(objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant) (adapter dbus.ObjectPath, advertising bool, err error) {
	var gattOnly dbus.ObjectPath
	for path, ifcs := range objs {
		_, isAdapter := ifcs[adapterIfc]
		_, canGATT := ifcs[gattMgrIfc]
		_, canAdvertise := ifcs[advertMgrIfc]
		if !isAdapter || !canGATT {
			continue
		}
		if canAdvertise && (adapter == "" || path < adapter) {
			adapter = path
		}
		if !canAdvertise && (gattOnly == "" || path < gattOnly) {
			gattOnly = path
		}
	}
	switch {
	case adapter != "":
		return adapter, true, nil
	case gattOnly != "":
		return gattOnly, false, nil
	}
	return "", false, errors.New("bluez: no adapter that can serve GATT (LE off, or BlueZ too old)")
}

// export puts the service, its characteristics and the advertisement on the bus. bluetoothd finds the
// first three through GetManagedObjects on root, and the advertisement by its path.
func (p *Peripheral) export(serviceUUID string, chars []CharSpec, ad AdvertSpec) error {
	svc := p.root + "/service0"
	p.objects[svc] = map[string]map[string]*prop.Prop{gattServiceIfc: {
		"UUID":    ro(serviceUUID),
		"Primary": ro(true),
	}}
	for i, c := range chars {
		path := dbus.ObjectPath(fmt.Sprintf("%s/char%d", svc, i))
		value := c.Value
		if value == nil {
			value = []byte{}
		}
		p.objects[path] = map[string]map[string]*prop.Prop{gattCharIfc: {
			"UUID":    ro(c.UUID),
			"Service": ro(svc),
			"Flags":   ro(c.Flags),
			// Emit, so that setting it is the notification a subscribed central gets.
			"Value": {Value: value, Emit: prop.EmitTrue},
		}}
		obj := &charObj{p: p, path: path, write: c.Write}
		p.chars[strings.ToLower(c.UUID)] = obj
		if err := p.conn.Export(obj, path, gattCharIfc); err != nil {
			return err
		}
	}

	serviceData := map[string]dbus.Variant{}
	for k, v := range ad.ServiceData {
		serviceData[k] = dbus.MakeVariant(v)
	}
	advertProps := map[string]*prop.Prop{
		"Type":         ro("peripheral"),
		"ServiceUUIDs": ro(ad.ServiceUUIDs),
		"ServiceData":  ro(serviceData),
		// Discoverable puts the LE General Discoverable flag in the advertisement. Without it Windows
		// (its Add a device list and Chrome's Web Bluetooth picker) skips the device; Android shows it
		// either way (techo5-dot#122). The adapter itself stays non-discoverable.
		"Discoverable": ro(true),
	}
	if ad.LocalName != "" {
		advertProps["LocalName"] = ro(ad.LocalName)
	}

	for path, ifcs := range p.objects {
		props, err := prop.Export(p.conn, path, toMap(ifcs))
		if err != nil {
			return err
		}
		p.props[path] = props
	}
	advProps, err := prop.Export(p.conn, p.advert, prop.Map{advertIfc: advertProps})
	if err != nil {
		return err
	}
	p.props[p.advert] = advProps
	if err := p.conn.Export(advert{}, p.advert, advertIfc); err != nil {
		return err
	}
	return p.conn.Export(manager{p}, p.root, objMgrIfc)
}

// Set changes a characteristic's value, which reaches a central that asked to be notified of it.
func (p *Peripheral) Set(uuid string, value []byte) {
	p.mu.Lock()
	c, ok := p.chars[strings.ToLower(uuid)]
	closed := p.closed
	p.mu.Unlock()
	if !ok || closed {
		return
	}
	p.props[c.path].SetMust(gattCharIfc, "Value", append([]byte(nil), value...))
}

// EnablePairing opens a temporary Just Works (NoInputNoOutput) BLE-only pairing window on this
// peripheral's adapter: snapshots pre-existing bonded devices, sets a bounded PairableTimeout and
// Pairable on (without making the adapter Discoverable), then registers a NoInputNoOutput Agent1
// under a unique path and activates it only once setup completes. DisablePairing and Close tear it
// down again and remove any device bonded during the window (LE or Classic).
func (p *Peripheral) EnablePairing() error {
	needRetry := false
	defer func() {
		if needRetry {
			retryDisablePairable(p.conn, p.adapter)
		}
	}()

	pairingMu.Lock()
	defer pairingMu.Unlock()

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return errors.New("bluez: peripheral closed")
	}
	if p.pairing {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
	defer cancel()

	preBonded, err := bondedDevicesOn(ctx, p.conn, p.adapter)
	if err != nil {
		return fmt.Errorf("bluez: list bonded devices: %w", err)
	}

	rollbackAdapter := func() {
		rbCtx, rbCancel := context.WithTimeout(context.Background(), dbusCallTimeout)
		if tryDisablePairableLocked(rbCtx, p.conn, p.adapter) {
			needRetry = true
		}
		rbCancel()
	}

	adapter := p.conn.Object(service, p.adapter)
	if err := adapter.CallWithContext(ctx, propsIfc+".Set", 0, adapterIfc, "PairableTimeout", dbus.MakeVariant(peripheralPairableTimeout)).Err; err != nil {
		return fmt.Errorf("bluez: set pairable timeout: %w", err)
	}
	if err := adapter.CallWithContext(ctx, propsIfc+".Set", 0, adapterIfc, "Pairable", dbus.MakeVariant(true)).Err; err != nil {
		if isPairableSetUncertain(err) {
			rollbackAdapter()
		} else if pairableHolders[p.adapter] == 0 && adapterDiscoverable[p.adapter] == 0 {
			rbCtx, rbCancel := context.WithTimeout(context.Background(), dbusCallTimeout)
			_ = adapter.CallWithContext(rbCtx, propsIfc+".Set", 0, adapterIfc, "PairableTimeout", dbus.MakeVariant(defaultPairableTimeout)).Err
			rbCancel()
		}
		return fmt.Errorf("bluez: set pairable: %w", err)
	}

	// Register the NoInputNoOutput agent only after adapter setup succeeds, under a unique path
	// per window, and keep it closed until RequestDefaultAgent succeeds.
	path := dbus.ObjectPath(fmt.Sprintf("%s/agent%d", p.root, peripheralAgentSeq.Add(1)))
	ag := &justWorksAgent{conn: p.conn}
	if err := p.conn.Export(ag, path, agentIfc); err != nil {
		rollbackAdapter()
		return fmt.Errorf("bluez: export peripheral agent: %w", err)
	}
	mgr := p.conn.Object(service, "/org/bluez")
	if err := mgr.CallWithContext(ctx, agentMgrIfc+".RegisterAgent", 0, path, "NoInputNoOutput").Err; err != nil {
		_ = p.conn.Export(nil, path, agentIfc)
		rollbackAdapter()
		return fmt.Errorf("bluez: register peripheral agent: %w", err)
	}
	if len(adapterDiscoverable) == 0 {
		if err := mgr.CallWithContext(ctx, agentMgrIfc+".RequestDefaultAgent", 0, path).Err; err != nil {
			rbCtx, rbCancel := context.WithTimeout(context.Background(), dbusCallTimeout)
			_ = mgr.CallWithContext(rbCtx, agentMgrIfc+".UnregisterAgent", 0, path).Err
			_ = p.conn.Export(nil, path, agentIfc)
			restoreDefaultAgentLocked(rbCtx)
			rbCancel()
			rollbackAdapter()
			return fmt.Errorf("bluez: default peripheral agent: %w", err)
		}
	}

	ag.setOpen(true)

	approvedMu.Lock()
	openPeripherals++
	approvedMu.Unlock()

	pairableHolders[p.adapter]++
	windowsOpen[p.adapter]++
	activePeripheralAg = append(activePeripheralAg, activeAgent{conn: p.conn, path: path})
	p.mu.Lock()
	p.pairing = true
	p.agent = path
	p.agentObj = ag
	p.preBonded = preBonded
	p.mu.Unlock()
	return nil
}

// DisablePairing closes the temporary Just Works pairing window opened by EnablePairing: closes
// and unregisters the NoInputNoOutput agent, restores any registered Adapter agent as default,
// leaves any device bonded during the window (LE or Classic) for Close to remove, and turns Pairable off again (retrying on
// transient D-Bus errors) unless another holder or Bluetooth audio's Discoverable mode is active.
// It is idempotent and also runs from Close.
func (p *Peripheral) DisablePairing() {
	pairingMu.Lock()

	p.mu.Lock()
	if !p.pairing {
		p.mu.Unlock()
		pairingMu.Unlock()
		return
	}
	p.pairing = false
	path := p.agent
	ag := p.agentObj
	preBonded := p.preBonded
	p.agent = ""
	p.agentObj = nil
	p.preBonded = nil
	p.mu.Unlock()

	if ag != nil {
		ag.setOpen(false)
	}
	if pairableHolders[p.adapter] > 0 {
		pairableHolders[p.adapter]--
		if pairableHolders[p.adapter] == 0 {
			delete(pairableHolders, p.adapter)
		}
	}
	if windowsOpen[p.adapter] > 0 {
		windowsOpen[p.adapter]--
		if windowsOpen[p.adapter] == 0 {
			delete(windowsOpen, p.adapter)
		}
	}
	removeActivePeripheralAgentLocked(path)

	ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)

	mgr := p.conn.Object(service, "/org/bluez")
	if err := mgr.CallWithContext(ctx, agentMgrIfc+".UnregisterAgent", 0, path).Err; err != nil && !bluezError(err, "DoesNotExist") {
		slog.Warn("bluez: could not unregister peripheral agent", "path", path, "err", err)
	}
	_ = p.conn.Export(nil, path, agentIfc)
	restoreDefaultAgentLocked(ctx)

	// The approvals the owner gives meanwhile (btaudio's agent, the wall clock) keep being recorded
	// until the sweep runs at Close, so a pairing approved after the window stopped taking its own
	// is not swept with the window's.
	p.mu.Lock()
	p.sweep = func(ctx context.Context) {
		approvedMu.Lock()
		approved := make(map[dbus.ObjectPath]bool, len(adapterApproved))
		for k := range adapterApproved {
			approved[k] = true
		}
		if openPeripherals > 0 {
			openPeripherals--
			if openPeripherals == 0 {
				clear(adapterApproved)
			}
		}
		approvedMu.Unlock()
		removeBondedDuringWindow(ctx, p.conn, p.adapter, preBonded, approved)
	}
	p.mu.Unlock()

	needRetry := tryDisablePairableLocked(ctx, p.conn, p.adapter)
	cancel()
	pairingMu.Unlock()

	if !needRetry {
		return
	}
	retryDisablePairable(p.conn, p.adapter)
}

func removeActivePeripheralAgentLocked(path dbus.ObjectPath) {
	for i := len(activePeripheralAg) - 1; i >= 0; i-- {
		if activePeripheralAg[i].path == path {
			activePeripheralAg = append(activePeripheralAg[:i], activePeripheralAg[i+1:]...)
			return
		}
	}
}

func restoreDefaultAgentLocked(ctx context.Context) {
	if len(adapterDiscoverable) > 0 {
		if registeredAdapter != nil {
			if err := registeredAdapter.conn.Object(service, "/org/bluez").CallWithContext(ctx, agentMgrIfc+".RequestDefaultAgent", 0, agentPath).Err; err != nil {
				slog.Warn("bluez: could not restore default pairing agent", "err", err)
			}
		}
		return
	}
	if len(activePeripheralAg) > 0 {
		top := activePeripheralAg[len(activePeripheralAg)-1]
		if err := top.conn.Object(service, "/org/bluez").CallWithContext(ctx, agentMgrIfc+".RequestDefaultAgent", 0, top.path).Err; err != nil {
			slog.Warn("bluez: could not restore peripheral default agent", "path", top.path, "err", err)
		}
		return
	}
	if registeredAdapter != nil {
		if err := registeredAdapter.conn.Object(service, "/org/bluez").CallWithContext(ctx, agentMgrIfc+".RequestDefaultAgent", 0, agentPath).Err; err != nil {
			slog.Warn("bluez: could not restore default pairing agent", "err", err)
		}
	}
}

// isPairableSetUncertain reports whether a failed Set("Pairable", true) call may still have been
// applied by bluetoothd (timeout, cancellation, D-Bus NoReply/Timeout, or transport error) rather
// than explicitly rejected with a D-Bus error reply.
func isPairableSetUncertain(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var de dbus.Error
	if !errors.As(err, &de) {
		return true
	}
	return de.Name == "org.freedesktop.DBus.Error.NoReply" || de.Name == "org.freedesktop.DBus.Error.Timeout"
}

// tryDisablePairableLocked attempts to turn Pairable off on adapter if no holder or
// Discoverable session is active. Must be called with pairingMu held; returns true when disabling
// failed and the caller should run retryDisablePairable after releasing pairingMu.
func tryDisablePairableLocked(ctx context.Context, conn *dbus.Conn, adapter dbus.ObjectPath) bool {
	if pairableHolders[adapter] > 0 || adapterDiscoverable[adapter] > 0 {
		return false
	}
	if err := disableAdapterPairableLocked(ctx, conn.Object(service, adapter)); err != nil {
		slog.Warn("bluez: could not turn adapter pairable off, retrying", "adapter", adapter, "err", err)
		return true
	}
	return false
}

// disableAdapterPairableLocked turns Pairable off and restores defaultPairableTimeout on adapter
// if Discoverable is false. Must be called with pairingMu held and no active Pairable holders on
// this adapter. Returns an error if Discoverable cannot be read or Pairable cannot be cleared.
func disableAdapterPairableLocked(ctx context.Context, adapter dbus.BusObject) error {
	disc, err := adapterBool(ctx, adapter, "Discoverable")
	if err != nil {
		return fmt.Errorf("read Discoverable: %w", err)
	}
	if disc {
		return nil
	}
	if err := adapter.CallWithContext(ctx, propsIfc+".Set", 0, adapterIfc, "Pairable", dbus.MakeVariant(false)).Err; err != nil {
		return fmt.Errorf("set Pairable false: %w", err)
	}
	if err := adapter.CallWithContext(ctx, propsIfc+".Set", 0, adapterIfc, "PairableTimeout", dbus.MakeVariant(defaultPairableTimeout)).Err; err != nil {
		slog.Debug("bluez: could not restore pairable timeout", "adapter", adapter.Path(), "err", err)
	}
	return nil
}

// retryDisablePairable tries again to turn Pairable off on adapter, a few times here and then in the
// background. Must be called without pairingMu.
func retryDisablePairable(conn *dbus.Conn, adapter dbus.ObjectPath) {
	retries := disablePairableRetries
	delay := disablePairableRetryDelay
	for attempt := 0; attempt < retries; attempt++ {
		time.Sleep(delay)
		pairingMu.Lock()
		if pairableHolders[adapter] > 0 || adapterDiscoverable[adapter] > 0 {
			pairingMu.Unlock()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
		err := disableAdapterPairableLocked(ctx, conn.Object(service, adapter))
		cancel()
		pairingMu.Unlock()
		if err == nil {
			return
		}
		slog.Warn("bluez: retry turning adapter pairable off failed", "adapter", adapter, "attempt", attempt+1, "err", err)
	}
	// Still failing after synchronous retries (for example, bluetoothd restarting or hci0 reset).
	// Hand off to a bounded background retry on a fresh bus connection (Close may close conn).
	schedulePairableCleanup(adapter)
}

func schedulePairableCleanup(adapterPath dbus.ObjectPath) {
	pairingMu.Lock()
	if pairableCleanupBusy[adapterPath] {
		pairingMu.Unlock()
		return
	}
	pairableCleanupBusy[adapterPath] = true
	pairingMu.Unlock()

	bgRetry := disablePairableBgRetry
	bgLimit := disablePairableBgLimit
	callTimeout := dbusCallTimeout

	go func() {
		defer func() {
			pairingMu.Lock()
			delete(pairableCleanupBusy, adapterPath)
			pairingMu.Unlock()
		}()
		deadline := time.Now().Add(bgLimit)
		t := time.NewTicker(bgRetry)
		defer t.Stop()
		for range t.C {
			pairingMu.Lock()
			if pairableHolders[adapterPath] > 0 || adapterDiscoverable[adapterPath] > 0 {
				pairingMu.Unlock()
				return
			}
			pairingMu.Unlock()

			ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
			err := clearAdapterPairable(ctx, adapterPath)
			cancel()
			if err == nil || errors.Is(err, ErrPairingActive) {
				return
			}
			if time.Now().After(deadline) {
				slog.Warn("bluez: gave up clearing adapter pairable after retries", "adapter", adapterPath, "err", err)
				return
			}
			slog.Debug("bluez: background pairable cleanup retry failed", "adapter", adapterPath, "err", err)
		}
	}()
}

func clearAdapterPairable(ctx context.Context, adapterPath dbus.ObjectPath) error {
	conn, err := SystemBus()
	if err != nil {
		return fmt.Errorf("system bus: %w", err)
	}
	defer conn.Close()

	pairingMu.Lock()
	defer pairingMu.Unlock()
	if pairableHolders[adapterPath] > 0 || adapterDiscoverable[adapterPath] > 0 {
		return ErrPairingActive
	}
	return disableAdapterPairableLocked(ctx, conn.Object(service, adapterPath))
}

// Close tears down any temporary pairing window, unregisters the advertisement and the service,
// and lets the bus go.
func (p *Peripheral) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()

	p.DisablePairing()

	// The bonds the window made go now, with the window: a central still reading the result was
	// connected until here.
	p.mu.Lock()
	sweep := p.sweep
	p.sweep = nil
	p.mu.Unlock()
	if sweep != nil {
		pairingMu.Lock()
		ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
		sweep(ctx)
		cancel()
		pairingMu.Unlock()
	}

	adapter := p.conn.Object(service, p.adapter)
	if p.advertising {
		_ = adapter.Call(advertMgrIfc+".UnregisterAdvertisement", 0, p.advert).Err
	}
	_ = adapter.Call(gattMgrIfc+".UnregisterApplication", 0, p.root).Err
	return p.conn.Close()
}

// ClearPairable turns Pairable off on any adapter left pairable outside a pairing window (for
// example after a crash during an Improv session) and restores defaultPairableTimeout. It leaves
// adapters alone when Discoverable is on (Bluetooth audio pairing mode) or when an in-process
// pairing holder (Peripheral or Adapter.SetPairable) is active, returning ErrPairingActive in the
// latter case so callers know cleanup was deferred rather than completed.
func ClearPairable(ctx context.Context) error {
	if err := starting(time.Now()); err != nil {
		return err
	}
	conn, err := SystemBus()
	if err != nil {
		return fmt.Errorf("system bus: %w", err)
	}
	defer conn.Close()

	pairingMu.Lock()
	defer pairingMu.Unlock()

	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := conn.Object(service, "/").CallWithContext(ctx, objMgrIfc+".GetManagedObjects", 0).Store(&objs); err != nil {
		return fmt.Errorf("bluez: managed objects: %w", err)
	}
	var adapters []dbus.ObjectPath
	for path, ifcs := range objs {
		if _, ok := ifcs[adapterIfc]; ok {
			adapters = append(adapters, path)
		}
	}
	if len(adapters) == 0 {
		return errors.New("bluez: no adapter")
	}
	sort.Slice(adapters, func(i, j int) bool { return adapters[i] < adapters[j] })
	var firstErr error
	activeSkipped := false
	for _, path := range adapters {
		if pairableHolders[path] > 0 {
			activeSkipped = true
			continue
		}
		if adapterDiscoverable[path] > 0 {
			continue
		}
		props := objs[path][adapterIfc]
		if propBool(props, "Discoverable") {
			continue
		}
		pairable := true
		if v, ok := props["Pairable"]; ok {
			pairable, _ = v.Value().(bool)
		}
		timeout := defaultPairableTimeout
		if v, ok := props["PairableTimeout"]; ok {
			timeout, _ = v.Value().(uint32)
		}
		adapter := conn.Object(service, path)
		if !pairable {
			if timeout == 0 {
				_ = adapter.CallWithContext(ctx, propsIfc+".Set", 0, adapterIfc, "PairableTimeout", dbus.MakeVariant(defaultPairableTimeout)).Err
			}
			continue
		}
		if err := adapter.CallWithContext(ctx, propsIfc+".Set", 0, adapterIfc, "Pairable", dbus.MakeVariant(false)).Err; err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("bluez: clear pairable on %s: %w", path, err)
			}
			continue
		}
		_ = adapter.CallWithContext(ctx, propsIfc+".Set", 0, adapterIfc, "PairableTimeout", dbus.MakeVariant(defaultPairableTimeout)).Err
		slog.Info("bluez: cleared leftover pairable state on adapter", "adapter", path)
	}
	if firstErr != nil {
		return firstErr
	}
	if activeSkipped {
		return ErrPairingActive
	}
	return nil
}

func adapterBool(ctx context.Context, adapter dbus.BusObject, propName string) (bool, error) {
	var v dbus.Variant
	if err := adapter.CallWithContext(ctx, propsIfc+".Get", 0, adapterIfc, propName).Store(&v); err != nil {
		return false, err
	}
	b, _ := v.Value().(bool)
	return b, nil
}

func propBool(props map[string]dbus.Variant, name string) bool {
	v, ok := props[name]
	if !ok {
		return false
	}
	b, _ := v.Value().(bool)
	return b
}

func deviceIsBonded(props map[string]dbus.Variant) bool {
	return propBool(props, "Paired") || propBool(props, "Bonded")
}

func bondedDevicesOn(ctx context.Context, conn *dbus.Conn, adapter dbus.ObjectPath) (map[dbus.ObjectPath]bool, error) {
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := conn.Object(service, "/").CallWithContext(ctx, objMgrIfc+".GetManagedObjects", 0).Store(&objs); err != nil {
		return nil, err
	}
	prefix := string(adapter) + "/"
	out := map[dbus.ObjectPath]bool{}
	for path, ifcs := range objs {
		if !strings.HasPrefix(string(path), prefix) {
			continue
		}
		if props, ok := ifcs[deviceIfc]; ok && deviceIsBonded(props) {
			out[path] = true
		}
	}
	return out, nil
}

func removeBondedDuringWindow(ctx context.Context, conn *dbus.Conn, adapter dbus.ObjectPath, preBonded, approved map[dbus.ObjectPath]bool) {
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := conn.Object(service, "/").CallWithContext(ctx, objMgrIfc+".GetManagedObjects", 0).Store(&objs); err != nil {
		slog.Warn("bluez: could not inspect bonded devices on window close", "adapter", adapter, "err", err)
		return
	}
	prefix := string(adapter) + "/"
	adapterObj := conn.Object(service, adapter)
	for path, ifcs := range objs {
		if !strings.HasPrefix(string(path), prefix) {
			continue
		}
		props, ok := ifcs[deviceIfc]
		if !ok || !deviceIsBonded(props) {
			continue
		}
		if preBonded[path] || approved[path] {
			continue
		}
		// Every bond the window made goes, LE ones too: whether a peer is LE cannot be told reliably
		// without bluetoothd's -E (a BR/EDR peer reads "public", and its other signs are the peer's
		// own to set), and an LE Secure Connections bond can carry a derived Classic link key that
		// btaudio's agent would then let play audio. The phone that did the setup needs no bond after.
		if err := adapterObj.CallWithContext(ctx, adapterIfc+".RemoveDevice", 0, path).Err; err != nil {
			slog.Warn("bluez: could not remove a device bonded during the setup window", "adapter", adapter, "device", path, "err", err)
		} else {
			slog.Info("bluez: removed a device bonded during the setup window", "adapter", adapter, "device", path)
		}
	}
}

// isLEPairingDevice reports whether the BlueZ device object at path is pairing over LE rather than
// BR/EDR. Fails closed on any D-Bus error.
func isLEPairingDevice(ctx context.Context, conn *dbus.Conn, path dbus.ObjectPath) bool {
	obj := conn.Object(service, path)
	ifcs := map[string]map[string]dbus.Variant{}

	var devProps map[string]dbus.Variant
	if err := obj.CallWithContext(ctx, propsIfc+".GetAll", 0, deviceIfc).Store(&devProps); err != nil {
		slog.Warn("bluez: could not read device properties during pairing check", "device", string(path), "err", err)
		return false
	}
	ifcs[deviceIfc] = devProps

	var bredrProps map[string]dbus.Variant
	if err := obj.CallWithContext(ctx, propsIfc+".GetAll", 0, bearerBREDRIfc).Store(&bredrProps); err == nil {
		ifcs[bearerBREDRIfc] = bredrProps
	}
	var leProps map[string]dbus.Variant
	if err := obj.CallWithContext(ctx, propsIfc+".GetAll", 0, bearerLEIfc).Store(&leProps); err == nil {
		ifcs[bearerLEIfc] = leProps
	}
	return isLEFromInterfaces(ifcs, true)
}

// isLEFromInterfaces determines whether a BlueZ device object represents an LE-only peer.
//
// In BlueZ 5.86, org.bluez.Bearer.LE1 and org.bluez.Bearer.BREDR1 expose exact per-bearer
// Connected/Paired/Bonded state when bluetoothd runs with -E (experimental). Without -E (TECHO5's
// configuration), those interfaces are absent and org.bluez.Device1 properties are checked instead:
// AddressType must be "random" or "public", and any BR/EDR indicator (non-zero Class from
// HCI_Connection_Request/EIR, LegacyPairing, or BR/EDR profile/protocol UUIDs) is rejected.
func isLEFromInterfaces(ifcs map[string]map[string]dbus.Variant, forPairing bool) bool {
	bredr, hasBREDR := ifcs[bearerBREDRIfc]
	le, hasLE := ifcs[bearerLEIfc]
	if hasBREDR || hasLE {
		if hasBREDR {
			if forPairing {
				if propBool(bredr, "Connected") || propBool(bredr, "Paired") || propBool(bredr, "Bonded") {
					return false
				}
			} else if propBool(bredr, "Paired") || propBool(bredr, "Bonded") {
				return false
			}
		}
		if hasLE {
			if forPairing {
				return propBool(le, "Connected")
			}
			return propBool(le, "Paired") || propBool(le, "Bonded")
		}
		return false
	}
	dev, ok := ifcs[deviceIfc]
	if !ok {
		return false
	}
	return isLEFromDeviceProps(dev)
}

func isLEFromDeviceProps(props map[string]dbus.Variant) bool {
	if len(props) == 0 {
		return false
	}
	addrType, _ := props["AddressType"].Value().(string)
	if addrType != "random" && addrType != "public" {
		return false
	}
	if v, ok := props["Class"]; ok {
		if class, _ := v.Value().(uint32); class != 0 {
			return false
		}
	}
	if propBool(props, "LegacyPairing") {
		return false
	}
	if uuids, ok := props["UUIDs"].Value().([]string); ok {
		for _, u := range uuids {
			if isBREDRUUID(u) {
				return false
			}
		}
	}
	return true
}

// isBREDRUUID reports whether u is a Bluetooth SIG 16-bit BR/EDR protocol or service class UUID
// (RFCOMM/BNEP/HIDP/AVCTP/AVDTP, SDP, or service classes 0x1100-0x14ff such as A2DP, AVRCP, HFP,
// HSP, SPP, OBEX, Classic HID, and PnP). GATT/LE services (0x1800-0x18ff) and vendor 128-bit UUIDs
// return false.
func isBREDRUUID(u string) bool {
	u = strings.ToLower(u)
	if len(u) != 36 || !strings.HasPrefix(u, "0000") || !strings.HasSuffix(u, "-0000-1000-8000-00805f9b34fb") {
		return false
	}
	id, err := strconv.ParseUint(u[4:8], 16, 16)
	if err != nil {
		return false
	}
	switch {
	case id == 0x0003 || id == 0x000f || id == 0x0011 || id == 0x0017 || id == 0x0019:
		return true
	case id >= 0x1000 && id <= 0x1002:
		return true
	case id >= 0x1100 && id <= 0x14ff:
		return true
	default:
		return false
	}
}

// justWorksAgent is a temporary org.bluez.Agent1 registered with capability NoInputNoOutput for
// the duration of a Peripheral pairing window (Improv Wi-Fi setup). It stays closed until setup
// completes, accepts Just Works authorization and zero-passkey confirmation only for LE peers
// while open, refuses PIN/passkey flows, and unconditionally refuses AuthorizeService.
type justWorksAgent struct {
	mu   sync.Mutex
	open bool
	conn *dbus.Conn
}

func (g *justWorksAgent) setOpen(on bool) {
	g.mu.Lock()
	g.open = on
	g.mu.Unlock()
}

func (g *justWorksAgent) state() (bool, *dbus.Conn) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open, g.conn
}

func (g *justWorksAgent) isOpen() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.open
}

func (*justWorksAgent) Release() *dbus.Error { return nil }
func (*justWorksAgent) Cancel() *dbus.Error  { return nil }

func (g *justWorksAgent) RequestPinCode(path dbus.ObjectPath) (string, *dbus.Error) {
	slog.Warn("bluez: refused PIN request on NoInputNoOutput peripheral agent", "device", string(path))
	return "", rejected("no input capability")
}

func (g *justWorksAgent) DisplayPinCode(path dbus.ObjectPath, _ string) *dbus.Error {
	slog.Warn("bluez: refused PIN display on NoInputNoOutput peripheral agent", "device", string(path))
	return rejected("no output capability")
}

func (g *justWorksAgent) RequestPasskey(path dbus.ObjectPath) (uint32, *dbus.Error) {
	slog.Warn("bluez: refused passkey request on NoInputNoOutput peripheral agent", "device", string(path))
	return 0, rejected("no input capability")
}

func (g *justWorksAgent) DisplayPasskey(path dbus.ObjectPath, _ uint32, _ uint16) *dbus.Error {
	slog.Warn("bluez: refused passkey display on NoInputNoOutput peripheral agent", "device", string(path))
	return rejected("no output capability")
}

func (g *justWorksAgent) RequestConfirmation(path dbus.ObjectPath, passkey uint32) *dbus.Error {
	open, conn := g.state()
	if !open || conn == nil {
		return rejected("pairing window closed")
	}
	if passkey != 0 {
		slog.Warn("bluez: refused non-zero passkey confirmation on NoInputNoOutput peripheral agent", "device", string(path))
		return rejected("no input or display capability")
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
	le := isLEPairingDevice(ctx, conn, path)
	cancel()
	if !le {
		slog.Warn("bluez: refused non-LE pairing confirmation on peripheral agent", "device", string(path))
		return rejected("BR/EDR pairing not allowed during setup window")
	}
	if !g.isOpen() {
		return rejected("pairing window closed")
	}
	slog.Info("bluez: accepted Just Works LE pairing confirmation", "device", string(path))
	return nil
}

func (g *justWorksAgent) RequestAuthorization(path dbus.ObjectPath) *dbus.Error {
	open, conn := g.state()
	if !open || conn == nil {
		return rejected("pairing window closed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
	le := isLEPairingDevice(ctx, conn, path)
	cancel()
	if !le {
		slog.Warn("bluez: refused non-LE pairing authorization on peripheral agent", "device", string(path))
		return rejected("BR/EDR pairing not allowed during setup window")
	}
	if !g.isOpen() {
		return rejected("pairing window closed")
	}
	slog.Info("bluez: accepted Just Works LE pairing authorization", "device", string(path))
	return nil
}

func (g *justWorksAgent) AuthorizeService(path dbus.ObjectPath, uuid string) *dbus.Error {
	slog.Warn("bluez: refused service authorization on peripheral agent", "device", string(path), "uuid", uuid)
	return rejected("profile not authorized")
}

// value is the characteristic's value now, as its Value property holds it.
func (c *charObj) value() []byte {
	v, err := c.p.props[c.path].Get(gattCharIfc, "Value")
	if err != nil {
		return nil
	}
	b, _ := v.Value().([]byte)
	return b
}

// ReadValue is bluetoothd asking for the value on a central's behalf, from the offset it asks for:
// a value longer than the link's MTU is read in pieces.
func (c *charObj) ReadValue(options map[string]dbus.Variant) ([]byte, *dbus.Error) {
	b := c.value()
	if v, ok := options["offset"]; ok {
		if off, ok := v.Value().(uint16); ok {
			if int(off) > len(b) {
				return nil, dbus.NewError("org.bluez.Error.InvalidOffset", nil)
			}
			b = b[off:]
		}
	}
	return b, nil
}

// WriteValue is a central's write.
func (c *charObj) WriteValue(value []byte, options map[string]dbus.Variant) *dbus.Error {
	if c.write == nil {
		return dbus.NewError("org.bluez.Error.NotPermitted", nil)
	}
	c.write(append([]byte(nil), value...))
	return nil
}

// StartNotify and StopNotify need nothing done: bluetoothd forwards a Value change to whichever
// centrals have notifications on.
func (c *charObj) StartNotify() *dbus.Error { return nil }
func (c *charObj) StopNotify() *dbus.Error  { return nil }

// manager is the ObjectManager on the root, which is how bluetoothd reads the service.
type manager struct{ p *Peripheral }

func (m manager) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	out := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{}
	for path, ifcs := range m.p.objects {
		out[path] = map[string]map[string]dbus.Variant{}
		for ifc := range ifcs {
			all, err := m.p.props[path].GetAll(ifc)
			if err != nil {
				return nil, err
			}
			out[path][ifc] = all
		}
	}
	return out, nil
}

// advert is the advertisement object's one method: bluetoothd letting go of it on its own.
type advert struct{}

func (advert) Release() *dbus.Error { return nil }

func ro(v any) *prop.Prop { return &prop.Prop{Value: v, Emit: prop.EmitFalse} }

func toMap(ifcs map[string]map[string]*prop.Prop) prop.Map {
	m := prop.Map{}
	for k, v := range ifcs {
		m[k] = v
	}
	return m
}
