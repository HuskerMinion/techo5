// Package zigbee offers the Echo 4th gen's Zigbee and Thread radio (a Qorvo GP712) to Home Assistant over
// the network. The radio is a radio co-processor: a program of the unit's own Fire OS speaks for it
// (Spinel, in HDLC frames, on its standard input and output), and what makes a Zigbee or a Thread network
// of it runs beside Home Assistant (Zigbee2MQTT, an OpenThread border router). While the switch is on, this
// listens on Port, starts that program (techo5-rcp, the root filesystem's) for one client at a time, and
// copies bytes both ways. lib/spinel stands in between, for what a Thread host asks of the radio and it can't
// do; a Zigbee host gets the bytes as they are. None of it is ever logged.
//
// Neither the connection nor what goes over it has a login or encryption, so who may connect is the whole
// of the protection:
//
//   - the addresses Home Assistant holds an ESPHome API connection from, with the device's own key
//     (lib/hapeers), and for grace after the last one ended; where that is an IPv6 one, the same machine's
//     IPv4 address too (partner.go);
//   - one more address, if somebody gave one on the setup page.
//
// Everything else is closed at once, and the device's firewall lets nobody else as far as that (door.go). It
// is off on a new device, and off, nothing listens and nothing runs. The radio's driver, loaded when it is
// first turned on, stays loaded until the device restarts.
//
// On the Echo Plus 2nd gen (lidar) the radio is a Silicon Labs EFR32 on a serial port and there is no program:
// the bytes go straight to it, and it runs the firmware of one protocol at a time (backend_lidar.go).
//
// The package builds everywhere, so that its tests run with every build's; it is in the daemons of those
// two alone (component/all, all_laser.go).
package zigbee

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"syscall"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hapeers"
)

func init() {
	component.Register(component.Network, Get(), component.Order(31))
}

const (
	// Port is where the radio is served: the one network radios for Home Assistant commonly use.
	Port = "6638"

	// grace is how long an address stays Home Assistant's once its last API connection ended. Zigbee2MQTT
	// and a border router run beside Home Assistant and not in it, and connect again on their own while
	// Home Assistant restarts or updates, which takes minutes on a small machine. Ten covers that, and is
	// short of the time a router takes to give a machine's address to another one. It is for connecting: a
	// client that has the radio keeps it however long Home Assistant is away.
	grace = 10 * time.Minute

	// portAgain is how long until a port something else holds is tried again.
	portAgain = 5 * time.Second
)

// What the state says besides what is wrong (program.go).
const (
	stateOff      = "Off"
	stateChecking = "Checking the radio"
	stateWaiting  = "Waiting for Home Assistant"
	stateInUse    = "In use"
)

// Feature is the switch, its state, and the server behind them.
type Feature struct {
	on    *esphome.Switch
	state *esphome.TextSensor
	mode  *esphome.Select // nil where the radio does not take a choice of protocol

	path       string
	listen     func() (net.Listener, error)
	checkRadio func(context.Context) (problem, detail string)
	srv        *server

	wake chan struct{}

	doors    doors         // the firewall's rules; whoever serves has it, and Run in between
	doorWake chan struct{} // who may connect has changed

	mu       sync.Mutex
	turn     int    // moves on when the radio is to be started afresh: turned off, or on again after a problem
	checking bool   // the program is being asked whether the radio can run
	problem  string // why the port is not open though the switch is on
	shut     bool   // the firewall did not take a rule
}

var (
	once   sync.Once
	shared *Feature
)

// Get is the one.
func Get() *Feature {
	once.Do(func() {
		shared = defaultFeature()
	})
	return shared
}

func build(path string, listen func() (net.Listener, error)) *Feature {
	f := &Feature{
		path:       path,
		listen:     listen,
		checkRadio: func(ctx context.Context) (string, string) { return check(ctx, path) },
		srv:        newServer(path),
		wake:       make(chan struct{}, 1),
		doorWake:   make(chan struct{}, 1),
	}
	f.on = &esphome.Switch{
		Base: esphome.Base{ObjectID: "zigbee_thread_radio", Name: "Zigbee and Thread radio", Icon: "mdi:zigbee",
			Category: esphome.CategoryConfig},
		OnCommand: func(on bool) {
			if err := f.SetOn(on); err != nil {
				slog.Error("saving the zigbee and thread radio's switch failed", "err", err)
			}
		},
	}
	f.state = &esphome.TextSensor{Base: esphome.Base{ObjectID: "zigbee_thread_radio_state",
		Name: "Zigbee and Thread radio state", Icon: "mdi:radio-tower", Category: esphome.CategoryDiagnostic}}
	f.state.Set(stateOff)
	f.srv.allowed = allowed
	f.srv.away = web.AwayConn
	f.srv.changed = f.poke
	return f
}

// allowed is whether ip may use the radio: Home Assistant's, or the one more somebody gave.
func allowed(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	return ip == config.Get().Zigbee.Allowed() || hapeers.Default.Known(ip, grace) || shares.has(ip)
}

// addresses is every address allowed says yes to, for the firewall, but for those of a tailnet: the server
// turns them away however they come (web.AwayConn). missing is whether another may turn up soon (partners).
func addresses() (out []netip.Addr, missing bool) {
	out = hapeers.Default.List(grace)
	more, missing := shares.list()
	for _, a := range more {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	if a := config.Get().Zigbee.Allowed(); a.IsValid() && !slices.Contains(out, a) {
		out = append(out, a)
	}
	return slices.DeleteFunc(out, func(a netip.Addr) bool { return web.Away(a.String()) }), missing
}

func (f *Feature) Name() string { return "zigbee and thread radio" }

func (f *Feature) Entities() []esphome.Entity {
	if f.mode != nil {
		return []esphome.Entity{f.on, f.mode, f.state}
	}
	return []esphome.Entity{f.on, f.state}
}

func (f *Feature) Restore(c config.Config) {
	f.on.Set(c.Zigbee.On)
	if f.mode != nil {
		f.mode.Set(protocol(c.Zigbee.Thread))
	}
}

// The protocols a radio that runs one at a time is offered.
const (
	protocolZigbee = "Zigbee"
	protocolThread = "Thread"
)

func protocol(thread bool) string {
	if thread {
		return protocolThread
	}
	return protocolZigbee
}

// SetProtocol chooses the radio's protocol: whoever has the radio is let go, and it starts afresh. The same
// one again tries a radio that could not be started once more, as SetOn does. A choice that could not be saved
// holds until the daemon ends (config.Store.Update), so it is served and shown all the same.
func (f *Feature) SetProtocol(v string) error {
	if f.mode != nil {
		defer func() { f.mode.Set(f.Protocol()) }()
	}
	if v != protocolZigbee && v != protocolThread {
		return fmt.Errorf("%q is not a protocol of the radio", v)
	}
	thread, was := v == protocolThread, config.Get().Zigbee.Thread
	var err error
	if thread != was {
		err = config.Set().Zigbee().Thread(thread)
	}
	_, trouble := f.srv.status()
	f.mu.Lock()
	if thread != was || f.problem != "" || trouble != "" {
		f.turn++
	}
	f.mu.Unlock()
	f.poke()
	return err
}

// Protocol is the radio's protocol, and Protocols what it may be: none where it does not take a choice.
func (f *Feature) Protocol() string { return protocol(config.Get().Zigbee.Thread) }

func (f *Feature) Protocols() []string {
	if f.mode == nil {
		return nil
	}
	return f.mode.Options
}

// SetOn turns the radio on or off: the switch in Home Assistant and on the setup page. On again while it is
// on tries a radio that could not be started once more.
func (f *Feature) SetOn(on bool) error {
	f.on.Set(on)
	err := config.Set().Zigbee().On(on)
	_, trouble := f.srv.status()
	f.mu.Lock()
	if !on || f.problem != "" || trouble != "" {
		f.turn++
	}
	f.mu.Unlock()
	f.poke()
	return err
}

// SetAddress saves the one more address that may connect, empty for none. A client that was let in only by
// the one before it is let go.
func (f *Feature) SetAddress(address string) error {
	if err := config.Set().Zigbee().Address(address); err != nil {
		return err
	}
	f.srv.drop()
	f.pokeDoors()
	return nil
}

// State is what the radio is doing, in words.
func (f *Feature) State() string {
	busy, trouble := f.srv.status()
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case !config.Get().Zigbee.On:
		return stateOff
	case f.checking:
		return stateChecking
	case f.problem != "":
		return f.problem
	case busy:
		return stateInUse
	case trouble != "":
		return trouble
	case f.shut:
		return sayShut
	}
	return stateWaiting
}

func (f *Feature) poke() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *Feature) pokeDoors() {
	select {
	case f.doorWake <- struct{}{}:
	default:
	}
}

// Run has the radio served while the switch is on, and tells Home Assistant how it stands.
func (f *Feature) Run(ctx context.Context) error {
	// A key thrown away takes the Home Assistant that had it off the radio too. So does leaving it, which has
	// turned the setting off by now (feature/api, leave.go).
	defer hapeers.Default.Forgotten.Listen(func(struct{}) {
		shares.forget()
		f.srv.drop()
		f.on.Set(config.Get().Zigbee.On)
		f.poke()
	})()
	defer hapeers.Default.Changed.Listen(func(struct{}) { f.pokeDoors() })()

	// Whatever a daemon that was killed left open, whether the radio is to be on now or not.
	f.doors.leftovers()
	f.doors.set(nil)

	var now *spell
	defer func() { now.end() }()
	for {
		f.mu.Lock()
		turn := f.turn
		f.mu.Unlock()
		want := config.Get().Zigbee.On
		if now != nil && (!want || turn != now.turn) {
			now.end()
			now = nil
			slog.Info("zigbee: the radio is off")
		}
		if want && now == nil {
			now = f.begin(ctx, turn)
		}
		if s := f.State(); s != f.state.Get() {
			f.state.Set(s)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-f.wake:
		}
	}
}

// spell is the radio being served from one turning on to the next turning off.
type spell struct {
	turn int
	stop context.CancelFunc
	done chan struct{}
}

func (f *Feature) begin(ctx context.Context, turn int) *spell {
	ctx, stop := context.WithCancel(ctx)
	p := &spell{turn: turn, stop: stop, done: make(chan struct{})}
	f.is(true, "")
	go func() {
		defer close(p.done)
		defer stop()
		f.serve(ctx)
	}()
	return p
}

// end closes the port, the client's connection and the program, and waits for them.
func (p *spell) end() {
	if p != nil {
		p.stop()
		<-p.done
	}
}

// is sets what stands in the way of the port being open, if anything does.
func (f *Feature) is(checking bool, problem string) {
	f.mu.Lock()
	f.checking, f.problem = checking, problem
	f.mu.Unlock()
	f.poke()
}

// keepDoors has the firewall let in whoever may use the radio until ctx ends. What it answers waits for the
// last rule to be gone.
func (f *Feature) keepDoors(ctx context.Context) (wait func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer f.doors.set(nil)
		tick := time.NewTicker(doorsAgain)
		defer tick.Stop()
		for {
			want, missing := addresses()
			shut := !f.doors.set(want)
			if shares.revoked() {
				f.srv.drop() // the firewall lets an open connection go on
			}
			f.mu.Lock()
			news := shut != f.shut
			f.shut = shut
			f.mu.Unlock()
			if news {
				if shut {
					slog.Error("zigbee: the firewall did not let an address in")
				}
				f.poke()
			}
			if !f.doorsWait(ctx, tick.C, want, missing) {
				return
			}
		}
	}()
	return func() { <-done }
}

// doorsWait waits until the rules are to be looked at again, false once ctx ends. While an address of Home
// Assistant's is missing it asks for it more often, which runs no iptables.
func (f *Feature) doorsWait(ctx context.Context, tick <-chan time.Time, have []netip.Addr, missing bool) bool {
	for {
		var soon <-chan time.Time
		if missing {
			soon = time.After(partnerAgain)
		}
		select {
		case <-ctx.Done():
			return false
		case <-f.doorWake:
			return true
		case <-tick:
			return true
		case <-soon:
		}
		var want []netip.Addr
		if want, missing = addresses(); !slices.Equal(want, have) {
			return true // set asks again, and lets go whoever has to
		}
	}
}

// serve checks the radio, opens the port and takes clients until ctx ends. A radio that fails the check is
// not tried again by itself: what it lacks does not come by waiting. Turning the switch off and on does.
func (f *Feature) serve(ctx context.Context) {
	f.srv.forgive()
	problem, detail := f.checkRadio(ctx)
	if ctx.Err() != nil {
		return
	}
	if problem != "" {
		slog.Error("zigbee: the radio cannot be used", "problem", problem, "detail", detail)
		f.is(false, problem)
		return
	}
	defer f.keepDoors(ctx)()
	for ctx.Err() == nil {
		ln, err := f.listen()
		if err != nil {
			said := sayPort
			if !errors.Is(err, syscall.EADDRINUSE) {
				said = "Port 6638 could not be opened."
			}
			if ok, _ := f.srv.refusals.take(); ok {
				slog.Error("zigbee: opening the port failed", "err", err)
			}
			f.is(false, said)
		} else {
			f.is(false, "")
			slog.Info("zigbee: the radio is on", "port", Port)
			if err := f.srv.serve(ctx, ln); err != nil {
				slog.Error("zigbee: the port closed by itself; opening it again", "err", err)
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(portAgain):
		}
	}
}
