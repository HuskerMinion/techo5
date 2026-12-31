// Package api presents the Dot to Home Assistant over the ESPHome native API.
//
// It owns no entities. What it serves is whatever the components registered, collected at start-up:
// their entities, and the handlers that answer without one.
package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/android/firewall"
	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/bluetooth"
	"github.com/HuskerMinion/techo5/echod/internal/feature/detect"
	"github.com/HuskerMinion/techo5/echod/internal/feature/sendspin"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

func init() {
	// Last: it serves the registry, so nothing should still be coming up when it starts listening.
	//
	// Required, because this is the whole of what the device is to Home Assistant: without it the
	// screen and the ring still work, but the device is offline and says nothing about why. A start
	// that cannot be made to work therefore takes the process down and inittab brings it straight
	// back, which is a boot that tries again rather than a device that has written the API off until
	// somebody pulls the power. See loadPSK for the error this is really about.
	component.Register(component.Network, Get(), component.Order(99))
}

// One of Home Assistant's keepalive intervals; it gives up on us at 4.5 of them.
const writeTimeout = 20 * time.Second

type API struct {
	// srv is the server serving now. Run makes a new one each time it listens again, with the key in
	// force: a key Home Assistant pushes stays inside the server that took it (the library keeps it
	// ahead of PSK from then on), so a key changed afterward, by the window opening or shutting, only
	// takes on a server of its own. Read from anywhere, written only by Start and Run.
	srv  atomic.Pointer[esphome.Server]
	name string

	// What every server is made from: Start sets them, and Run alone changes info between servers.
	addr    string
	info    esphome.Info
	handler esphome.Handler

	reconnect chan struct{}
	// relist is a Relist asked for since the lists were last read.
	relist    atomic.Bool
	announced sync.Once

	// clients is the connections open now (clients.go).
	clients atomic.Int32

	// replies is the actions asked with an answer wanted, and where they can go (reply.go).
	replies *replies

	// mu guards nextPSK, a key for the server to take when it next listens, key, the key in force,
	// and unkeyed, whether that is the zero key (adopt.go).
	mu      sync.Mutex
	nextPSK *esphome.PSK
	key     *esphome.PSK
	unkeyed bool

	// firstWindow is closed when adoptOnFirstStart's wait for a network is over (adopt_first.go);
	// nil when it started none.
	firstWindow chan struct{}

	// keyed is what kind of key is in force, for the mDNS record (mdns.go): keyNone (plaintext),
	// keyZero (the all-zeros key a Home Assistant may replace, adopt.go) or keyReal.
	keyed atomic.Int32
}

const (
	keyNone int32 = iota
	keyZero
	keyReal
)

// keyKind is what a key is, for keyed.
func keyKind(k *esphome.PSK) int32 {
	switch {
	case k == nil:
		return keyNone
	case k.IsZero():
		return keyZero
	}
	return keyReal
}

// server is the server serving now, nil before Start.
func (a *API) server() *esphome.Server { return a.srv.Load() }

// useKey makes k the key in force. With mu held.
func (a *API) useKey(k *esphome.PSK) {
	a.key = k
	a.unkeyed = k != nil && k.IsZero()
	a.keyed.Store(keyKind(k))
}

// serverFor is a server for one spell of listening, serving with k.
func (a *API) serverFor(k *esphome.PSK) *esphome.Server {
	// The room first run chose, read afresh for each spell: choosing it reconnects (firstrun.go), so a
	// Home Assistant adding the device after that finds the device in it.
	info := a.info
	info.SuggestedArea = config.Get().Home.Area
	// What the voice satellite can do likewise: the speaker is offered only once a reply could not be
	// fetched from its url (voice.Offer), and the device reconnects for the change.
	info.VoiceFeatures = voiceFeatures()
	return &esphome.Server{
		Addr:         a.addr,
		WriteTimeout: writeTimeout,
		Info:         info,
		PSK:          k,
		Logger:       slog.New(newFloodGuard(slog.Default().Handler())),
		// Persist a key Home Assistant pushes, or the next connection reverts to the old one.
		OnSetEncryptionKey: a.keySet,

		OnSubscribed: func() { component.Subscribed.Emit(struct{}{}) },

		Handler: a.handler,
	}
}

// nextServer is the server for the next spell of listening: a key waiting to be taken (serveWith) is
// taken, and the server is a new one with the key in force, whatever the last one was holding.
func (a *API) nextServer() *esphome.Server {
	if k := a.takeNextPSK(); k != nil {
		slog.Info("serving with a new key", "provisioned", !k.IsZero())
		peers.Forget() // whoever held the key before is not this device's Home Assistant any longer
	}
	a.mu.Lock()
	k := a.key
	a.mu.Unlock()
	return a.serverFor(k)
}

var (
	once   sync.Once
	shared *API
)

func Get() *API {
	once.Do(func() {
		shared = &API{reconnect: make(chan struct{}, 1), replies: newReplies()}
		component.Reconnect.Listen(func(struct{}) { shared.Reconnect() })
		component.Relist.Listen(func(struct{}) { shared.relist.Store(true) })
		component.Fire.Listen(func(e component.Event) { shared.fire(e) })
		component.CallService.Listen(func(c component.Call) { shared.call(c) })
		// Room sound holds only while a connection is open, and detect cannot ask here itself.
		detect.HomeConnected = shared.Connected
	})
	return shared
}

// call asks Home Assistant to run an action — a script, a service — with data. Like fire, nothing
// happens before the server is up; Home Assistant also has to allow it for this device.
func (a *API) call(c component.Call) {
	srv := a.server()
	if srv == nil || a.clients.Load() == 0 {
		// Nobody to send it to: Broadcast would send it to no one and say nothing.
		if !c.Quiet {
			slog.Info("home assistant action not called: Home Assistant is not connected", "service", c.Service)
		}
		if c.Unheard != nil {
			c.Unheard()
		}
		if c.Reply != nil {
			go c.Reply(nil, component.ErrNoHomeAssistant)
		}
		return
	}
	pairs := func(m map[string]string) []*api.HomeassistantServiceMap {
		out := make([]*api.HomeassistantServiceMap, 0, len(m))
		for k, v := range m {
			out = append(out, &api.HomeassistantServiceMap{Key: k, Value: v})
		}
		return out
	}
	req := &api.HomeassistantActionRequest{Service: c.Service, Data: pairs(c.Data), DataTemplate: pairs(c.Templates), CallId: c.CallID}
	if c.Reply != nil {
		if a.replies == nil {
			go c.Reply(nil, component.ErrNoHomeAssistant)
			return
		}
		a.replies.ask(c, req)
		return
	}
	if err := srv.Broadcast(req); err != nil {
		slog.Warn("calling a home assistant action failed", "service", c.Service, "err", err)
	} else if c.Quiet {
		slog.Debug("home assistant action called", "service", c.Service)
	} else if c.Secret {
		slog.Info("home assistant action called", "service", c.Service)
	} else {
		slog.Info("home assistant action called", loggable(c)...)
	}
}

// loggable is an action as the log may carry it: the words of a reminder or an announcement ("message")
// and a timer's name ("name") follow Send voice text, as everywhere else (activity.Said), and stand
// outside data, under keys the log over the API gives as a length (feature/remote).
func loggable(c component.Call) []any {
	data := maps.Clone(c.Data)
	out := []any{"service", c.Service, "data", data, "templates", c.Templates}
	for _, k := range []struct{ field, key string }{{"message", "message"}, {"name", "label"}} {
		if words, ok := data[k.field]; ok {
			delete(data, k.field)
			out = append(out, k.key, activity.Said(words))
		}
	}
	return out
}

func (a *API) Name() string { return "api" }

// Start builds the server. Not the constructor, because what the server serves is the registry, and
// the registry is only complete once every package's init has run.
func (a *API) Start(ctx context.Context) error {
	psk, err := waitForPSK(ctx, layout.KeyPath)
	if err != nil {
		return err
	}
	psk = a.resumeAdoption(psk)
	psk = a.firstStart(psk)
	// A device installed with --let-home-assistant-add serves with the zero key from here until a
	// Home Assistant sets one: the window the marker turns into once there is a network bounds it.
	a.adoptOnFirstStart(ctx, psk)
	a.mu.Lock()
	a.useKey(psk)
	a.mu.Unlock()
	mac, err := layout.FactoryMAC()
	if err != nil {
		return err
	}

	device := config.Get().Device
	if err := a.list(); err != nil {
		return err
	}

	a.name = nodeName(device.Name, mac)
	a.addr = device.Addr
	a.info = esphome.Info{
		Name:         a.name,
		FriendlyName: device.Name,
		MACAddress:   mac,
		Manufacturer: layout.Manufacturer,
		Model:        layout.Model,
		// The daemon's release goes as the project's version, beside the ESPHome release it speaks
		// (compat.go): Home Assistant shows the firmware as "v1.6.21 (ESPHome 2026.5.1)", takes the
		// manufacturer and model from the project name, and leaves the outdated-firmware check to a
		// project it does not know. The model stays the same from one release to the next.
		ProjectName:       layout.Manufacturer + "." + layout.Model,
		Version:           layout.Version,
		ESPHomeVersion:    ESPHomeCompat,
		BluetoothFeatures: bluetooth.Get().Features(),
		// Home Assistant links the device's page to its web port (techo5-dot#24): the setup page and
		// the rest, each served only while its switch is on.
		WebserverPort: web.Port,

		Devices: subDevices(device.Name),

		// Home Assistant hands the Sendspin pairing token to Music Assistant, which pairs with the
		// device without anyone typing it in (#679).
		Sendspin: sendspinPairing,
	}
	a.srv.Store(a.serverFor(psk))
	return nil
}

// list reads the entities and actions from the components and makes the handler that serves them. It
// runs at start and again between two spells of serving when something asked (component.Relist).
func (a *API) list() error {
	ents := esphome.NewEntities()
	addEach(ents, heard(component.Default().Entities()))
	if err := ents.AddActions(heardActions(component.Default().Actions())...); err != nil {
		return err
	}
	// The handlers components answer for themselves rather than through an entity: the voice
	// satellite's pipeline traffic, and the Bluetooth proxy's subscribe and set-mode messages.
	// Describers go first so what they add to the entity list lands before the library's Done, after
	// the watch on a connection that lists the entities and never asks for their states (listed.go).
	handlers := append([]esphome.Handler{newUnsubscribed(), a.replies}, component.Default().Describers()...)
	a.handler = esphome.Chain(append(append(handlers, ents), component.Default().Handlers()...)...)
	return nil
}

// addEach adds entities one at a time, leaving out one whose key another already has, and saying so
// once for each: an add-on's entity named so that its object id is another's (two add-ons whose ids
// differ only by a dash and an underscore, say) must cost that entity, never the whole link to Home
// Assistant, which a batch refused for one duplicate would.
func addEach(ents *esphome.Entities, list []esphome.Entity) {
	for _, e := range list {
		if err := ents.Add(e); err != nil {
			dupOnce.Do(e.Object(), func() {
				slog.Warn("an entity is left out: another has the same key", "object", e.Object(), "err", err)
			})
		}
	}
}

// dupOnce says each left-out entity once while the daemon runs.
var dupOnce onceEach

type onceEach struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (o *onceEach) Do(key string, f func()) {
	o.mu.Lock()
	first := !o.seen[key]
	if o.seen == nil {
		o.seen = map[string]bool{}
	}
	o.seen[key] = true
	o.mu.Unlock()
	if first {
		f()
	}
}

// nodeName is the ESPHome node's own name (layout.NodeName).
func nodeName(name, mac string) string { return layout.NodeName(name, mac) }

// subDevices groups entities onto pages of their own, since Home Assistant puts every entity a device has
// on one page and there are more here than anyone wants to read. A device that cannot hear has no
// microphone or assistant pages: nothing is listed on them there (nomic.go).
//
// Each name carries the device's own, because Home Assistant shows what it is given verbatim: a bare "Ring"
// or "Assistant 1" is unreadable in a house with several satellites.
func subDevices(name string) []esphome.Device {
	out := []esphome.Device{
		{ID: component.DeviceMicrophone, Name: name + " microphone"},
		{ID: component.DevicePlayback, Name: name + " playback"},
	}
	if led.HasRing {
		// Only a device with a ring has anything to put on its page (led.HasRing).
		out = append([]esphome.Device{{ID: component.DeviceRing, Name: name + " ring"}}, out...)
	}
	// Sub-devices a component asks for while a setting is on (component.Offer): the Tessera screen.
	out = append(out, component.OfferedDevices(name)...)
	if !layout.HasMicrophone() {
		kept := out[:0]
		for _, d := range out {
			if !listeningDevice(d.ID) {
				kept = append(kept, d)
			}
		}
		return kept
	}

	for slot := range wakeword.Slots {
		out = append(out, esphome.Device{
			ID:   component.AssistantDevice(slot),
			Name: fmt.Sprintf("%s assistant %d", name, slot+1),
		})
	}
	return out
}

// Run listens until ctx is canceled, advertising over mDNS so Home Assistant finds the device
// without being told an address.
func (a *API) Run(ctx context.Context) error {
	safe.Go("logs", func() { a.pipeLogs(ctx) })

	// A second way in to the port the install's hook already opens. It costs nothing, and it means a
	// hook that is missing, or older than the device, is not a lockout.
	if err := firewall.Open(firewall.API, layout.Port); err != nil {
		slog.Error("opening the api port failed", "port", layout.Port, "err", err)
	}

	for {
		srv := a.server()
		ln, err := listen(ctx, srv.Addr)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("api: listen %s: %w", srv.Addr, err)
		}

		a.announced.Do(func() {
			safe.Go("mdns", func() { a.advertise(ctx, ln.Addr().(*net.TCPAddr).Port) })
		})

		serving, stop := context.WithCancel(ctx)
		go func() {
			select {
			case <-a.reconnect:
			case <-serving.Done():
			}
			stop()
		}()

		// A device with a key serves Noise: a plaintext hello is told so (plainhint.go). Not while it
		// waits on the zero key for a Home Assistant to give it one (adopt.go): that hand-over is
		// left exactly as Home Assistant has always found it.
		err = srv.Serve(serving, servedListener(ln, &a.clients, keyKind(srv.PSK) == keyReal))
		stop()

		if err != nil || ctx.Err() != nil {
			return err
		}

		// Between serving and listening again is the only moment what the device says it is can change:
		// a client is told once, when it connects. The key likewise, on a server of its own.
		a.info.BluetoothFeatures = bluetooth.Get().Features()
		// Serve waits for its connections to end, so nothing is reading the entities now: what they say
		// about themselves may change here (component.Between).
		component.Between.Emit(struct{}{})
		// An add-on installed or removed since asked for the lists to be read again: Home Assistant
		// reads them on the next connection, which is this spell's.
		if a.relist.Swap(false) {
			if err := a.list(); err != nil {
				slog.Error("reading the entities again failed; serving the ones before", "err", err)
			}
		}
		a.srv.Store(a.nextServer())
		slog.Info("serving again", "bluetooth", a.info.BluetoothFeatures)
	}
}

// fire puts an event on Home Assistant's bus. Nothing happens before the server is up or while no
// client is subscribed: an event nobody is listening for is not a failure, and the component that
// asked for it has nothing useful to do about one.
func (a *API) fire(e component.Event) {
	srv := a.server()
	if srv == nil {
		return
	}
	if err := srv.FireEvent(e.Name, e.Data); err != nil {
		slog.Debug("firing an event failed", "event", e.Name, "err", err)
	}
}

// Reconnect drops every client and serves afresh, which is how a change to what the device says it is
// reaches Home Assistant.
func (a *API) Reconnect() {
	select {
	case a.reconnect <- struct{}{}:
	default:
	}
}

// keyRetry is how long Start keeps asking for a key it could not read, and keyWait how long it
// leaves between asks. A read that fails because the flash was busy, or because the filesystem was
// still coming up underneath the daemon, succeeds again within a few seconds; anything that has not
// cleared in half a minute is not going to clear by being asked once more in the same boot. Both are
// variables so a test does not have to sit through them.
var (
	keyRetry = 30 * time.Second
	keyWait  = 2 * time.Second
)

// waitForPSK is loadPSK with the patience a boot needs.
//
// The device is paired and its key is briefly unreadable: that is a moment to wait out, not a reason
// to spend the rest of the boot without Home Assistant. Failing outright here used to do exactly
// that, because this service is started once and a start that fails is not tried again — so a read
// error that would have succeeded two seconds later cost the device its connection until somebody
// power-cycled it, with Home Assistant showing it unavailable and nothing saying why.
//
// What it will not do is give up quietly: when the key still cannot be read the error goes back to
// Start, the service is Required, and the process ends so init can begin the boot afresh. Serving on
// the zero key is never one of the outcomes.
func waitForPSK(ctx context.Context, path string) (*esphome.PSK, error) {
	deadline := time.Now().Add(keyRetry)
	for attempt := 1; ; attempt++ {
		psk, err := loadPSK(path)
		if err == nil {
			if attempt > 1 {
				slog.Warn("the device key read after all", "path", path, "attempts", attempt)
			}
			return psk, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil, err
		}
		// Loudly once, then quietly: the same line fifteen times over half a minute buries whatever
		// else the boot had to say, and the failure that matters is the one Start ends on.
		if attempt == 1 {
			slog.Error("the device key could not be read; trying again rather than serving without one",
				"path", path, "in", keyWait, "err", err)
		} else {
			slog.Debug("the device key still cannot be read", "path", path, "attempt", attempt, "err", err)
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(keyWait):
		}
	}
}

// loadPSK reads the key echoctl wrote at install. With no key the device runs unprovisioned —
// Noise with the reserved zero key — so Home Assistant can push a real one, which is what
// `echoctl install --zero-psk` leaves behind. echod never invents a key: one that appeared on
// first boot would be unknown to Home Assistant and nobody would be told it changed.
//
// Only a key that is not there means unprovisioned. A key that is there and cannot be read —
// permissions, a bad block on the flash, a directory where the file should be — is a device that has
// been paired, and coming up on the zero key would drop authentication for everyone on the network
// without anyone asking for it or being told. So every other error goes back to the caller, and
// waitForPSK decides how long to keep asking before that error ends the boot. A device that is
// unreachable is the complaint that gets the key looked at. An open one is not.
func loadPSK(path string) (*esphome.PSK, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return esphome.Unprovisioned(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("api: key at %s: %w", path, err)
	}
	k, err := esphome.ParsePSK(strings.TrimSpace(string(b)))
	if err != nil {
		return nil, fmt.Errorf("api: key at %s: %w", path, err)
	}
	return &k, nil
}

// writePSK replaces the key whole or not at all: a key cut short by a power cut is one loadPSK refuses,
// and a device that cannot read its key serves nothing.
func writePSK(path string, k esphome.PSK) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(k.String() + "\n")
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// sendspinPairing is the Sendspin client as the library hands it to Home Assistant: a client switched
// off hands out no token, only that it is off.
func sendspinPairing() esphome.SendspinPairing {
	id, token, on := sendspin.Pairing()
	if !on {
		return esphome.SendspinPairing{ClientID: id, Status: api.SendspinPairingTokenStatus_SENDSPIN_PAIRING_TOKEN_STATUS_DISABLED}
	}
	return esphome.SendspinPairing{ClientID: id, Token: token}
}
