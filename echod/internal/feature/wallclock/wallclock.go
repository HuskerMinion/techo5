package wallclock

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/bluetooth"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// Here is whether this device has the Bluetooth stack the clock needs: BlueZ over BR/EDR. Not a
// panel, whose Bluetooth is Android's.
func Here() bool { return !layout.OnAndroid() }

func init() {
	if !Here() {
		return
	}
	component.Register(component.Device, Get(), component.Order(32))
}

const (
	// connectTimeout bounds one attempt at the clock. Out of range it keeps paging until the page
	// timeout, which is the kernel's, and then the loop waits before trying again.
	connectTimeout = 10 * time.Second

	// handshakeTimeout bounds the Discover handshake once the link is up.
	handshakeTimeout = 10 * time.Second

	// pairingWindow is how long "Pair the clock" looks for a clock in pairing mode, matching the
	// standalone bridge: enough time to hold the clock's button and put it down again.
	pairingWindow = 2 * time.Minute

	// pollInterval is the safety net under the timer hook: one look a second, which is also how
	// often the finish pulse has to be cleared.
	pollInterval = time.Second

	// idleWait is how long the loop sleeps with nothing to do. A switch or a pairing wakes it.
	idleWait = 30 * time.Second

	// statusAfterFails is how many attempts in a row fail before the status says "Waiting for the
	// clock". Publishing "Connecting" on every pass made the sensor alternate with "Waiting" every
	// ten seconds, which floods Home Assistant and made a last_changed-based monitor unusable.
	statusAfterFails = 3

	// sendFailsAllowed is how many steps in a row may fail to send on a link that is still up before
	// it is dropped. A failed step is tried again at the next poll, a second later.
	sendFailsAllowed = 3
)

// The reconnect waits are variables so tests can shorten them: a real attempt spends ten seconds
// paging before it can fail, and three of those make for a slow test.
var (
	// reconnectDelay is how long to wait after a link ends or a clock is not there before trying
	// again, so an absent clock costs a page timeout every so often rather than a busy loop.
	reconnectDelay = 10 * time.Second

	// reconnectDelayMax caps the back-off while the clock cannot be reached at all. Ten seconds is
	// right for a clock that is there and napping; a clock that is out of the room, or dead, would
	// otherwise be paged about four thousand times a day for nothing — which also keeps waking a
	// clock that is trying to sleep.
	reconnectDelayMax = 15 * time.Minute
)

// startingPollDefault is how often a Bluetooth the boot is still setting up is looked at again.
const startingPollDefault = time.Second

const (
	// sniffAfterDefault is how long to let the link settle after connecting before asking for
	// sniff mode: the Discover handshake and the first timeinfo are traffic, and the kernel leaves
	// sniff for each of them.
	sniffAfterDefault = 2 * time.Second

	// sniffEveryDefault is the safety tick: if a send's signal were missed, the link is asked
	// again at least this often. Traffic normally triggers a quicker request instead.
	sniffEveryDefault = 60 * time.Second

	// sniffTrafficDelayDefault is how long to wait after the last write before asking for sniff
	// mode again. It debounces a burst of directives, and is short enough that the clock sleeps
	// again a few seconds after a timer change rather than waiting for the next minute.
	sniffTrafficDelayDefault = 3 * time.Second
)

// Feature is the wall clock bridge.
type Feature struct {
	sw         *esphome.Switch
	pairButton *esphome.Button
	status     *esphome.TextSensor
	syncButton *esphome.Button
	lastSync   *esphome.TextSensor

	// wake is a switch, pairing or saved address asking the loop to look at the config again.
	wake chan struct{}

	// timerWake is the timer feature saying a timer started, changed, ended or rang. It is separate
	// from wake so a timer change cannot be mistaken for a config change by a live link.
	timerWake chan struct{}

	// sniffTrafficDelay is how long to wait after the last write before asking for sniff mode
	// again. A field rather than a package variable so a test can shorten it without racing a
	// live feature.
	sniffTrafficDelay time.Duration

	// sniffAfter and sniffEvery are the settling wait and the safety tick, as fields for the same
	// reason as sniffTrafficDelay.
	sniffAfter time.Duration
	sniffEvery time.Duration

	// requestSniff asks the controller for sniff mode on the link to an address. A field so the
	// tests do not need a Bluetooth adapter.
	requestSniff func(context.Context, string) error

	// btStarting is whether the boot still has the controller to itself (the ThinkSmart View, #1348):
	// it powers it off and on, which would drop a link made before that. The clock's link and its sniff
	// request go to the kernel and not through lib/bluez, so they ask here. startingPoll is how often.
	// Fields for the same reason as sniffTrafficDelay.
	btStarting   func() bool
	startingPoll time.Duration

	// gate is the radio: held by the loop while it dials and looks after a link, and by a pairing
	// attempt while it searches. One at a time, so a reconnect cannot take the adapter from a
	// pairing and a pairing cannot search with a live link up.
	gate sync.Mutex

	// syncAsked is the Sync wall clock button: the time is sent again at the next step of a live link.
	syncAsked atomic.Bool

	mu        sync.Mutex
	pairing   bool
	live      *conn     // the link the loop is serving, while it holds the gate
	syncShown time.Time // the last sync Home Assistant was shown
	shown     string
}

var (
	once   sync.Once
	shared *Feature
)

// Get is the wall clock bridge.
func Get() *Feature {
	once.Do(func() { shared = build() })
	return shared
}

func build() *Feature {
	f := &Feature{
		wake:              make(chan struct{}, 1),
		timerWake:         make(chan struct{}, 1),
		sniffAfter:        sniffAfterDefault,
		sniffEvery:        sniffEveryDefault,
		sniffTrafficDelay: sniffTrafficDelayDefault,
		requestSniff:      sniffClock,
		btStarting:        bluez.Starting,
		startingPoll:      startingPollDefault,
		sw: &esphome.Switch{Base: esphome.Base{
			ObjectID: "wall_clock", Name: "Wall clock", Icon: "mdi:clock-outline",
			Category: esphome.CategoryConfig,
		}},
		pairButton: &esphome.Button{Base: esphome.Base{
			ObjectID: "wall_clock_pair", Name: "Pair wall clock", Icon: "mdi:bluetooth-connect",
			Category: esphome.CategoryConfig,
		}},
		status: &esphome.TextSensor{Base: esphome.Base{
			ObjectID: "wall_clock_status", Name: "Wall clock status", Icon: "mdi:bluetooth",
			Category: esphome.CategoryDiagnostic,
		}},
		syncButton: &esphome.Button{Base: esphome.Base{
			ObjectID: "wall_clock_sync", Name: "Sync wall clock", Icon: "mdi:clock-check-outline",
			Category: esphome.CategoryConfig,
		}},
		// A text sensor, as Last boot is: a sensor's float32 holds a date only to the nearest minutes.
		lastSync: &esphome.TextSensor{Base: esphome.Base{
			ObjectID: "wall_clock_last_sync", Name: "Wall clock last sync", Icon: "mdi:clock-check-outline",
			Category: esphome.CategoryDiagnostic,
		}, DeviceClass: "timestamp"},
	}
	f.sw.OnCommand = f.SetOn
	f.syncButton.OnPress = f.Sync
	f.pairButton.OnPress = func() {
		if err := f.Pair(); err != nil {
			slog.Warn("wall clock: pairing not started", "err", err)
		}
	}
	return f
}

func (f *Feature) Name() string { return "wall clock" }

func (f *Feature) Entities() []esphome.Entity {
	return []esphome.Entity{f.sw, f.pairButton, f.status, f.syncButton, f.lastSync}
}

// Restore puts the switch back the way the device was left.
func (f *Feature) Restore(c config.Config) {
	f.sw.Set(c.WallClock.Enabled)
	if c.WallClock.Enabled {
		f.setStatus("Connecting")
	} else {
		f.setStatus("Off")
	}
}

// Enabled is the switch's state, as saved.
func (f *Feature) Enabled() bool { return config.Get().WallClock.Enabled }

// Address is the paired clock's address, or empty.
func (f *Feature) Address() string { return config.Get().WallClock.Address }

// Here is whether this device has the Bluetooth stack the clock needs; the setup page asks before it
// offers the section.
func (f *Feature) Here() bool { return Here() }

// Pairing is whether "Pair the clock" is looking now.
func (f *Feature) Pairing() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pairing
}

// Status is what the clock is doing, for Home Assistant and the setup page.
func (f *Feature) Status() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shown
}

// Set is the switch and the setup page: turn the bridge on or off, and save an address typed in.
func (f *Feature) Set(on bool, address string) error {
	if address != "" {
		hw, err := net.ParseMAC(strings.TrimSpace(address))
		if err != nil || len(hw) != 6 {
			return fmt.Errorf("%q is not a Bluetooth address", address)
		}
	}
	if err := config.Set().WallClock().Set(on, strings.TrimSpace(address)); err != nil {
		return err
	}
	f.sw.Set(on)
	if on {
		f.setStatus("Connecting")
	} else {
		f.setStatus("Off")
	}
	f.wakeLoop()
	return nil
}

// SetOn is the switch.
func (f *Feature) SetOn(on bool) {
	if err := f.Set(on, ""); err != nil {
		slog.Error("wall clock: saving the switch failed", "err", err)
		f.sw.Set(!on)
	}
}

// Pair looks for a clock in pairing mode, pairs with it, trusts it and saves its address. It returns
// once the search has started: the window lasts pairingWindow and its progress is in Status.
func (f *Feature) Pair() error {
	if !f.Enabled() {
		return errors.New("turn the wall clock on first")
	}
	f.mu.Lock()
	if f.pairing {
		f.mu.Unlock()
		return errors.New("already looking for a clock")
	}
	f.pairing = true
	live := f.live
	f.mu.Unlock()

	f.setStatus("Pairing")

	// Let go of the clock first: a live link is the loop's, and searching with it up would leave the
	// clock connected while bluetoothd is asked to pair it again. Closing it ends serve, and the gate
	// below waits for the loop to let go of the adapter.
	if live != nil {
		live.close()
	}

	safe.Go("wall clock pairing", func() {
		defer f.wakeLoop()
		// The search, and its two minutes, start once Bluetooth is up.
		for f.btStarting() {
			if !f.Enabled() {
				f.failed("Off") // turned off meanwhile
				return
			}
			time.Sleep(f.startingPoll)
		}
		f.gate.Lock()
		defer f.gate.Unlock()
		pairClock(f)
	})
	return nil
}

// pairClock is Pair's search. A variable for the tests, which have no Bluetooth adapter.
var pairClock = func(f *Feature) { f.pair(f.Address()) }

// dialClock connects to the clock. A variable for the tests, which have no Bluetooth adapter.
var dialClock = dial

// pair is Pair's search, on its own goroutine.
func (f *Feature) pair(known string) {
	defer func() {
		f.mu.Lock()
		f.pairing = false
		f.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), pairingWindow)
	defer cancel()

	a, err := bluez.Open(ctx)
	if err != nil {
		slog.Warn("wall clock: no bluetooth adapter to pair with", "err", err)
		f.failed("Pairing failed: no Bluetooth")
		return
	}
	defer a.Close()
	if !a.IsPowered() {
		if err := a.Powered(true); err != nil {
			slog.Warn("wall clock: could not power bluetooth", "err", err)
			f.failed("Pairing failed: Bluetooth is off")
			return
		}
	}

	// The Bluetooth proxy scans through this adapter as well. Take the radio off for the search and
	// put it back afterwards, so its scan stops and starts with ours rather than being stopped
	// underneath it by the Discover(false) below.
	release, free := holdRadio()
	if !free {
		slog.Warn("wall clock: pairing while Wi-Fi setup has the Bluetooth radio")
		f.failed("Pairing failed: Bluetooth is busy with Wi-Fi setup")
		return
	}
	defer release()

	// The clock may still be connected at the link level after the loop's RFCOMM socket was closed:
	// bluetoothd keeps a paired device's ACL up, and a channel the clock has not acknowledged
	// disconnecting stays busy for the next connect. Drop the link here, before discovery, so the
	// clock is free and the loop's next connect starts cleanly.
	if known != "" {
		if err := a.Disconnect(ctx, known); err != nil {
			slog.Debug("wall clock: no link to drop before pairing", "address", known, "err", err)
		}
	}

	if err := a.Discover(true); err != nil {
		slog.Warn("wall clock: could not start discovery", "err", err)
		f.failed("Pairing failed: could not search")
		return
	}
	defer func() {
		if err := a.Discover(false); err != nil {
			slog.Debug("wall clock: stopping discovery", "err", err)
		}
	}()

	d, ok := f.findClock(ctx, a, known)
	if !ok {
		f.failed("No clock found in pairing mode")
		return
	}
	f.setStatus("Pairing with " + displayName(d))

	// Stop searching before pairing. The pairing ends with bluetoothd asking the clock for its services,
	// and an inquiry still running beside it shares the radio: a clock pairing for the first time
	// answered too slowly and the pairing was dropped when the search timed out (techo5#511).
	if err := a.Discover(false); err != nil {
		slog.Debug("wall clock: stopping discovery before pairing", "err", err)
	}

	// The agent says no to pairings outside pairing mode; this is the one device it should say yes
	// to for the length of this attempt.
	// The adapter is not pairable outside pairing mode, and then the kernel turns this pairing into one
	// with no bond: the clock asks for a bond, gets none and stops answering until the link times out
	// (techo5#511). Pairable is ref-counted in bluez alongside Improv and Bluetooth audio pairing mode
	// so every successful SetPairable(true) must be paired with SetPairable(false).
	_, perr := a.SetPairable(true)
	if perr != nil {
		slog.Warn("wall clock: could not make the adapter pairable", "err", perr)
	}
	done := bluez.AllowPairing(d.Path)
	err = a.Pair(ctx, d.Address)
	done()
	// Release this hold; bluez keeps Pairable on if Bluetooth audio's pairing mode or an Improv
	// setup window still holds it (techo5#511).
	if perr == nil {
		if _, err := a.SetPairable(false); err != nil {
			slog.Warn("wall clock: could not make the adapter unpairable again", "err", err)
		}
	}
	if err != nil {
		// bluetoothd can report an error after the bond was made, so the clock's own state is what
		// decides whether to go on.
		if now, ok := a.Device(d.Address); ok && now.Paired {
			slog.Info("wall clock: paired, though bluetoothd reported an error", "err", err)
		} else {
			slog.Warn("wall clock: pairing failed", "address", d.Address, "err", err)
			f.failed("Pairing failed")
			return
		}
	}
	if err := a.Trust(d.Address, true); err != nil {
		slog.Warn("wall clock: could not trust the clock", "address", d.Address, "err", err)
	}

	// Keep the switch as it is: somebody may have turned the clock off while this was looking.
	on := f.Enabled()
	if err := config.Set().WallClock().Set(on, d.Address); err != nil {
		slog.Error("wall clock: saving the clock's address failed", "err", err)
		f.failed("Paired, but the address could not be saved")
		return
	}
	// The address is redacted in a diagnostics bundle by its shape; the clock's name is free text and is
	// not, so it is kept out of the log.
	slog.Info("wall clock: paired", "address", d.Address)

	f.mu.Lock()
	f.pairing = false
	f.mu.Unlock()
	if on {
		f.setStatus("Connecting")
		f.wakeLoop()
	} else {
		f.setStatus("Off")
	}
}

// holdRadio takes the radio off the Bluetooth proxy until the returned release, and reports whether
// it got it. A pairing search uses the same adapter, and the proxy's scan must stop and start with it
// rather than have its own discovery stopped by the search's Discover(false). On the Dot the proxy's
// radio is the controller itself; on a Show it is bluetoothd's LE discovery.
//
// False means the radio is lent to an advertisement the proxy cannot stop, such as Improv's Wi-Fi
// setup on a Dot: a search must not start discovery while that is up, since this controller refuses a
// scan that comes after advertising.
func holdRadio() (func(), bool) {
	if !bluetooth.Here {
		return func() {}, true
	}
	b := bluetooth.Get()
	// Ask before holding: a lent radio cannot scan for the clock anyway.
	if b.Offering() {
		return func() {}, false
	}
	release := b.Hold()
	// And again after: an offer may have started while the radio was stopping.
	if b.Offering() {
		release()
		return func() {}, false
	}
	return release, true
}

// findClock waits for the clock to answer discovery: the address saved before, or the name a clock
// in pairing mode advertises.
func (f *Feature) findClock(ctx context.Context, a *bluez.Adapter, known string) (bluez.Device, bool) {
	for {
		if !f.Enabled() {
			return bluez.Device{}, false
		}
		if d, ok := clockIn(a.Devices(), known); ok {
			return d, true
		}
		select {
		case <-ctx.Done():
			return bluez.Device{}, false
		case <-time.After(time.Second):
		}
	}
}

// clockIn is the clock among devices: the one at known, or one whose name is a clock's.
func clockIn(devices []bluez.Device, known string) (bluez.Device, bool) {
	for _, d := range devices {
		if known != "" {
			if strings.EqualFold(d.Address, known) {
				return d, true
			}
			continue
		}
		if looksLikeClock(d.Name) {
			return d, true
		}
	}
	return bluez.Device{}, false
}

// looksLikeClock is the name an Echo Wall Clock advertises in pairing mode.
func looksLikeClock(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "echowallclk") || strings.Contains(n, "ewcmickeymouse")
}

func displayName(d bluez.Device) string {
	if d.Name != "" {
		return d.Name
	}
	return d.Address
}

// failed leaves a pairing failure on the status sensor. The loop puts its own state back the next
// time the config changes.
func (f *Feature) failed(why string) {
	f.mu.Lock()
	f.pairing = false
	f.mu.Unlock()
	f.setStatus(why)
}

// setStatus publishes a change only, so a second-by-second loop does not flood Home Assistant.
func (f *Feature) setStatus(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pairing && !strings.HasPrefix(s, "Pairing") {
		return
	}
	if s == f.shown {
		return
	}
	f.shown = s
	f.status.Set(s)
}

func (f *Feature) wakeLoop() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// publishSync shows when the clock was last sent the time, once per send: a zero time (nothing sent on this
// link yet) and a time already shown change nothing.
func (f *Feature) publishSync(at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if at.IsZero() || at.Equal(f.syncShown) {
		return
	}
	f.syncShown = at
	f.lastSync.Set(at.UTC().Format(time.RFC3339))
}

// Sync sends the clock the time now, on top of the sends at connect and every half hour. With no clock
// connected there is nothing to send to: the next connect sends it anyway.
func (f *Feature) Sync() {
	f.mu.Lock()
	live := f.live != nil
	f.mu.Unlock()
	if !live {
		slog.Info("wall clock: no clock connected, nothing to sync")
		return
	}
	f.syncAsked.Store(true)
	select {
	case f.timerWake <- struct{}{}:
	default:
	}
}

// Run keeps the clock connected and showing the timers. The timer hook is the usual way a change is
// heard; the ticker is the safety net under it and what clears a finish pulse.
func (f *Feature) Run(ctx context.Context) error {
	cancel := timer.Get().Changed.Listen(func(struct{}) {
		select {
		case f.timerWake <- struct{}{}:
		default:
		}
	})
	defer cancel()

	delay := reconnectDelay
	fails := 0
	// failed counts a try that did not reach the clock and waits before the next. A wake (a pairing,
	// a newly saved address, the switch) starts the back-off over, so a clock just paired is tried
	// again soon if its first try misses, not after the wait the clock before it had reached.
	failed := func() {
		fails++
		if fails >= statusAfterFails {
			f.setStatus("Waiting for the clock")
		}
		if f.waitWoken(ctx, delay) {
			delay, fails = reconnectDelay, 0
		} else {
			delay = nextDelay(delay)
		}
	}

	for {
		if ctx.Err() != nil {
			return nil
		}
		cfg := config.Get().WallClock
		switch {
		case !cfg.Enabled:
			f.setStatus("Off")
			delay, fails = reconnectDelay, 0
			f.wait(ctx, idleWait)
			continue
		case cfg.Address == "":
			f.setStatus("No clock paired")
			delay, fails = reconnectDelay, 0
			f.wait(ctx, idleWait)
			continue
		}

		// Say "Connecting" once per run of attempts, not once per attempt.
		if fails == 0 {
			f.setStatus("Connecting")
		}

		// Pairing owns the radio while it searches. Wait for it rather than page a clock it may be
		// about to pair with, and take the gate before dialing so a search that starts now waits for
		// this attempt instead of overlapping with it.
		if f.Pairing() {
			// A pairing is a new clock, or the same one again: its try starts the back-off over, whatever
			// wait the clock before it had reached.
			f.wait(ctx, idleWait)
			delay, fails = reconnectDelay, 0
			continue
		}
		f.gate.Lock()
		if f.Pairing() {
			f.gate.Unlock()
			f.wait(ctx, idleWait)
			delay, fails = reconnectDelay, 0
			continue
		}
		// The config may have changed while the gate was held by a pairing.
		cfg = config.Get().WallClock
		if !cfg.Enabled || cfg.Address == "" {
			f.gate.Unlock()
			continue
		}

		// Bluetooth still being set up is not a clock that did not answer: nothing is logged and the
		// back-off does not grow.
		if f.btStarting() {
			f.gate.Unlock()
			if f.waitWoken(ctx, f.startingPoll) {
				delay, fails = reconnectDelay, 0
			}
			continue
		}

		c, err := dialClock(ctx, cfg.Address, connectTimeout, handshakeTimeout)
		if err != nil {
			f.gate.Unlock()
			if ctx.Err() != nil {
				return nil
			}
			slog.Warn("wall clock: could not connect", "address", cfg.Address, "err", err)
			failed()
			continue
		}
		// A pairing that began while this dial was in flight had no live link to close. Hand the
		// link over only if it did not: otherwise let it go and let the pairing have the adapter.
		if !f.setLive(c) {
			c.close()
			f.gate.Unlock()
			f.wait(ctx, idleWait)
			continue
		}

		b := New(Config{Timezone: time.Local}, ClockOutput{Sink: c})
		err = b.OnConnect(time.Now())
		// The time may have gone out before the step that failed: Last sync says so either way.
		f.publishSync(b.SyncedAt())
		if err != nil {
			slog.Warn("wall clock: the link failed at once", "err", err)
			f.clearLive(c)
			c.close()
			f.gate.Unlock()
			failed()
			continue
		}
		fails = 0
		delay = reconnectDelay
		f.setStatus("Connected")
		slog.Info("wall clock: connected", "address", cfg.Address)

		f.serve(ctx, c, b, cfg.Address)
		f.clearLive(c)
		c.close()
		f.gate.Unlock()
		if ctx.Err() != nil {
			return nil
		}
		slog.Info("wall clock: link ended", "err", c.Err())
		f.setStatus("Disconnected")
		f.wait(ctx, reconnectDelay)
	}
}

// nextDelay doubles the wait between attempts, up to reconnectDelayMax.
func nextDelay(d time.Duration) time.Duration {
	if d >= reconnectDelayMax {
		return reconnectDelayMax
	}
	if d *= 2; d > reconnectDelayMax {
		return reconnectDelayMax
	}
	return d
}

// setLive records the link the loop is serving, unless a pairing started first. It returns whether
// the link was taken: a false answer means the caller must close it and give the radio back.
func (f *Feature) setLive(c *conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pairing {
		return false
	}
	f.live = c
	return true
}

// clearLive forgets a link once it has ended. It only clears the link it was given, so a pairing
// cannot have a later connection's entry taken away by an earlier one.
func (f *Feature) clearLive(c *conn) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.live == c {
		f.live = nil
	}
}

// serve steps the bridge on every timer change and once a second until the link or the reason to
// hold it goes away.
func (f *Feature) serve(ctx context.Context, c *conn, b *Bridge, address string) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	// A send that fails on a link that is still up is tried again at the next poll: what was not
	// sent stays due in the bridge. Only a link that has gone, or keeps failing, ends the serve.
	fails := 0
	step := func() bool {
		now := time.Now()
		if f.syncAsked.Swap(false) {
			b.Resync()
		}
		err := b.Step(timers(now), now)
		f.publishSync(b.SyncedAt())
		if err != nil {
			fails++
			if c.Err() != nil || fails >= sendFailsAllowed {
				slog.Warn("wall clock: sending failed", "err", err)
				return false
			}
			slog.Info("wall clock: sending failed, trying again", "err", err)
			return true
		}
		fails = 0
		return true
	}
	if !step() {
		return
	}

	// The clock's radio is left listening in every slot unless somebody asks for sniff mode, and
	// the kernel drops back to active mode for every packet. Keep asking, quietly, for as long as
	// this link lives, with a quicker ask after anything is sent.
	sniffCtx, stopSniff := context.WithCancel(ctx)
	defer stopSniff()
	safe.Go("wall clock sniff", func() { f.keepSniffing(sniffCtx, address, c.Sent()) })

	for {
		select {
		case <-ctx.Done():
			return
		case <-c.Done():
			return
		case <-f.timerWake:
		case <-ticker.C:
		case <-f.wake:
			cfg := config.Get().WallClock
			if !cfg.Enabled || cfg.Address != address {
				return
			}
			continue
		}
		if !step() {
			return
		}
	}
}

// keepSniffing asks for sniff mode after the link has settled, again a few seconds after any write,
// and at least once a minute until the link goes away. The first failure on a link is logged at info
// level: a device without a usable raw HCI socket would otherwise stay in active mode silently.
// Repeats are debug-level, because a link that is already sniffing answers Command Disallowed and
// the clock must keep working either way. sent may be nil, which leaves only the periodic request.
func (f *Feature) keepSniffing(ctx context.Context, address string, sent <-chan struct{}) {
	ask := f.requestSniff
	if ask == nil {
		ask = sniffClock
	}
	warned := false
	sniff := func() {
		if f.btStarting() {
			return // asked for again after the next write, or at the next tick
		}
		err := ask(ctx, address)
		if err == nil {
			return
		}
		if ctx.Err() != nil {
			return
		}
		if warned {
			slog.Debug("wall clock: could not ask for sniff mode", "address", address, "err", err)
			return
		}
		slog.Info("wall clock: could not ask for sniff mode", "address", address, "err", err)
		warned = true
	}

	settle := f.sniffAfter
	if settle <= 0 {
		settle = sniffAfterDefault
	}
	initial := time.NewTimer(settle)
	defer initial.Stop()

	// A write takes the link out of sniff; ask again after the burst settles, not on every frame.
	var after *time.Timer
	var afterC <-chan time.Time
	defer func() {
		if after != nil {
			after.Stop()
		}
	}()
	arm := func() {
		delay := f.sniffTrafficDelay
		if delay <= 0 {
			delay = sniffTrafficDelayDefault
		}
		if after == nil {
			after = time.NewTimer(delay)
		} else {
			if !after.Stop() {
				select {
				case <-after.C:
				default:
				}
			}
			after.Reset(delay)
		}
		afterC = after.C
	}

	every := f.sniffEvery
	if every <= 0 {
		every = sniffEveryDefault
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-initial.C:
			sniff()
		case <-sent:
			arm()
		case <-afterC:
			afterC = nil
			sniff()
		case <-ticker.C:
			sniff()
		}
	}
}

// sniffResult turns an HCI status into an error. Zero is success, and Command Disallowed (0x0C) is
// the controller declining the request — usually because the link is already in sniff mode.
func sniffResult(status uint8) error {
	if status == 0 || status == 0x0C {
		return nil
	}
	return fmt.Errorf("sniff mode: HCI status 0x%02X", status)
}

// timers is the timer feature's list as the clock wants it: running timers only, each with the
// moment it ends, which is what the clock draws.
func timers(now time.Time) []Timer {
	held := timer.Get().List(now)
	out := make([]Timer, 0, len(held))
	for _, t := range held {
		if !t.Active {
			continue
		}
		out = append(out, Timer{ID: t.ID, Name: t.Name, Due: now.Add(t.Left)})
	}
	return out
}

// wait sleeps for d, or until the config changes. It answers false when the context is done.
func (f *Feature) wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-f.wake:
		return true
	case <-t.C:
		return true
	}
}

// waitWoken is wait that says whether it was the config changing that ended it, rather than the time
// running out or the context ending.
func (f *Feature) waitWoken(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-f.wake:
		return true
	case <-t.C:
		return false
	}
}
