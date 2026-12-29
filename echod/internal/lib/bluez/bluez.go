//go:build linux

// Package bluez talks to bluetoothd over D-Bus: the adapter's modes, the devices it knows or is
// finding, pairing and connecting them, and a pairing agent that says yes.
//
// This is the classic (BR/EDR) side of the radio for earbuds and speakers. The BLE proxy is a
// different thing on a different path (hardware/ble) and must not run at the same time.
package bluez

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
)

const (
	service      = "org.bluez"
	adapterIfc   = "org.bluez.Adapter1"
	deviceIfc    = "org.bluez.Device1"
	playerIfc    = "org.bluez.MediaPlayer1"
	controlIfc   = "org.bluez.MediaControl1"
	transportIfc = "org.bluez.MediaTransport1"
	agentIfc     = "org.bluez.Agent1"
	agentMgrIfc  = "org.bluez.AgentManager1"
	propsIfc     = "org.freedesktop.DBus.Properties"
	objMgrIfc    = "org.freedesktop.DBus.ObjectManager"

	agentPath = dbus.ObjectPath("/org/techo5/agent")

	// AudioSink is the A2DP sink service class: something that plays what it is sent.
	AudioSink = "0000110b-0000-1000-8000-00805f9b34fb"
	// AudioSource is the A2DP source service class: something that sends audio, a phone.
	AudioSource = "0000110a-0000-1000-8000-00805f9b34fb"
	// HIDClassic and HIDOverGATT are the classic Bluetooth HID and BLE HOGP service classes.
	HIDClassic  = "00001124-0000-1000-8000-00805f9b34fb"
	HIDOverGATT = "00001812-0000-1000-8000-00805f9b34fb"
)

// SystemBus is where bluetoothd is. Set from the environment if it is somewhere else.
func SystemBus() (*dbus.Conn, error) {
	if addr := os.Getenv("DBUS_SYSTEM_BUS_ADDRESS"); addr != "" {
		return dbus.Connect(addr)
	}
	for _, p := range []string{"/run/dbus/system_bus_socket", "/var/run/dbus/system_bus_socket"} {
		if _, err := os.Stat(p); err == nil {
			return dbus.Connect("unix:path=" + p)
		}
	}
	return dbus.SystemBus()
}

// Device is one remote the adapter knows about.
type Device struct {
	Path        dbus.ObjectPath
	Address     string
	AddressType string // "public" or "random"
	Name        string
	Icon        string
	RSSI        int16
	Paired      bool
	Trusted     bool
	Connected   bool
	AudioSink   bool // offers A2DP sink: earbuds, a speaker
	HID         bool // offers classic HID or BLE HOGP: a game controller or keyboard

	// What the last advertisement carried, for the proxy.
	UUIDs            []string
	ManufacturerData map[uint16][]byte
	ServiceData      map[string][]byte
}

// Adapter is hci0 as bluetoothd presents it.
type Adapter struct {
	conn *dbus.Conn
	path dbus.ObjectPath
	obj  dbus.BusObject

	// Changed fires when a device appears, goes, or changes, but not when it is only heard again
	// (that is Advertised); listeners must not block.
	Changed hook.Hook[struct{}]

	// Advertised fires with a device every time one is heard from: it appeared, or its signal or
	// advertising data changed. Listeners must not block.
	Advertised hook.Hook[Device]

	// PlayerChanged fires when a device's AVRCP player (a phone playing to this one) says it is
	// playing or not. Listeners must not block.
	PlayerChanged hook.Hook[PlayerStatus]

	// TrackChanged fires when the song a device's AVRCP player says it is on changes, or what it is
	// doing with it: its Track, Status or Position (PlayerTrack). Listeners must not block.
	TrackChanged hook.Hook[PlayerTrack]

	// Returned fires when bluetoothd puts the adapter back at its path: a new hci0 under the same name,
	// as a bridge that restarted brings up (techo5-lib.sh t5_bt_again). What was set on the controller
	// before, rather than kept by bluetoothd, is gone. Listeners must not block.
	Returned hook.Hook[struct{}]

	mu      sync.Mutex
	devices map[dbus.ObjectPath]*Device
	// players is the AVRCP side of what bluetoothd exports, as GetManagedObjects gives it but only
	// that: each device's MediaControl1 with the Player it names, and each MediaPlayer1. A player's
	// Status is followed only for the player Control would ask (playerOf), and so is its song.
	players map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	// songs is each device's song as TrackChanged last gave it (songChangedLocked).
	songs map[dbus.ObjectPath]PlayerTrack
	agent *agent
	ours  *ourPlayer // the device's own media player (OfferPlayer), nil for none
	stop  func()

	// Guarded by pairingMu.
	pairableHolds int
	discoverable  bool
}

// Open connects to bluetoothd and takes the first adapter. It fails while bluetoothd or the
// controller is not there yet; the caller retries.
func Open(ctx context.Context) (*Adapter, error) {
	if err := starting(time.Now()); err != nil {
		return nil, err
	}
	conn, err := SystemBus()
	if err != nil {
		return nil, fmt.Errorf("system bus: %w", err)
	}
	a := &Adapter{conn: conn, devices: map[dbus.ObjectPath]*Device{}, players: map[dbus.ObjectPath]map[string]map[string]dbus.Variant{}}
	if err := a.load(); err != nil {
		conn.Close()
		return nil, err
	}
	if a.path == "" {
		conn.Close()
		return nil, errors.New("bluez: no adapter")
	}
	a.obj = conn.Object(service, a.path)
	if err := a.watch(); err != nil {
		conn.Close()
		return nil, err
	}
	return a, nil
}

// Close lets the bus go.
func (a *Adapter) Close() error {
	if a.stop != nil {
		a.stop()
	}
	pairingMu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
	if a.discoverable {
		a.discoverable = false
		if adapterDiscoverable[a.path] > 0 {
			adapterDiscoverable[a.path]--
			if adapterDiscoverable[a.path] == 0 {
				delete(adapterDiscoverable, a.path)
			}
		}
	}
	if a.pairableHolds > 0 {
		if pairableHolders[a.path] >= a.pairableHolds {
			pairableHolders[a.path] -= a.pairableHolds
		} else {
			pairableHolders[a.path] = 0
		}
		if pairableHolders[a.path] == 0 {
			delete(pairableHolders, a.path)
		}
		a.pairableHolds = 0
		if pairableHolders[a.path] == 0 && adapterDiscoverable[a.path] == 0 {
			_ = disableAdapterPairableLocked(ctx, a.obj)
		}
	}
	if registeredAdapter == a {
		registeredAdapter = nil
	}
	if a.agent != nil {
		_ = a.conn.Object(service, "/org/bluez").CallWithContext(ctx, agentMgrIfc+".UnregisterAgent", 0, agentPath).Err
	}
	cancel()
	pairingMu.Unlock()
	return a.conn.Close()
}

// load reads everything bluetoothd exports: the adapter and the devices under it.
func (a *Adapter) load() error {
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := a.conn.Object(service, "/").Call(objMgrIfc+".GetManagedObjects", 0).Store(&objs); err != nil {
		return fmt.Errorf("bluez: managed objects: %w", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.devices = map[dbus.ObjectPath]*Device{}
	a.players = map[dbus.ObjectPath]map[string]map[string]dbus.Variant{}
	for path, ifcs := range objs {
		if _, ok := ifcs[adapterIfc]; ok && (a.path == "" || path < a.path) {
			a.path = path
		}
		if props, ok := ifcs[deviceIfc]; ok {
			a.devices[path] = deviceFrom(path, props)
		}
		addPlayers(a.players, path, ifcs)
	}
	a.songs = map[dbus.ObjectPath]PlayerTrack{}
	for path := range a.devices {
		if t := songOf(a.players, path); t.Player != "" {
			t.PositionSaid = true // read just now, with the rest
			a.songs[path] = t
		}
	}
	return nil
}

// addPlayers keeps in players what of path's interfaces ifcs playerOf looks at, a MediaControl1's
// Player and a MediaPlayer1 being there, and what songOf reads of the MediaPlayer1.
func addPlayers(players map[dbus.ObjectPath]map[string]map[string]dbus.Variant, path dbus.ObjectPath, ifcs map[string]map[string]dbus.Variant) {
	for _, ifc := range []string{controlIfc, playerIfc} {
		props, ok := ifcs[ifc]
		if !ok {
			continue
		}
		if players[path] == nil {
			players[path] = map[string]map[string]dbus.Variant{}
		}
		kept := map[string]dbus.Variant{}
		if v, ok := props["Player"]; ok && ifc == controlIfc {
			kept["Player"] = v
		}
		if ifc == playerIfc {
			for _, k := range songProps {
				if v, ok := props[k]; ok {
					kept[k] = v
				}
			}
		}
		players[path][ifc] = kept
	}
}

func deviceFrom(path dbus.ObjectPath, props map[string]dbus.Variant) *Device {
	d := &Device{Path: path}
	d.update(props)
	return d
}

func (d *Device) update(props map[string]dbus.Variant) {
	for k, v := range props {
		switch k {
		case "Address":
			d.Address, _ = v.Value().(string)
		case "AddressType":
			d.AddressType, _ = v.Value().(string)
		case "ManufacturerData":
			if m, ok := v.Value().(map[uint16]dbus.Variant); ok {
				d.ManufacturerData = map[uint16][]byte{}
				for k, vv := range m {
					if b, ok := vv.Value().([]byte); ok {
						d.ManufacturerData[k] = b
					}
				}
			}
		case "ServiceData":
			if m, ok := v.Value().(map[string]dbus.Variant); ok {
				d.ServiceData = map[string][]byte{}
				for k, vv := range m {
					if b, ok := vv.Value().([]byte); ok {
						d.ServiceData[k] = b
					}
				}
			}
		case "Name":
			d.Name, _ = v.Value().(string)
		case "Alias":
			if d.Name == "" {
				d.Name, _ = v.Value().(string)
			}
		case "Icon":
			d.Icon, _ = v.Value().(string)
			d.refreshHID()
		case "RSSI":
			d.RSSI, _ = v.Value().(int16)
		case "Paired":
			d.Paired, _ = v.Value().(bool)
		case "Trusted":
			d.Trusted, _ = v.Value().(bool)
		case "Connected":
			d.Connected, _ = v.Value().(bool)
		case "UUIDs":
			if uuids, ok := v.Value().([]string); ok {
				d.UUIDs = uuids
				d.AudioSink = false
				for _, u := range uuids {
					if strings.EqualFold(u, AudioSink) {
						d.AudioSink = true
					}
				}
				d.refreshHID()
			}
		}
	}
}

func (d *Device) refreshHID() {
	switch d.Icon {
	case "input-gaming", "input-keyboard", "input-tablet":
		d.HID = true
		return
	}
	for _, u := range d.UUIDs {
		if strings.EqualFold(u, HIDClassic) || strings.EqualFold(u, HIDOverGATT) {
			d.HID = true
			return
		}
	}
	d.HID = false
}

// InputKind classifies an HID device as "keyboard" or "gamepad".
func (d Device) InputKind() string {
	if d.Icon == "input-keyboard" {
		return "keyboard"
	}
	return "gamepad"
}

// watch follows device changes so Devices stays current without polling.
func (a *Adapter) watch() error {
	// Only bluetoothd's: anything else on the bus may send a PropertiesChanged or an InterfacesAdded
	// that looks like one of these.
	opts := [][]dbus.MatchOption{
		{dbus.WithMatchInterface(objMgrIfc), dbus.WithMatchMember("InterfacesAdded")},
		{dbus.WithMatchInterface(objMgrIfc), dbus.WithMatchMember("InterfacesRemoved")},
		{dbus.WithMatchInterface(propsIfc), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, deviceIfc)},
		{dbus.WithMatchInterface(propsIfc), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, playerIfc)},
		{dbus.WithMatchInterface(propsIfc), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, controlIfc)},
	}
	for _, o := range opts {
		o = append(o, dbus.WithMatchSender(service))
		if err := a.conn.AddMatchSignal(o...); err != nil {
			return fmt.Errorf("bluez: match: %w", err)
		}
	}
	ch := make(chan *dbus.Signal, 64)
	a.conn.Signal(ch)
	ctx, cancel := context.WithCancel(context.Background())
	a.stop = cancel
	go func() {
		for {
			select {
			case <-ctx.Done():
				a.conn.RemoveSignal(ch)
				return
			case s := <-ch:
				if s == nil {
					return
				}
				a.signal(s)
			}
		}
	}()
	return nil
}

// PlayerStatus is a device's AVRCP player saying what it is doing: MediaPlayer1's Status,
// "playing", "paused", "stopped", "forward-seek", "reverse-seek" or "error".
type PlayerStatus struct {
	Device dbus.ObjectPath
	Status string
	Player dbus.ObjectPath // the player that said it
}

// playerStatus reads a player's Status change out of a signal, with the device the player is under
// (BlueZ puts it at the device's path, then avrcp/playerN).
func playerStatus(s *dbus.Signal) (PlayerStatus, bool) {
	if s.Name != propsIfc+".PropertiesChanged" || len(s.Body) < 2 {
		return PlayerStatus{}, false
	}
	if ifc, _ := s.Body[0].(string); ifc != playerIfc {
		return PlayerStatus{}, false
	}
	props, _ := s.Body[1].(map[string]dbus.Variant)
	status, ok := props["Status"].Value().(string)
	if !ok {
		return PlayerStatus{}, false
	}
	return PlayerStatus{Device: deviceOf(s.Path), Status: status, Player: s.Path}, true
}

// deviceOf is the device path an object under it belongs to: /org/bluez/hci0/dev_XX for
// /org/bluez/hci0/dev_XX/avrcp/player0.
func deviceOf(path dbus.ObjectPath) dbus.ObjectPath {
	p := string(path)
	i := strings.Index(p, "/dev_")
	if i < 0 {
		return path
	}
	if j := strings.Index(p[i+1:], "/"); j >= 0 {
		return dbus.ObjectPath(p[:i+1+j])
	}
	return path
}

// ErrNoPlayer is a device with no AVRCP player to ask: not connected, or not a phone that offers
// one.
var ErrNoPlayer = errors.New("bluez: the device has no media player")

// Control asks a device's AVRCP player, a phone playing to this one, to play, pause or skip: method
// is MediaPlayer1's Play, Pause, Next or Previous.
func (a *Adapter) Control(ctx context.Context, device dbus.ObjectPath, method string) error {
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := a.conn.Object(service, "/").CallWithContext(ctx, objMgrIfc+".GetManagedObjects", 0).Store(&objs); err != nil {
		return err
	}
	player, ok := playerOf(objs, device)
	if !ok {
		return ErrNoPlayer
	}
	return a.conn.Object(service, player).CallWithContext(ctx, playerIfc+"."+method, 0).Err
}

// playerOf is the player of device's to ask: the one its MediaControl1 says is the phone's
// addressed player, the app in control, or with none said, the first of its players by path, so the
// same one is asked every time.
func playerOf(objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant, device dbus.ObjectPath) (dbus.ObjectPath, bool) {
	if p, ok := objs[device][controlIfc]["Player"].Value().(dbus.ObjectPath); ok {
		if _, ok := objs[p][playerIfc]; ok {
			return p, true
		}
	}
	var players []string
	for path, ifcs := range objs {
		if _, ok := ifcs[playerIfc]; ok && deviceOf(path) == device {
			players = append(players, string(path))
		}
	}
	if len(players) == 0 {
		return "", false
	}
	sort.Strings(players)
	return dbus.ObjectPath(players[0]), true
}

// AbsoluteVolume reports whether bluetoothd can set device's own volume over AVRCP (absolute
// volume): one of its audio transports has a Volume. BlueZ shows a transport's Volume only once the
// remote has said over AVRCP that it takes one, which can be a few seconds after its audio comes up,
// and never for a speaker that does not.
func (a *Adapter) AbsoluteVolume(device dbus.ObjectPath) (bool, error) {
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := a.conn.Object(service, "/").Call(objMgrIfc+".GetManagedObjects", 0).Store(&objs); err != nil {
		return false, err
	}
	return transportVolume(objs, device), nil
}

// transportVolume is whether any of device's MediaTransport1 objects in objs has a Volume.
func transportVolume(objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant, device dbus.ObjectPath) bool {
	for path, ifcs := range objs {
		props, ok := ifcs[transportIfc]
		if !ok {
			continue
		}
		if dev, _ := props["Device"].Value().(dbus.ObjectPath); dev != device && deviceOf(path) != device {
			continue
		}
		if _, ok := props["Volume"]; ok {
			return true
		}
	}
	return false
}

// advertOnly is a change that is only a device heard again: its signal strength or what it
// advertises. Bluetooth sensors send these many times a second without anything about the device as
// a connection changing, so they go to Advertised alone and not to Changed.
func advertOnly(props map[string]dbus.Variant) bool {
	for k := range props {
		switch k {
		case "RSSI", "TxPower", "ManufacturerData", "ServiceData":
		default:
			return false
		}
	}
	return true
}

func (a *Adapter) signal(s *dbus.Signal) {
	if s.Name == propsIfc+".PropertiesChanged" && len(s.Body) >= 2 {
		if ifc, _ := s.Body[0].(string); ifc == playerIfc {
			a.playerChanged(s)
			return
		}
	}
	changed, returned := false, false
	var heard *Device
	var songs []PlayerTrack
	a.mu.Lock()
	switch s.Name {
	case objMgrIfc + ".InterfacesAdded":
		if len(s.Body) == 2 {
			path, _ := s.Body[0].(dbus.ObjectPath)
			ifcs, _ := s.Body[1].(map[string]map[string]dbus.Variant)
			if _, ok := ifcs[adapterIfc]; ok && path == a.path {
				returned = true
			}
			addPlayers(a.players, path, ifcs)
			if _, ok := ifcs[playerIfc]; ok || ifcs[controlIfc] != nil {
				_, said := ifcs[playerIfc]["Position"]
				if t, ok := a.songChangedLocked(deviceOf(path), said); ok {
					songs = append(songs, t)
				}
			}
			if props, ok := ifcs[deviceIfc]; ok {
				a.devices[path] = deviceFrom(path, props)
				changed = true
				cp := *a.devices[path]
				heard = &cp
			}
		}
	case objMgrIfc + ".InterfacesRemoved":
		if len(s.Body) == 2 {
			path, _ := s.Body[0].(dbus.ObjectPath)
			ifcs, _ := s.Body[1].([]string)
			for _, i := range ifcs {
				if i == deviceIfc {
					delete(a.devices, path)
					delete(a.songs, path)
					changed = true
				}
				if i == controlIfc || i == playerIfc {
					delete(a.players[path], i)
					if len(a.players[path]) == 0 {
						delete(a.players, path)
					}
					if t, ok := a.songChangedLocked(deviceOf(path), false); ok {
						songs = append(songs, t)
					}
				}
			}
		}
	case propsIfc + ".PropertiesChanged":
		if len(s.Body) >= 2 {
			if ifc, _ := s.Body[0].(string); ifc == controlIfc {
				a.controlChanged(s)
				if t, ok := a.songChangedLocked(s.Path, false); ok {
					songs = append(songs, t)
				}
			}
			if ifc, _ := s.Body[0].(string); ifc == deviceIfc {
				if d, ok := a.devices[s.Path]; ok {
					props, _ := s.Body[1].(map[string]dbus.Variant)
					d.update(props)
					changed = !advertOnly(props)
					for _, k := range []string{"RSSI", "ManufacturerData", "ServiceData"} {
						if _, ok := props[k]; ok {
							cp := *d
							heard = &cp
							break
						}
					}
				}
			}
		}
	}
	a.mu.Unlock()
	if returned {
		a.Returned.Emit(struct{}{})
	}
	if changed {
		a.Changed.Emit(struct{}{})
	}
	if heard != nil {
		a.Advertised.Emit(*heard)
	}
	for _, t := range songs {
		a.TrackChanged.Emit(t)
	}
}

// controlChanged keeps a device's MediaControl1 Player current: the phone's addressed player moving
// to another app, or going. Called with mu held.
func (a *Adapter) controlChanged(s *dbus.Signal) {
	if a.players[s.Path] == nil {
		a.players[s.Path] = map[string]map[string]dbus.Variant{}
	}
	ctl := a.players[s.Path][controlIfc]
	if ctl == nil {
		ctl = map[string]dbus.Variant{}
		a.players[s.Path][controlIfc] = ctl
	}
	props, _ := s.Body[1].(map[string]dbus.Variant)
	if v, ok := props["Player"]; ok {
		ctl["Player"] = v
	}
	if len(s.Body) >= 3 {
		gone, _ := s.Body[2].([]string)
		if slices.Contains(gone, "Player") {
			delete(ctl, "Player")
		}
	}
}

// addressed is whether st comes from the player of its device's that Control asks (playerOf): a phone
// has a player for each app that plays, and another app pausing, or one that was never playing here
// saying it is stopped, is not the phone's music pausing. A player not known yet is taken as there.
func (a *Adapter) addressed(st PlayerStatus) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.players[st.Player][playerIfc] == nil {
		if a.players[st.Player] == nil {
			a.players[st.Player] = map[string]map[string]dbus.Variant{}
		}
		a.players[st.Player][playerIfc] = map[string]dbus.Variant{}
	}
	p, ok := playerOf(a.players, st.Device)
	return ok && p == st.Player
}

// DiscoverLE starts (or stops) discovery of Low Energy devices with every advertisement
// reported, duplicates included, which is what a proxy scanning for Home Assistant wants.
func (a *Adapter) DiscoverLE(on bool) error {
	if !on {
		return a.Discover(false)
	}
	filter := map[string]dbus.Variant{
		"Transport":     dbus.MakeVariant("le"),
		"DuplicateData": dbus.MakeVariant(true),
	}
	if err := a.obj.Call(adapterIfc+".SetDiscoveryFilter", 0, filter).Err; err != nil {
		slog.Debug("le discovery filter", "err", err)
	}
	err := a.obj.Call(adapterIfc+".StartDiscovery", 0).Err
	if err != nil && strings.Contains(err.Error(), "InProgress") {
		return nil
	}
	return err
}

// Devices is what the adapter knows, strongest signal first.
func (a *Adapter) Devices() []Device {
	a.mu.Lock()
	out := make([]Device, 0, len(a.devices))
	for _, d := range a.devices {
		out = append(out, *d)
	}
	a.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Connected != out[j].Connected {
			return out[i].Connected
		}
		if out[i].Paired != out[j].Paired {
			return out[i].Paired
		}
		return out[i].RSSI > out[j].RSSI
	})
	return out
}

// Device finds one by address.
func (a *Adapter) Device(address string) (Device, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, d := range a.devices {
		if strings.EqualFold(d.Address, address) {
			return *d, true
		}
	}
	return Device{}, false
}

func (a *Adapter) set(prop string, v any) error {
	return a.obj.Call(propsIfc+".Set", 0, adapterIfc, prop, dbus.MakeVariant(v)).Err
}

func (a *Adapter) setCtx(ctx context.Context, prop string, v any) error {
	return a.obj.CallWithContext(ctx, propsIfc+".Set", 0, adapterIfc, prop, dbus.MakeVariant(v)).Err
}

func (a *Adapter) get(prop string) (dbus.Variant, error) {
	var v dbus.Variant
	err := a.obj.Call(propsIfc+".Get", 0, adapterIfc, prop).Store(&v)
	return v, err
}

func (a *Adapter) getCtx(ctx context.Context, prop string) (dbus.Variant, error) {
	var v dbus.Variant
	err := a.obj.CallWithContext(ctx, propsIfc+".Get", 0, adapterIfc, prop).Store(&v)
	return v, err
}

// Powered turns the controller on or off.
func (a *Adapter) Powered(on bool) error { return a.set("Powered", on) }

// IsPowered reports the controller's state.
func (a *Adapter) IsPowered() bool {
	v, err := a.get("Powered")
	if err != nil {
		return false
	}
	on, _ := v.Value().(bool)
	return on
}

// Alias is the name other devices see.
func (a *Adapter) Alias(name string) error { return a.set("Alias", name) }

// Address is the controller's own.
func (a *Adapter) Address() string {
	v, err := a.get("Address")
	if err != nil {
		return ""
	}
	s, _ := v.Value().(string)
	return s
}

// Pairing makes the adapter findable and willing to bond, or neither. Discoverable mode has no
// timeout of its own here: the caller ends it.
func (a *Adapter) Pairing(on bool) error {
	pairingMu.Lock()
	defer pairingMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
	defer cancel()

	if err := a.setCtx(ctx, "DiscoverableTimeout", uint32(0)); err != nil {
		return err
	}
	if on {
		// A timeout an Improv window or an older release left behind would turn Pairable off under
		// a pairing that is still discoverable; this pairing ends when its caller ends it.
		if err := a.setCtx(ctx, "PairableTimeout", uint32(0)); err != nil {
			return err
		}
		if err := a.setCtx(ctx, "Pairable", true); err != nil {
			a.restoreWindowTimeout()
			return err
		}
		if err := a.setCtx(ctx, "Discoverable", true); err != nil {
			// Roll back Pairable if no other holder or discoverable session needs it.
			if pairableHolders[a.path] == 0 && adapterDiscoverable[a.path] == 0 {
				rbCtx, rbCancel := context.WithTimeout(context.Background(), dbusCallTimeout)
				_ = a.setCtx(rbCtx, "Pairable", false)
				rbCancel()
			}
			a.restoreWindowTimeout()
			return err
		}
		if !a.discoverable {
			a.discoverable = true
			adapterDiscoverable[a.path]++
		}
		// Reclaim btaudio's DisplayYesNo agent as default while btaudio pairing mode is active,
		// so speaker PIN pairing and incoming phone callbacks work even if an Improv window is open.
		if registeredAdapter == a && a.agent != nil {
			if err := a.conn.Object(service, "/org/bluez").CallWithContext(ctx, agentMgrIfc+".RequestDefaultAgent", 0, agentPath).Err; err != nil {
				slog.Warn("bluez: could not reclaim default pairing agent", "err", err)
			}
		}
		return nil
	}

	if err := a.setCtx(ctx, "Discoverable", false); err != nil {
		return err
	}
	if a.discoverable {
		a.discoverable = false
		if adapterDiscoverable[a.path] > 0 {
			adapterDiscoverable[a.path]--
			if adapterDiscoverable[a.path] == 0 {
				delete(adapterDiscoverable, a.path)
			}
		}
	}
	if pairableHolders[a.path] == 0 && adapterDiscoverable[a.path] == 0 {
		if err := a.setCtx(ctx, "Pairable", false); err != nil {
			return err
		}
		if err := a.setCtx(ctx, "PairableTimeout", defaultPairableTimeout); err != nil {
			slog.Debug("bluez: could not restore pairable timeout", "adapter", a.path, "err", err)
		}
	} else {
		a.restoreWindowTimeout()
	}
	// If an Improv peripheral window is still open and no adapter is discoverable, restore its agent.
	if len(activePeripheralAg) > 0 && len(adapterDiscoverable) == 0 {
		top := activePeripheralAg[len(activePeripheralAg)-1]
		if err := top.conn.Object(service, "/org/bluez").CallWithContext(ctx, agentMgrIfc+".RequestDefaultAgent", 0, top.path).Err; err != nil {
			slog.Warn("bluez: could not restore peripheral default agent", "path", top.path, "err", err)
		}
	}
	return nil
}

// restoreWindowTimeout gives a Wi-Fi setup window still open on this adapter its bounded
// PairableTimeout back once no owner pairing keeps it discoverable: Pairing(true) set none, and left
// that way a crash before the window closed would leave the adapter pairable for good. Called with
// pairingMu held.
func (a *Adapter) restoreWindowTimeout() {
	if windowsOpen[a.path] == 0 || adapterDiscoverable[a.path] > 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
	defer cancel()
	if err := a.setCtx(ctx, "PairableTimeout", peripheralPairableTimeout); err != nil {
		slog.Warn("bluez: could not give the setup window its pairable timeout back", "adapter", a.path, "err", err)
	}
}

// SetPairable sets whether the adapter bonds, and says what it was so the caller can put it back. Off,
// a pairing the device starts itself still completes, but the kernel answers it as "no bonding" and
// keeps no key: a peer that asked for a bond can then drop the link (the Echo Wall Clock, techo5#511).
// The agent still refuses pairings nobody asked for, so on for one attempt lets in only that one.
//
// Holders are ref-counted per adapter under pairingMu alongside Peripheral.EnablePairing and
// Adapter.Pairing so concurrent callers (wallclock and Improv) cannot clear Pairable underneath
// each other.
func (a *Adapter) SetPairable(on bool) (was bool, err error) {
	pairingMu.Lock()
	defer pairingMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
	defer cancel()

	if v, gerr := a.getCtx(ctx, "Pairable"); gerr == nil {
		was, _ = v.Value().(bool)
	}
	if on {
		if err := a.setCtx(ctx, "Pairable", true); err != nil {
			return was, err
		}
		a.pairableHolds++
		pairableHolders[a.path]++
		return was, nil
	}
	if a.pairableHolds > 0 {
		a.pairableHolds--
		if pairableHolders[a.path] > 0 {
			pairableHolders[a.path]--
			if pairableHolders[a.path] == 0 {
				delete(pairableHolders, a.path)
			}
		}
	}
	if pairableHolders[a.path] > 0 || adapterDiscoverable[a.path] > 0 {
		return was, nil
	}
	return was, disableAdapterPairableLocked(ctx, a.obj)
}

// Discoverable is whether the adapter is findable now: Bluetooth audio's pairing mode makes it so
// (Pairing), and a pairing the device starts itself does not.
func (a *Adapter) Discoverable() bool {
	v, err := a.get("Discoverable")
	if err != nil {
		return false
	}
	on, _ := v.Value().(bool)
	return on
}

// Discover starts or stops looking for devices. Scanning shares the antenna with Wi-Fi, so it is
// only on while someone is pairing.
func (a *Adapter) Discover(on bool) error {
	if on {
		filter := map[string]dbus.Variant{"Transport": dbus.MakeVariant("auto")}
		if err := a.obj.Call(adapterIfc+".SetDiscoveryFilter", 0, filter).Err; err != nil {
			slog.Debug("discovery filter", "err", err)
		}
		err := a.obj.Call(adapterIfc+".StartDiscovery", 0).Err
		if err != nil && strings.Contains(err.Error(), "InProgress") {
			return nil
		}
		return err
	}
	err := a.obj.Call(adapterIfc+".StopDiscovery", 0).Err
	if err != nil && (strings.Contains(err.Error(), "NotReady") || strings.Contains(err.Error(), "Failed")) {
		return nil // nothing was running
	}
	return err
}

func (a *Adapter) device(address string) (dbus.BusObject, error) {
	d, ok := a.Device(address)
	if !ok {
		return nil, fmt.Errorf("bluez: no device %s", address)
	}
	return a.conn.Object(service, d.Path), nil
}

// Pair bonds with a device; bluetoothd asks the agent to confirm, which it does. A speaker that
// pairs with a fixed PIN and refuses 0000 is tried with the other common ones (pairWithPINs).
//
// The device is trusted before the first try. A device bluetoothd only knows from discovery is
// "temporary", and when a pairing with it fails bluetoothd makes it temporary again and removes it
// at once (BlueZ 5.86 device_bonding_complete and connect_failed_callback) unless it is paired or
// trusted: the next PIN's Pair then went to an object that was gone (techo5-dot#56). A pairing that
// fails in the end takes that trust back and forgets the device, as bluetoothd would have.
func (a *Adapter) Pair(ctx context.Context, address string) error {
	d, ok := a.Device(address)
	if !ok {
		return fmt.Errorf("bluez: no device %s", address)
	}
	o := a.conn.Object(service, d.Path)
	trust := func() {
		if d.Trusted {
			return
		}
		if err := o.Call(propsIfc+".Set", 0, deviceIfc, "Trusted", dbus.MakeVariant(true)).Err; err != nil {
			slog.Debug("bluetooth: trusting before pairing", "device", address, "err", err)
		}
	}
	trust()
	err := pairWithPINs(ctx, o.Path(), func() error {
		return o.CallWithContext(ctx, deviceIfc+".Pair", 0).Err
	}, func(ctx context.Context) bool {
		if !waitDevice(ctx, o, deviceBackTimeout) {
			return false
		}
		trust() // a new object, temporary again
		return true
	})
	if err != nil && !d.Trusted {
		a.untrustUnpaired(o)
	}
	return err
}

// deviceBackTimeout is how long a speaker bluetoothd dropped after a refused PIN is waited for: a
// speaker still in pairing mode answers the next inquiry, a few seconds away.
var deviceBackTimeout = 15 * time.Second

// waitDevice waits up to d for the device's object to be on the bus again. bluetoothd is asked, not
// the list: the list may still hold the device until the InterfacesRemoved signal is in, and the
// object's path is the same when discovery finds the device again (dev_ and its address).
func waitDevice(ctx context.Context, o dbus.BusObject, d time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	for {
		var v dbus.Variant
		if o.CallWithContext(ctx, propsIfc+".Get", 0, deviceIfc, "Address").Store(&v) == nil {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// untrustUnpaired undoes Pair's trust when the pairing failed. Paired is asked of bluetoothd rather
// than read from the list: a pairing can be reported failed after the bond was made (the wall clock
// sees this), and the signal saying so may not be in yet. A device that is paired after all keeps
// its trust; one that is not is removed, which is what bluetoothd does with a device found by
// discovery that failed to pair, and what it no longer does once trusted.
func (a *Adapter) untrustUnpaired(o dbus.BusObject) {
	var v dbus.Variant
	if err := o.Call(propsIfc+".Get", 0, deviceIfc, "Paired").Store(&v); err != nil {
		return // gone already
	}
	if paired, _ := v.Value().(bool); paired {
		return
	}
	if err := o.Call(propsIfc+".Set", 0, deviceIfc, "Trusted", dbus.MakeVariant(false)).Err; err != nil {
		slog.Debug("bluetooth: untrusting after a failed pairing", "err", err)
	}
	if err := a.obj.Call(adapterIfc+".RemoveDevice", 0, o.Path()).Err; err != nil {
		slog.Debug("bluetooth: forgetting after a failed pairing", "err", err)
	}
}

// Trust lets the device connect on its own later, which earbuds do when they come out of the case.
func (a *Adapter) Trust(address string, on bool) error {
	o, err := a.device(address)
	if err != nil {
		return err
	}
	return o.Call(propsIfc+".Set", 0, deviceIfc, "Trusted", dbus.MakeVariant(on)).Err
}

// Connect brings up every profile the device offers, A2DP among them.
func (a *Adapter) Connect(ctx context.Context, address string) error {
	o, err := a.device(address)
	if err != nil {
		return err
	}
	return o.CallWithContext(ctx, deviceIfc+".Connect", 0).Err
}

// Disconnect drops the link.
func (a *Adapter) Disconnect(ctx context.Context, address string) error {
	o, err := a.device(address)
	if err != nil {
		return err
	}
	return o.CallWithContext(ctx, deviceIfc+".Disconnect", 0).Err
}

// Remove forgets the device and its keys.
func (a *Adapter) Remove(address string) error {
	d, ok := a.Device(address)
	if !ok {
		return nil
	}
	return a.obj.Call(adapterIfc+".RemoveDevice", 0, d.Path).Err
}

// RegisterAgent makes this process the pairing agent. While pairing (which reports whether pairing
// mode is on) says yes, a pairing is answered yes, which is what a device with no keyboard can do, and
// the passkey a phone shows is accepted as shown. At any other time pairing is refused, so nothing
// nearby can bond with the device unasked — except a device AllowPairing names, which is how a feature
// pairs one thing of its own without opening pairing mode. A connection bluetoothd asks about is
// allowed only for the audio profiles, whatever the device.
//
// paired, when set, hears the device path of each pairing the agent said yes to, and code the
// six-digit code of each one confirmed by number, which the other device shows too: said on the
// screen, so whoever is pairing a phone can see it is theirs.
func (a *Adapter) RegisterAgent(pairing func() bool, paired func(path string), code func(path, code string)) error {
	ag := &agent{pairing: pairing, paired: paired, code: code}
	if err := a.conn.Export(ag, agentPath, agentIfc); err != nil {
		return fmt.Errorf("bluez: export agent: %w", err)
	}
	pairingMu.Lock()
	defer pairingMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), dbusCallTimeout)
	defer cancel()

	mgr := a.conn.Object(service, "/org/bluez")
	already := false
	if err := mgr.CallWithContext(ctx, agentMgrIfc+".RegisterAgent", 0, agentPath, "DisplayYesNo").Err; err != nil {
		if !bluezError(err, "AlreadyExists") {
			_ = a.conn.Export(nil, agentPath, agentIfc)
			return fmt.Errorf("bluez: register agent: %w", err)
		}
		already = true
	}
	if len(activePeripheralAg) == 0 || len(adapterDiscoverable) > 0 {
		if err := mgr.CallWithContext(ctx, agentMgrIfc+".RequestDefaultAgent", 0, agentPath).Err; err != nil {
			if !already {
				rbCtx, rbCancel := context.WithTimeout(context.Background(), dbusCallTimeout)
				_ = mgr.CallWithContext(rbCtx, agentMgrIfc+".UnregisterAgent", 0, agentPath).Err
				rbCancel()
			}
			_ = a.conn.Export(nil, agentPath, agentIfc)
			return fmt.Errorf("bluez: default agent: %w", err)
		}
	}
	a.agent = ag
	registeredAdapter = a
	return nil
}

type activeAgent struct {
	conn *dbus.Conn
	path dbus.ObjectPath
}

// pairingMu serializes adapter and peripheral pairing-window transitions (Adapter.Pairing,
// Adapter.SetPairable, Adapter.RegisterAgent, Adapter.Close, Peripheral.EnablePairing,
// Peripheral.DisablePairing, and ClearPairable) so concurrent startup, wallclock pairing, or
// btaudio open cannot clobber an active Improv window or leave the default agent or Pairable wrong.
var (
	pairingMu           sync.Mutex
	pairableHolders     = map[dbus.ObjectPath]int{}
	adapterDiscoverable = map[dbus.ObjectPath]int{}
	// windowsOpen counts the Wi-Fi setup windows holding Pairable on each adapter, so a pairing the
	// owner ends while one is still open gives it back its own bounded timeout.
	windowsOpen         = map[dbus.ObjectPath]int{}
	activePeripheralAg  []activeAgent
	registeredAdapter   *Adapter
	pairableCleanupBusy = map[dbus.ObjectPath]bool{}

	// approvedMu is a leaf lock (never held across D-Bus calls) recording devices approved by
	// btaudio's Adapter agent while an Improv peripheral window is open so DisablePairing's
	// the setup window's bond cleanup does not remove an intentional speaker, phone, or wallclock pairing.
	approvedMu      sync.Mutex
	openPeripherals int
	adapterApproved = map[dbus.ObjectPath]bool{}
)

func recordAdapterApproved(path dbus.ObjectPath) {
	approvedMu.Lock()
	if openPeripherals > 0 {
		adapterApproved[path] = true
	}
	approvedMu.Unlock()
}

// SetHIDAgent configures which remote D-Bus paths may authorize HID profiles (controllers and
// keyboards explicitly paired on this device, never phones), gates incoming pairing requests against
// unchosen HID devices, and receives any passkey or PIN that must be typed on a pairing keyboard.
func (a *Adapter) SetHIDAgent(hidAllowed, incomingAllowed func(path string) bool, typeCode func(path, code string)) {
	if a.agent != nil {
		a.agent.mu.Lock()
		a.agent.hidAllowed = hidAllowed
		a.agent.incomingAllowed = incomingAllowed
		a.agent.typeCode = typeCode
		a.agent.mu.Unlock()
	}
}

// DisconnectProfile drops a single Bluetooth profile UUID on address (for example disconnecting an
// unauthorized HID profile from a paired phone while leaving audio alone).
func (a *Adapter) DisconnectProfile(address, uuid string) error {
	d, ok := a.Device(address)
	if !ok {
		return nil
	}
	return a.conn.Object(service, d.Path).Call(deviceIfc+".DisconnectProfile", 0, uuid).Err
}

// proxied is the devices Home Assistant has asked the Bluetooth proxy to pair, by object path. The
// agent says yes to their pairing even outside pairing mode: it was asked for, from Home Assistant.
var proxied = struct {
	sync.Mutex
	paths map[dbus.ObjectPath]int
}{paths: map[dbus.ObjectPath]int{}}

func proxyPairing(path dbus.ObjectPath) bool {
	proxied.Lock()
	defer proxied.Unlock()
	return proxied.paths[path] > 0
}

func proxyPairingSet(path dbus.ObjectPath, on bool) {
	proxied.Lock()
	defer proxied.Unlock()
	if on {
		proxied.paths[path]++
	} else if proxied.paths[path]--; proxied.paths[path] <= 0 {
		delete(proxied.paths, path)
	}
}

// allowed is the device a feature is pairing itself, by object path: the wall clock, asked to pair
// from Home Assistant or the setup page. The agent says yes to that device outside pairing mode, and
// only until the caller's done runs, so the adapter is never made discoverable to the whole house.
var allowed = struct {
	sync.Mutex
	paths map[dbus.ObjectPath]int
}{paths: map[dbus.ObjectPath]int{}}

func pairingAllowed(path dbus.ObjectPath) bool {
	allowed.Lock()
	defer allowed.Unlock()
	return allowed.paths[path] > 0
}

// AllowPairing lets the agent answer a pairing for path outside pairing mode, and returns what ends
// that. It is for a feature that discovered the one device it means to pair — the Echo Wall Clock —
// rather than for opening the adapter's pairing mode to everything nearby.
func AllowPairing(path dbus.ObjectPath) (done func()) {
	allowed.Lock()
	allowed.paths[path]++
	allowed.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			allowed.Lock()
			defer allowed.Unlock()
			if allowed.paths[path]--; allowed.paths[path] <= 0 {
				delete(allowed.paths, path)
			}
		})
	}
}

// agent is org.bluez.Agent1. Methods return *dbus.Error; nil is yes.
type agent struct {
	mu              sync.Mutex
	pairing         func() bool
	paired          func(path string)
	code            func(path, code string)
	hidAllowed      func(path string) bool
	incomingAllowed func(path string) bool
	typeCode        func(path, code string)
}

func (g *agent) callbacks() (hidAllowed, incomingAllowed func(string) bool, typeCode func(string, string)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hidAllowed, g.incomingAllowed, g.typeCode
}

// audioProfiles are the service classes a connection may be authorized for: A2DP source and sink,
// AVRCP target and controller, and the A/V control and distribution transports under them.
var audioProfiles = map[string]bool{
	"0000110a-0000-1000-8000-00805f9b34fb": true, // Audio Source
	"0000110b-0000-1000-8000-00805f9b34fb": true, // Audio Sink
	"0000110c-0000-1000-8000-00805f9b34fb": true, // A/V Remote Control Target
	"0000110d-0000-1000-8000-00805f9b34fb": true, // Advanced Audio Distribution
	"0000110e-0000-1000-8000-00805f9b34fb": true, // A/V Remote Control
	"0000110f-0000-1000-8000-00805f9b34fb": true, // A/V Remote Control Controller
	"00000017-0000-1000-8000-00805f9b34fb": true, // AVCTP
	"00000019-0000-1000-8000-00805f9b34fb": true, // AVDTP
}

// hidProfiles are the input and companion device-info/battery UUIDs allowed only for remotes
// explicitly approved via hidAllowed.
var hidProfiles = map[string]bool{
	"00001124-0000-1000-8000-00805f9b34fb": true, // Classic HID
	"00001812-0000-1000-8000-00805f9b34fb": true, // BLE HID over GATT (HOGP)
	"0000180f-0000-1000-8000-00805f9b34fb": true, // Battery Service
	"0000180a-0000-1000-8000-00805f9b34fb": true, // Device Information
	"00001200-0000-1000-8000-00805f9b34fb": true, // PnP Information
}

func rejected(what string) *dbus.Error {
	return dbus.NewError("org.bluez.Error.Rejected", []any{what})
}

// open is whether a pairing may go ahead now.
func (g *agent) open(path dbus.ObjectPath, what string) *dbus.Error {
	if pairingAllowed(path) {
		recordAdapterApproved(path)
		return nil
	}
	if proxyPairing(path) {
		recordAdapterApproved(path)
		return nil
	}
	if g.pairing != nil && g.pairing() {
		_, incomingAllowed, _ := g.callbacks()
		if incomingAllowed != nil && !incomingAllowed(string(path)) {
			slog.Warn("bluetooth: refused incoming pairing from unchosen HID device", "device", string(path), "request", what)
			return rejected("input device must be chosen on the device or setup page")
		}
		if g.paired != nil {
			g.paired(string(path))
		}
		recordAdapterApproved(path)
		return nil
	}
	slog.Warn("bluetooth: refused a pairing outside pairing mode", "device", string(path), "request", what)
	return rejected("not in pairing mode")
}

func (*agent) Release() *dbus.Error { return nil }

func (g *agent) RequestPinCode(path dbus.ObjectPath) (string, *dbus.Error) {
	if err := g.open(path, "pin"); err != nil {
		return "", err
	}
	return pinFor(path), nil
}

func (g *agent) DisplayPinCode(path dbus.ObjectPath, pincode string) *dbus.Error {
	if err := g.open(path, "display-pin"); err != nil {
		return err
	}
	hidAllowed, _, typeCode := g.callbacks()
	if hidAllowed == nil || !hidAllowed(string(path)) {
		slog.Warn("bluetooth: refused PIN display for unapproved HID device", "device", string(path))
		return rejected("input device not chosen for pairing")
	}
	slog.Info("bluetooth keyboard PIN displayed", "device", string(path))
	if typeCode != nil {
		typeCode(string(path), pincode)
	}
	return nil
}

func (g *agent) RequestPasskey(path dbus.ObjectPath) (uint32, *dbus.Error) {
	if err := g.open(path, "passkey"); err != nil {
		return 0, err
	}
	return 0, nil
}

func (g *agent) DisplayPasskey(path dbus.ObjectPath, passkey uint32, entered uint16) *dbus.Error {
	if err := g.open(path, "display-passkey"); err != nil {
		return err
	}
	hidAllowed, _, typeCode := g.callbacks()
	if hidAllowed == nil || !hidAllowed(string(path)) {
		slog.Warn("bluetooth: refused passkey display for unapproved HID device", "device", string(path))
		return rejected("input device not chosen for pairing")
	}
	if entered == 0 && typeCode != nil {
		typeCode(string(path), fmt.Sprintf("%06d", passkey))
	}
	return nil
}

func (g *agent) RequestConfirmation(path dbus.ObjectPath, passkey uint32) *dbus.Error {
	if err := g.open(path, "confirmation"); err != nil {
		return err
	}
	code := fmt.Sprintf("%06d", passkey)
	slog.Info("bluetooth pairing confirmed", "device", string(path), "passkey", code)
	if g.code != nil {
		g.code(string(path), code)
	}
	return nil
}

func (g *agent) RequestAuthorization(path dbus.ObjectPath) *dbus.Error {
	return g.open(path, "authorization")
}

func (g *agent) AuthorizeService(path dbus.ObjectPath, uuid string) *dbus.Error {
	u := strings.ToLower(uuid)
	if audioProfiles[u] {
		return nil
	}
	hidAllowed, _, _ := g.callbacks()
	if hidProfiles[u] && hidAllowed != nil && hidAllowed(string(path)) {
		return nil
	}
	slog.Warn("bluetooth: refused a connection for an unauthorized profile", "device", string(path), "uuid", uuid)
	return rejected("profile not authorized")
}

func (*agent) Cancel() *dbus.Error { return nil }
