//go:build linux && !panel

package improv

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/bluetooth"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/setup"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
	proto "github.com/HuskerMinion/techo5/echod/internal/lib/improv"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

func init() {
	component.Register(component.Network, Get(), component.Order(96))
}

const (
	// bootGrace is how long after starting an address may take before the device offers Improv by
	// itself: a DHCP server can be slow, and a device that is merely late joining must not open up.
	bootGrace = 45 * time.Second

	// idle is how long it stays open with nothing sent; a connect or any command starts it over.
	idle = 5 * time.Minute

	// most is how long it stays open at all, whatever is sent.
	most = 15 * time.Minute

	// doneHold is how long it stays up after a network was joined, so the phone can read the address.
	doneHold = 10 * time.Second

	// bootRetry and bootRetries are how often, and how many more times, the offer at boot is tried
	// when it did not get up.
	bootRetry   = time.Minute
	bootRetries = 3

	// leaseWait is how long after a join it waits for the address to hand back.
	leaseWait = 30 * time.Second

	// joinFor is how long a join may take: wifi.Join waits a minute for the association itself.
	joinFor = 80 * time.Second

	root = dbus.ObjectPath("/org/techo5/improv")
)

// ringColor is the ring while Improv is offered: teal, apart from the blue of Bluetooth pairing.
var ringColor = led.Color{R: 0x00, G: 0xB4, B: 0xA0}

// Why it opened, which decides whether a network is taken at once.
type why int

const (
	offline why = iota // by itself, at boot: a button press is needed first
	asked              // the mute button held: taken at once
	tapped             // asked for on the screen: taken at once
)

func (w why) String() string {
	switch w {
	case asked:
		return "mute button held"
	case tapped:
		return "asked for on the screen"
	}
	return "no network after boot"
}

// Improv is the session, at most one at a time.
type Improv struct {
	asks    chan why
	pressed chan struct{}
	stop    chan struct{}

	listen sync.Once

	mu     sync.Mutex
	open   bool
	status Status // what the screen shows (status.go)

	// cannot is set once neither bluetoothd nor the proxy's radio can advertise (ErrCannotOffer):
	// that does not change while the kernel stays the same, so it is said once and not tried again.
	// A one-off failure leaves it unset, for the next offer to try again.
	cannot bool
}

var (
	once   sync.Once
	shared *Improv
)

// Get is the one Improv.
func Get() *Improv {
	once.Do(func() {
		shared = &Improv{asks: make(chan why, 1), pressed: make(chan struct{}, 1), stop: make(chan struct{}, 1)}
	})
	return shared
}

func (m *Improv) Name() string { return "improv wi-fi" }

// Start listens to the buttons, once: Start runs again on every restart of the loop, and a second
// listener would hear every press twice. Listeners must not block, so this only drops a note in a
// channel.
func (m *Improv) Start(context.Context) error {
	// Only a device without a screen has buttons for it.
	if !Here {
		return nil
	}
	m.listen.Do(func() { buttons.Get().Events.Listen(m.button) })
	return nil
}

// button is the mute button held, which opens Improv or, while it is open, closes it again; and any
// press while it is open, which is the authorization an offer made by itself waits for.
func (m *Improv) button(e buttons.Event) {
	if e.Name == buttons.Mute && e.Kind == buttons.LongHold {
		// The hold is for Improv, not the microphones, which the Dot's hardware moves on a hold all
		// the same: they are put back where they were once the button is up.
		mute.Get().KeepThroughHold("a hold for Improv")
		ch := m.asks
		if m.isOpen() {
			ch = nil
			select {
			case m.stop <- struct{}{}:
			default:
			}
		}
		select {
		case ch <- asked:
		default:
		}
		return
	}
	if m.isOpen() && (e.Kind == buttons.Tap || e.Kind == buttons.Hold) {
		select {
		case m.pressed <- struct{}{}:
		default:
		}
	}
}

func (m *Improv) isOpen() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.open
}

// Run offers Improv once if the boot leaves the device offline, then whenever it is asked for.
func (m *Improv) Run(ctx context.Context) error {
	if !Here && !OnScreen {
		<-ctx.Done()
		return nil
	}
	if !wifi.Available() {
		slog.Info("improv: no supplicant on this device, nothing to offer")
		<-ctx.Done()
		return nil
	}
	// If a previous run exited mid-window, bluetoothd can still have Pairable on after the dead
	// agent went away. Clear it at startup while Improv is not offering.
	m.clearStalePairable(ctx)
	boot := time.NewTimer(bootGrace)
	defer boot.Stop()
	// With a screen it is only ever started there, never by itself.
	if !Here {
		boot.Stop()
	}
	retries := bootRetries
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-boot.C:
			if !offlineAfterBoot(ctx) {
				continue
			}
			// One that did not get up (bluetoothd later than the rest, the radio busy) is tried
			// again a few times: this is the only way a Dot with no network is reached.
			if !m.session(ctx, offline) && !m.cannot && retries > 0 {
				retries--
				boot.Reset(bootRetry)
			}
		case w := <-m.asks:
			m.session(ctx, w)
		}
	}
}

// offlineAfterBoot is whether the device is still without an address once bootGrace is up. One that
// is on a network but has no address (it joined after techo5-net gave up, as when the router starts
// after the Dot) is given the chance to get one first: that is a lease missing, not a network.
func offlineAfterBoot(ctx context.Context) bool {
	st := wifi.Current(ctx)
	if st.Address != "" {
		return false
	}
	if !st.Connected {
		return true
	}
	slog.Info("improv: on a network with no address, asking for one before offering setup", "ssid", st.SSID)
	wifi.RenewLease()
	deadline := time.Now().Add(leaseWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
		if wifi.Current(ctx).Address != "" {
			return false
		}
	}
	return true
}

// session is one offer, from the advertisement going up to it coming down. It reports whether the
// offer went up at all.
func (m *Improv) session(ctx context.Context, w why) bool {
	if m.cannot {
		// Held for: say it did not start, as a failed bluetoothd does below.
		if w != offline {
			chime(speaker.FailureSound())
		}
		m.show(Status{Phase: Unavailable})
		return false
	}
	m.mu.Lock()
	m.open = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.open = false
		m.mu.Unlock()
	}()
	// Drain a press from before it opened: it was for something else.
	select {
	case <-m.pressed:
	default:
	}
	select {
	case <-m.stop:
	default:
	}

	state := proto.AuthorizationRequired
	if w != offline {
		state = proto.Authorized
	}
	caps := proto.CanIdentify | proto.CanDeviceInfo | proto.CanScan

	commands := make(chan []byte, 8)
	write := func(b []byte) {
		select {
		case commands <- b:
		default:
			slog.Warn("improv: dropped a command, the last ones are still being handled")
		}
	}
	// The proxy's radio goes quiet first: on the Dot it sends an iBeacon of its own, straight to the
	// controller, which would talk over the advertisement bluetoothd is about to send for this.
	release := holdProxy()
	defer release()

	name := deviceName()
	p, err := openPeripheral(root, proto.ServiceUUID, []bluez.CharSpec{
		{UUID: proto.StateUUID, Flags: []string{"read", "notify"}, Value: []byte{byte(state)}},
		{UUID: proto.ErrorUUID, Flags: []string{"read", "notify"}, Value: []byte{byte(proto.ErrNone)}},
		{UUID: proto.RPCCommandUUID, Flags: []string{"write", "write-without-response"}, Write: write},
		{UUID: proto.RPCResultUUID, Flags: []string{"read", "notify"}},
		{UUID: proto.CapabilitiesUUID, Flags: []string{"read"}, Value: []byte{byte(caps)}},
	}, bluez.AdvertSpec{
		ServiceUUIDs: []string{proto.ServiceUUID},
		ServiceData:  map[string][]byte{proto.ServiceDataUUID: proto.ServiceData(state, caps)},
		LocalName:    name,
	})
	if err != nil {
		slog.Warn("improv: could not offer Wi-Fi setup over Bluetooth", "err", err)
		chime(speaker.FailureSound())
		m.show(Status{Phase: Unavailable})
		return false
	}
	defer p.Close()
	// bluetoothd serves the service but cannot advertise it on a kernel before Add Advertising (the
	// Dot's 3.18): the proxy's radio, held above, advertises it instead, over the same hci0.
	if !p.Advertising() {
		done, err := offerAdvert(proto.Advertisement(state, caps), proto.ScanResponse(name))
		if err != nil {
			if errors.Is(err, bluetooth.ErrCannotOffer) {
				slog.Info("improv: this device's Bluetooth cannot advertise, Wi-Fi setup over Bluetooth is off", "err", err)
				m.cannot = true
			} else {
				slog.Warn("improv: could not advertise Wi-Fi setup over Bluetooth, will try again next time", "err", err)
			}
			if w != offline {
				chime(speaker.FailureSound())
			}
			m.show(Status{Phase: Unavailable})
			return false
		}
		defer done()
	}
	// Centrals such as Web Bluetooth and Home Assistant can hit Insufficient Authentication when
	// writing the RPC characteristic and initiate BLE Just Works pairing. Register a temporary
	// NoInputNoOutput agent and enable Pairable only while this setup window is open; p.Close
	// tears both down on every exit path.
	// A central that never asks for an encrypted link still sets the unit up without it, as every
	// release before this one did, so a bluetoothd that refuses the agent or Pairable costs the
	// pairing and not the whole window. EnablePairing has already undone what it started.
	if err := p.EnablePairing(); err != nil {
		slog.Warn("improv: Just Works pairing is not available; offering setup without it", "err", err)
	}

	markSettingUp(true)
	defer markSettingUp(false)
	slog.Info("improv: offering Wi-Fi setup over Bluetooth", "why", w, "name", name, "state", state)
	if state == proto.AuthorizationRequired {
		chimeSaying(speaker.TonePairing, "offer_press")
	} else {
		chimeSaying(speaker.TonePairing, "offer")
	}
	m.show(Status{Phase: Waiting, Name: name})
	// The screen is told when it ends, unless a network was joined: that is left up to be read.
	defer func() {
		// Nor over one asked for while this one was closing.
		if p := m.Status().Phase; p != Joined && p != Starting {
			m.show(Status{})
		}
	}()
	// The ring pulses for as long as it is offered, so the mute button held for it is let go when
	// the ring answers: the tone alone was missed, and the red of the mute light is no sign, as the
	// hold only turns the microphones the other way. Held on to 20 s, the Dot's power key (which the
	// mute button is) switches the Dot off in the PMIC.
	ring := led.Get().Claim(led.PriorityBusy)
	defer ring.Release()
	ring.Play(led.EffectPulse, ringColor)

	s := &run{p: p, state: state, scan: improvScan, join: improvJoin}
	if OnScreen {
		s.identify = func() { go m.blink() }
	}
	idleT := time.NewTimer(improvIdle)
	defer idleT.Stop()
	mostT := time.NewTimer(improvMost)
	defer mostT.Stop()
	var doneC <-chan time.Time
	joined := make(chan joinResult, 1)
	joining := false
	// A session closed while a join runs waits for it, so the join is not left working on the
	// network after Wi-Fi setup was said to be over (wifi.SettingUp), and how it ended is told. On
	// shutdown the join's context is done as well, and it ends at once.
	defer func() {
		if !joining {
			return
		}
		// Stop accepting new pairings and blank the ring now, not once the join has ended: closed
		// is what the press asked for, and a ring still pulsing for the minute a join can take
		// looked like it had not been heard.
		p.DisablePairing()
		ring.Release()
		slog.Info("improv: closing once the join sent has ended")
		if r := <-joined; r.err != nil {
			slog.Warn("improv: the join sent as it closed did not get through", "err", r.err)
		} else {
			slog.Info("improv: the join sent as it closed got through", "setup", r.url)
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return true
		case <-idleT.C:
			slog.Info("improv: nothing sent, closing")
			chime(speaker.TonePairingOff)
			return true
		case <-mostT.C:
			slog.Info("improv: open long enough, closing")
			chime(speaker.TonePairingOff)
			return true
		case <-doneC:
			return true
		case <-m.stop:
			slog.Info("improv: closed by the mute button or the screen")
			chime(speaker.TonePairingOff)
			return true
		case <-m.pressed:
			if s.state == proto.AuthorizationRequired {
				slog.Info("improv: allowed by a button press")
				s.setState(proto.Authorized)
				chime(speaker.ToneBTConnect)
				resetTimer(idleT, improvIdle)
			}
		case b := <-commands:
			resetTimer(idleT, improvIdle)
			if wf, ok := s.command(ctx, b); ok {
				joining = true
				m.show(Status{Phase: Joining, Name: name, SSID: wf.SSID})
				go func() {
					err := s.joinSent(ctx, wf)
					r := joinResult{err: err}
					if err == nil {
						r.url = improvSetupURL(ctx)
					}
					joined <- r
				}()
			}
		case r := <-joined:
			joining = false
			if r.err != nil {
				slog.Warn("improv: could not join the network sent", "err", r.err)
				s.setError(proto.ErrUnableToConnect)
				s.setState(proto.Authorized)
				chimeSaying(speaker.FailureSound(), "failed")
				m.show(Status{Phase: Failed, Name: name})
				resetTimer(idleT, improvIdle)
				continue
			}
			url := r.url
			slog.Info("improv: joined", "setup", url)
			// The setup page is opened here, before the phone is handed its address, so the link works.
			// Getting into it still takes a press on the device.
			openSetup()
			// The result goes before the state: the web SDK behind improv-wifi.com draws its last page on
			// Provisioned and does not draw it again, so an address that comes after gets no link.
			s.result(proto.Result(proto.CmdWiFiSettings, url))
			s.setState(proto.Provisioned)
			m.show(Status{Phase: Joined, Name: name})
			// Stop taking pairings at once now that it is provisioned. The bond the central made
			// stays until the window closes (Close removes it): removing it now would disconnect a
			// central still reading the result during doneHold.
			p.DisablePairing()
			chimeSaying(speaker.TonePaired, "joined_setup")
			ring.Paint(led.Solid(ringColor))
			idleT.Stop()
			doneC = time.After(improvDoneHold)
		}
	}
}

// clearStalePairable ensures a crash during a previous Improv window does not leave the adapter
// pairable on restart. If bluetoothd is already reachable it clears immediately; otherwise it
// retries in the background while Improv is not offering until bluetoothd answers or the startup
// retry limit elapses.
func (m *Improv) clearStalePairable(ctx context.Context) {
	try := func() bool {
		if m.isOpen() {
			return false
		}
		tctx, cancel := context.WithTimeout(ctx, clearPairableTimeout)
		defer cancel()
		if err := clearPairable(tctx); err != nil {
			if errors.Is(err, bluez.ErrPairingActive) {
				slog.Debug("improv: startup pairable cleanup deferred while pairing is active")
			} else {
				slog.Debug("improv: startup pairable cleanup waiting for bluetoothd", "err", err)
			}
			return false
		}
		return true
	}
	if try() {
		return
	}
	deadline := time.Now().Add(clearPairableLimit)
	go func() {
		t := time.NewTicker(clearPairableRetry)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if try() || time.Now().After(deadline) {
					return
				}
			}
		}
	}()
}

// offer advertises the service through the proxy's held radio.
func offer(advertisement, scanResponse []byte) (done func(), err error) {
	if !bluetooth.Here {
		return nil, bluetooth.ErrCannotOffer
	}
	return bluetooth.Get().Offer(advertisement, scanResponse)
}

type joinResult struct {
	err error
	url string // the setup page, once there is an address for it
}

// chars is where a session's values go: the Peripheral, or a test's record of them.
type chars interface {
	Set(uuid string, value []byte)
}

// peripheral is the Bluetooth peripheral lifecycle used by session (bluez.Peripheral, or a test fake).
type peripheral interface {
	chars
	Advertising() bool
	EnablePairing() error
	DisablePairing()
	Close() error
}

// Variables overridden in tests.
var (
	openPeripheral = func(root dbus.ObjectPath, serviceUUID string, chars []bluez.CharSpec, ad bluez.AdvertSpec) (peripheral, error) {
		return bluez.OpenPeripheral(root, serviceUUID, chars, ad)
	}

	holdProxy = func() func() {
		if !bluetooth.Here {
			return func() {}
		}
		return bluetooth.Get().Hold()
	}

	clearPairable        = bluez.ClearPairable
	clearPairableRetry   = 5 * time.Second
	clearPairableTimeout = 5 * time.Second
	clearPairableLimit   = 3 * time.Minute
	offerAdvert          = offer
	// A holder of its own: the screen's Wi-Fi page holds "setup" while this runs inside it, and a
	// session ending must not clear that.
	markSettingUp  = func(on bool) { wifi.Hold("improv", on) }
	improvIdle     = idle
	improvMost     = most
	improvDoneHold = doneHold
	improvScan     = wifi.Scan
	improvJoin     = wifi.Join
	improvSetupURL = setupURL
	openSetup      = func() { setup.Get().Open() }
)

// run is the characteristics' side of a session: what they hold, and changing it.
type run struct {
	p     chars
	state proto.State
	scan  func(context.Context) ([]wifi.Network, error)
	join  func(ctx context.Context, ssid, passphrase string) error
	// identify shows on the screen which device this is; the tone alone is silent at volume zero.
	identify func()
}

// joinSent joins the network sent, forgiving spaces at the ends that a phone's keyboard adds: a name
// no network around has, when one has it trimmed, is taken trimmed; and a passphrase with spaces at
// its ends that does not join is tried once more trimmed. Each try has joinFor.
func (s *run) joinSent(ctx context.Context, w proto.WiFi) error {
	ssid := w.SSID
	if t := strings.TrimSpace(ssid); t != ssid && t != "" {
		if nets, err := s.scan(ctx); err == nil && !seen(nets, ssid) && seen(nets, t) {
			slog.Info("improv: no network has the name sent, one has it without its spaces at the ends; taking that",
				"sent", ssid, "taken", t)
			ssid = t
		}
	}
	try := func(pass string) error {
		jctx, cancel := context.WithTimeout(ctx, joinFor)
		defer cancel()
		return s.join(jctx, ssid, pass)
	}
	err := try(w.Passphrase)
	if t := strings.TrimSpace(w.Passphrase); err != nil && t != w.Passphrase && ctx.Err() == nil {
		slog.Info("improv: the passphrase sent did not join; trying it again without its spaces at the ends",
			"ssid", ssid, "err", err)
		err = try(t)
	}
	return err
}

// seen is whether a network named ssid is among nets.
func seen(nets []wifi.Network, ssid string) bool {
	for _, n := range nets {
		if n.SSID == ssid {
			return true
		}
	}
	return false
}

func (s *run) setState(st proto.State) {
	s.state = st
	s.p.Set(proto.StateUUID, []byte{byte(st)})
}

func (s *run) setError(e proto.Error) { s.p.Set(proto.ErrorUUID, []byte{byte(e)}) }
func (s *run) result(b []byte)        { s.p.Set(proto.RPCResultUUID, b) }

// command handles one frame. It returns the network to join when the frame was one, ready to be.
func (s *run) command(ctx context.Context, b []byte) (proto.WiFi, bool) {
	f, err := proto.Parse(b)
	if err != nil {
		s.setError(proto.ErrInvalidRPC)
		return proto.WiFi{}, false
	}
	s.setError(proto.ErrNone)
	switch f.Command {
	case proto.CmdWiFiSettings:
		// Only while Authorized: not before the press, not while one is being joined, and not in
		// the seconds after one was, before the session closes.
		if s.state != proto.Authorized {
			if s.state != proto.Provisioning {
				s.setError(proto.ErrNotAuthorized)
			}
			return proto.WiFi{}, false
		}
		w, err := proto.ParseWiFi(f.Data)
		if err != nil {
			s.setError(proto.ErrInvalidRPC)
			return proto.WiFi{}, false
		}
		slog.Info("improv: joining the network sent", "ssid", w.SSID)
		s.setState(proto.Provisioning)
		return w, true
	case proto.CmdIdentify:
		chime(speaker.TonePairing)
		if s.identify != nil {
			s.identify()
		}
	case proto.CmdDeviceInfo:
		if s.state == proto.AuthorizationRequired {
			s.setError(proto.ErrNotAuthorized)
			return proto.WiFi{}, false
		}
		s.result(proto.Result(proto.CmdDeviceInfo, "TECHO5", layout.Version, hardware(), deviceName()))
	case proto.CmdScan:
		// Before the press, anyone in range could list the networks around the device.
		if s.state == proto.AuthorizationRequired {
			s.setError(proto.ErrNotAuthorized)
			return proto.WiFi{}, false
		}
		nets, err := s.scan(ctx)
		if err != nil {
			slog.Warn("improv: scan failed", "err", err)
		}
		s.result(scanResult(nets))
	default:
		s.setError(proto.ErrUnknownCommand)
	}
	return proto.WiFi{}, false
}

// setupURL is the setup page at the address the device now has: where the phone is sent next.
// A join is done once the network is associated, and the lease comes after: it waits up to leaseWait
// for the address, which is what the phone is to be handed. With none by then (a DHCP server that is
// slow or down) it hands back none, as Improv allows.
func setupURL(ctx context.Context) string {
	deadline := time.Now().Add(leaseWait)
	for {
		if addr := wifi.Current(ctx).Address; addr != "" {
			return fmt.Sprintf("http://%s:%d/", addr, web.Port)
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return ""
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(time.Second):
		}
	}
}

// deviceName is the name the device was given, or its host name before it has one.
func deviceName() string {
	if n := config.Get().Device.Name; n != "" {
		return n
	}
	h, _ := os.Hostname()
	return h
}

// hardware is the hardware variant for device info: the board as the device tree or the kernel
// names it, which is what tells one speaker from another without a build of its own for each.
func hardware() string {
	if b, err := os.ReadFile("/proc/device-tree/model"); err == nil {
		if m := strings.TrimRight(string(b), "\x00\n "); m != "" {
			return m
		}
	}
	if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "Hardware" {
				return strings.TrimSpace(v)
			}
		}
	}
	return "unknown"
}

func chime(notes []speaker.Note) {
	if config.Quiet() {
		return
	}
	speaker.Sound().Chime(notes)
}

// chimeSaying is chime with a spoken prompt after the tone (said), while the device is being set up:
// in first run, before a Home Assistant has it. Someone setting up a device with no screen has only
// its ring and its sounds to go by; one already set up knows the tones.
func chimeSaying(notes []speaker.Note, line string) {
	if settingUp() {
		notes = append(append([]speaker.Note{}, notes...), said(line)...)
	}
	chime(notes)
}

// settingUp is whether the prompts are said (a variable for the tests).
var settingUp = func() bool { return firstrun.Pending() && !firstrun.HomeConnected() }

func resetTimer(t *time.Timer, d time.Duration) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	t.Reset(d)
}

// Status is the offer as the screen shows it.
func (m *Improv) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

func (m *Improv) show(s Status) {
	m.mu.Lock()
	same := m.status == s
	m.status = s
	m.mu.Unlock()
	if !same {
		Changed.Emit(struct{}{})
	}
}

// blinks and blinkHalf are how often and how fast the screen blinks for Identify.
const (
	blinks    = 3
	blinkHalf = 300 * time.Millisecond
)

// blink lights the page and darkens it again, for as long as the offer is waiting for a network.
func (m *Improv) blink() {
	for i := range 2 * blinks {
		st := m.Status()
		if st.Phase != Waiting && st.Phase != Failed {
			return
		}
		st.Lit = i%2 == 0
		m.show(st)
		time.Sleep(blinkHalf)
	}
}

// scanResult is the one result a scan is answered with: for each network its name, its signal and how
// it is secured, the strongest first. A result holds 255 bytes, so the weakest are left out when there
// are more than fit; a network is never cut in half.
func scanResult(nets []wifi.Network) []byte {
	sort.SliceStable(nets, func(i, j int) bool { return nets[i].Signal > nets[j].Signal })
	var strs []string
	size := 0
	for _, n := range nets {
		auth := "OPEN"
		if n.Secured {
			auth = "WPA2"
		}
		trio := []string{n.SSID, strconv.Itoa(n.Signal), auth}
		need := 0
		for _, t := range trio {
			need += 1 + len(t)
		}
		if len(n.SSID) > 255 || size+need > 255 {
			continue
		}
		size += need
		strs = append(strs, trio...)
	}
	return proto.Result(proto.CmdScan, strs...)
}
