// Package buttons owns the four buttons on top of the device, and the power key of one that has one.
//
// It reads the input nodes and says what happened. It does not know what any of it means: that a long
// press of the action button reaches the second assistant belongs to whatever is listening, and
// keeping the two apart is what lets the buttons work when nothing else does.
package buttons

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
	"github.com/HuskerMinion/techo5/echod/internal/service"
)

func init() {
	// Early: the buttons should work whatever else is wrong, so they must not be downstream of a
	// network listener or lost to one read error.
	component.Register(component.Hardware, Get(), component.Order(10),
		component.Supervise(service.Restart(time.Second, 30*time.Second)))
}

// Name is which button. The evdev codes are the device's own.
type Name string

const (
	Mute       Name = "mute"
	VolumeDown Name = "volume_down"
	VolumeUp   Name = "volume_up"
	Action     Name = "action"

	// Power is a power key that is not the mute. None of the Echos has one (the Show 5's KEY_POWER is
	// its mute button), so only a device whose codes name it reports it.
	Power Name = "power"
)

// Gestures are events of a made-up name, for a board with no action button (the Echo Pop's): the holds
// the action button has elsewhere, made of the buttons it does have (gestures_churro.go). Nothing else
// listens for them but the one thing each stands for.
const (
	// SetupHold: the setup page's hold, both volume keys held together. Reported once, as a Hold.
	SetupHold Name = "setup_hold"
)

// resetKey is the button held with volume down to reset the device for someone else: the action button
// everywhere but where a board has none (gestures_churro.go).
var resetKey = Action

// ResetKey is the button that goes with volume down in the reset combination.
func ResetKey() Name { return resetKey }

// LongPress is how long a button must be held to count as held rather than pressed, and
// RepeatInterval how fast a repeating button ramps while it is down.
const (
	LongPress      = 700 * time.Millisecond
	RepeatInterval = 200 * time.Millisecond
)

// Kind is what happened to a button.
type Kind string

const (
	// Tap is a short press. A repeating button reports it the moment it goes down, so a tap moves one
	// step; anything else reports it on release, once its length is known.
	Tap Kind = "tap"

	// Hold is the button still being down after LongPress. It is reported once, as it happens rather
	// than on release: waiting for release to act on a hold feels broken.
	Hold Kind = "hold"

	// Repeat is a repeating button still being down, every RepeatInterval.
	Repeat Kind = "repeat"

	// LongHold is a button that does not repeat still being down after longHoldAfter, reported once,
	// as it happens. It comes after that press's Hold, so whatever the hold started is still going
	// and is the listener's to undo. Devices where longHoldAfter is zero never report one.
	LongHold Kind = "long_hold"

	// DoubleTap is a second tap within doubleTap of the first, and comes after both of their Taps
	// rather than instead of them. The first tap has already acted by then - the action button starts
	// listening the moment it is let go, because a talk button that waits to see whether a second tap
	// is coming feels broken - so a listener for this undoes what the first one started, the way the
	// conversation already undoes the turn a hold began on its way to something longer.
	DoubleTap Kind = "double_tap"

	// TripleTap is a third tap within doubleTap of the second, and comes after that tap's Tap, the
	// way DoubleTap does. The pair before it has already been reported as a DoubleTap, so a listener
	// for both sees the double first. Three taps spend the run: a fourth starts a new one.
	TripleTap Kind = "triple_tap"
)

// doubleTap is how close each further tap of a double or triple has to be to the one before. Long enough for a deliberate double tap on a
// button people press with one finger, short enough that two separate presses are not mistaken for
// one gesture.
const doubleTap = 400 * time.Millisecond

// LongHolds reports whether this device reports LongHold at all.
func LongHolds() bool { return longHoldAfter > 0 }

// missing are the buttons a board is known not to have, though the build's others have them: set by
// the board's codes file (codes_dot.go: the Echo Input's volume keys). Nil elsewhere.
var missing map[Name]bool

// Missing is whether this board is known to lack n, so nothing should be offered for it.
func Missing(n Name) bool { return missing[n] }

// Has reports whether this device has the button at all, for listing only the buttons it has.
func Has(n Name) bool {
	for _, c := range codes {
		if c == n {
			return true
		}
	}
	return false
}

// claims are what has said it may take a button's event for itself (Claim), by the number Claim gave it.
var claims struct {
	mu   sync.Mutex
	next int
	fns  map[int]func(Event) bool
}

// Claim registers something that may take an event for itself, so the button's other listeners leave it
// alone: a feature that, for a while, gives a button a meaning of its own (feature/portal's sign-in on a
// Dot, while a network wants one). It sits here because the listeners that give way cannot import the
// feature that takes the event, which is above them. fn must answer the same before and after its own
// listener has acted on the event, since the listeners run in no set order, and must not wait on
// anything. cancel takes it back.
func Claim(fn func(Event) bool) (cancel func()) {
	claims.mu.Lock()
	defer claims.mu.Unlock()
	if claims.fns == nil {
		claims.fns = map[int]func(Event) bool{}
	}
	id := claims.next
	claims.next++
	claims.fns[id] = fn
	return func() {
		claims.mu.Lock()
		defer claims.mu.Unlock()
		delete(claims.fns, id)
	}
}

// lasts are what takes an event only when nothing on the device does (ClaimLast), and waits what says a
// press is one the device is waiting for (Await), each by the number it was given.
var (
	lasts registry[func(Event) string]
	waits registry[func(Event) bool]
)

// registry is a set of functions somebody registered, each until it is taken back.
type registry[F any] struct {
	mu   sync.Mutex
	next int
	fns  map[int]F
}

func (r *registry[F]) add(fn F) (cancel func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fns == nil {
		r.fns = map[int]F{}
	}
	id := r.next
	r.next++
	r.fns[id] = fn
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.fns, id)
	}
}

func (r *registry[F]) all() []F {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Collect(maps.Values(r.fns))
}

// ClaimLast registers something from outside the device that may take an event, an add-on's claim on the
// button (feature/addonhost): fn names who takes it, or "" for nobody. It is asked only when nothing
// registered with Claim takes the event, so one press never has two owners. As with Claim, fn must not
// wait on anything. cancel takes it back.
func ClaimLast(fn func(Event) string) (cancel func()) { return lasts.add(fn) }

// Await registers something on the device that may be waiting for a press while the button's other
// listeners act on it as ever, so it is no Claim: Wi-Fi setup over Bluetooth, where any press lets the
// phone in. What takes the presses from outside the device (ClaimLast) stands back for it (Awaited).
// cancel takes it back.
func Await(fn func(Event) bool) (cancel func()) { return waits.add(fn) }

// Awaited is whether something registered with Await is waiting for e.
func Awaited(e Event) bool {
	for _, fn := range waits.all() {
		if fn(e) {
			return true
		}
	}
	return false
}

// Claimed is whether anything registered with Claim or ClaimLast takes e for itself.
//
// While the controller is telling its listeners about e, the answer is the one it settled before the
// first of them ran (decided), so every listener gets the same one: a claim that turns on what the
// device is doing (a turn running, say) would otherwise answer the listener that ends the turn one way
// and the one after it the other. An event nobody is being told about, as a test or a stand-in makes
// one, is asked afresh.
func Claimed(e Event) bool {
	claimed, _ := decided(e)
	return claimed
}

// ClaimedBy is who took e through ClaimLast, or "" when nobody did or something on the device has it.
// The answer is the settled one, as Claimed's is.
func ClaimedBy(e Event) string {
	_, by := decided(e)
	return by
}

// decided is the answer send settled for e, or a fresh one for an event nobody is being told about.
func decided(e Event) (claimed bool, by string) {
	decisions.mu.Lock()
	d, ok := decisions.now[e]
	decisions.mu.Unlock()
	if ok {
		return d.claimed, d.by
	}
	return claimedNow(e)
}

// claimedNow asks every claim about e, the device's own first.
func claimedNow(e Event) (claimed bool, by string) {
	if claimedHere(e) {
		return true, ""
	}
	for _, fn := range lasts.all() {
		if by := fn(e); by != "" {
			return true, by
		}
	}
	return false, ""
}

// claimedHere asks the device's own claims (Claim) about e.
func claimedHere(e Event) bool {
	claims.mu.Lock()
	fns := make([]func(Event) bool, 0, len(claims.fns))
	for _, fn := range claims.fns {
		fns = append(fns, fn)
	}
	claims.mu.Unlock()
	for _, fn := range fns {
		if fn(e) {
			return true
		}
	}
	return false
}

// settle is who has e, for send. A long hold goes where the hold of the same press went, whatever came or
// ended in between: what took the hold through ClaimLast has the long hold too, and one the device kept
// is not offered outside it, so whatever the hold started here is undone here. The device's own claims
// are still asked about a long hold it kept: they may take a hold and leave holding on to another
// listener (feature/portal, and Bluetooth pairing after it).
func (c *Controller) settle(e Event) (claimed bool, by string) {
	if e.Kind == LongHold {
		c.mu.Lock()
		by, held := c.holds[e.Name]
		c.mu.Unlock()
		switch {
		case held && by != "":
			return true, by
		case held:
			return claimedHere(e), ""
		}
	}
	claimed, by = claimedNow(e)
	if e.Kind == Hold {
		c.mu.Lock()
		if c.holds == nil {
			c.holds = map[Name]string{}
		}
		c.holds[e.Name] = by
		c.mu.Unlock()
	}
	return claimed, by
}

// decisions are the answers Claimed gives for the events being told right now (send), by the event.
// Two readers telling the same event at the same moment share the entry, counted in n.
var decisions struct {
	mu  sync.Mutex
	now map[Event]decision
}

type decision struct {
	claimed bool
	by      string // who took it through ClaimLast
	n       int
}

// send tells the listeners about e, with the claim on it settled first (Claimed).
func (c *Controller) send(e Event) {
	claimed, by := c.settle(e)
	decisions.mu.Lock()
	if decisions.now == nil {
		decisions.now = map[Event]decision{}
	}
	d := decisions.now[e]
	if d.n == 0 {
		d.claimed, d.by = claimed, by
	}
	d.n++
	decisions.now[e] = d
	decisions.mu.Unlock()
	defer func() {
		decisions.mu.Lock()
		if d := decisions.now[e]; d.n <= 1 {
			delete(decisions.now, e)
		} else {
			d.n--
			decisions.now[e] = d
		}
		decisions.mu.Unlock()
	}()
	c.Events.Emit(e)
}

// Edge is a button going down or coming up.
type Edge struct {
	Name Name
	Down bool
	At   time.Time
}

// Event is one thing a button did.
type Event struct {
	Name Name
	Kind Kind
}

func (e Event) String() string { return string(e.Name) + " " + string(e.Kind) }

// repeats reports whether holding a button should keep acting. Volume ramps; nothing else does.
func repeats(n Name) bool { return n == VolumeUp || n == VolumeDown }

// Controller reads the buttons for the life of the process.
//
// One press usually means several things — the device acts on it, Home Assistant hears about it —
// so it is a hook rather than a callback. Listeners run on the reader goroutine and must not block:
// one that waits on something is one that stops the next button working.
type Controller struct {
	Events hook.Hook[Event]

	// Edges say each button going down or coming up as it happens, ahead of the events that press
	// reports, one per change of the button (a second finger on it is not one). A board's gestures are
	// made of them (gestures_churro.go), and what must know the state before a press acts on it.
	Edges hook.Hook[Edge]

	mu      sync.Mutex
	devices []*input.Device

	// tapped is when each button last reported a Tap, and taps how many taps in a row it has had
	// within doubleTap of each other, for recognizing a double or triple tap.
	tapped map[Name]time.Time
	taps   map[Name]int

	// down counts each button's presses still down, and went is when each last went down; see
	// Pressed.
	down map[Name]int
	went map[Name]time.Time

	// spent are the buttons whose press has been taken whole by a gesture (Spend): what they would go
	// on to report while they are still down is dropped.
	spent map[Name]bool

	// holds is who took the hold of each button's current press through ClaimLast, "" when the device
	// kept it, for that press's long hold (settle). A new press starts without one.
	holds map[Name]string
}

var (
	once   sync.Once
	shared *Controller
)

// Get is the buttons. There is one set.
func Get() *Controller {
	once.Do(func() { shared = &Controller{} })
	return shared
}

func (c *Controller) Name() string { return "buttons" }

// Start opens the input nodes. It is an error to find none: the buttons are the one part of the
// device that should work whatever else is wrong, so silently having none is worth a restart. A
// device without buttons of its own (Here) opens nothing, and Run waits for the end.
func (c *Controller) Start(context.Context) error {
	if !Here {
		slog.Info("no buttons of the device's own to read")
		return nil
	}
	if boardInit != nil {
		if err := boardInit(); err != nil {
			return fmt.Errorf("buttons: %w", err)
		}
	}
	devices, err := input.List()
	if err != nil {
		return fmt.Errorf("buttons: listing input devices: %w", err)
	}
	kept := devices[:0]
	for _, d := range devices {
		if notButtons[d.Name] || input.IsExternal(d.Path) {
			_ = d.Close()
			continue
		}
		kept = append(kept, d)
	}
	devices = kept
	if len(devices) == 0 && boardPoll == nil {
		return fmt.Errorf("buttons: no input devices")
	}

	c.mu.Lock()
	c.devices = devices
	c.mu.Unlock()

	slog.Debug("buttons ready", "devices", len(devices))
	return nil
}

// Close releases the nodes, which is also what unblocks the readers: a read on an input node waits
// for a key, so there is no stopping one except by closing it underneath.
func (c *Controller) Close() error {
	c.mu.Lock()
	devices := c.devices
	c.devices = nil
	c.mu.Unlock()

	for _, d := range devices {
		_ = d.Close()
	}
	return nil
}

// Run reads until ctx is canceled, or until a node fails. A failure is returned rather than logged
// so the supervisor reopens the nodes: a device that has gone away and come back is the usual reason,
// and a reader that has quietly exited leaves the device with dead buttons.
func (c *Controller) Run(ctx context.Context) error {
	c.mu.Lock()
	devices := c.devices
	c.mu.Unlock()

	// The readers get a context of this run's own: when one node fails and Run returns, the board's
	// poller, which nothing else stops, stops with it rather than running on beside the next run's.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	failed := make(chan error, len(devices)+2)
	for _, d := range devices {
		go func(d *input.Device) { failed <- c.watch(ctx, d) }(d)
	}
	if boardPoll != nil {
		go func() { failed <- boardPoll(ctx, c) }()
	}
	// The gestures are made of the buttons' own edges and are no input device's, so they are not
	// boardPoll: a device with no input nodes still fails to start (Start).
	if boardGestures != nil {
		go func() { failed <- boardGestures(ctx, c) }()
	}

	// Returning on cancellation without waiting is deliberate: the readers are blocked in a read that
	// only Close can interrupt, and the supervisor closes after Run returns.
	select {
	case <-ctx.Done():
		return nil
	case err := <-failed:
		return err
	}
}

// held tracks one button between its press and its release. This keypad emits no autorepeat, only
// press and release, so holding is timed here rather than counted from repeat events.
type held struct {
	mu     sync.Mutex
	long   bool
	over   bool
	timer  *time.Timer
	longer *time.Timer
	ticker *time.Ticker
	done   chan struct{}
}

// end stops what the press still has running, and reports whether this call was the one that ended it.
func (h *held) end() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.over {
		return false
	}
	h.over = true

	if h.timer != nil {
		h.timer.Stop()
	}
	if h.longer != nil {
		h.longer.Stop()
	}
	if h.done != nil {
		close(h.done)
		h.done = nil
	}
	if h.ticker != nil {
		h.ticker.Stop()
	}
	return true
}

// Spend takes what is left of the button's current press: its repeats and hold are not reported while
// it stays down, and the press is spent when it comes up. A gesture that has acted on a hold of a
// volume key calls it, so the key's ramp does not go on behind the gesture.
func (c *Controller) Spend(name Name) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.down[name] == 0 {
		return
	}
	if c.spent == nil {
		c.spent = map[Name]bool{}
	}
	c.spent[name] = true
}

func (c *Controller) isSpent(name Name) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.spent[name]
}

// On the Pop the volume-up key can be held with mute for phone pairing.
var suppressVolumeStep func(*Controller) bool

func (c *Controller) emit(name Name, kind Kind) {
	if name == VolumeUp && (kind == Repeat || kind == Tap) && suppressVolumeStep != nil && suppressVolumeStep(c) {
		return
	}
	if (kind == Repeat || kind == Hold || kind == LongHold) && c.isSpent(name) {
		return
	}
	c.send(Event{Name: name, Kind: kind})

	// A second and a third tap are gestures of their own, reported after the tap that completed them.
	// Volume repeats while it is held and its taps are steps rather than gestures, so it is left out.
	if kind != Tap || repeats(name) {
		return
	}
	now := time.Now()
	c.mu.Lock()
	if c.tapped == nil {
		c.tapped = map[Name]time.Time{}
		c.taps = map[Name]int{}
	}
	last := c.tapped[name]
	if last.IsZero() || now.Sub(last) > doubleTap {
		c.taps[name] = 0
	}
	c.taps[name]++
	run := c.taps[name]
	c.tapped[name] = now
	// The run is spent at three: four taps are a triple and then a single, not a triple and another
	// double.
	if run >= 3 {
		c.taps[name] = 0
		c.tapped[name] = time.Time{}
	}
	c.mu.Unlock()

	switch run {
	case 2:
		c.send(Event{Name: name, Kind: DoubleTap})
	case 3:
		c.send(Event{Name: name, Kind: TripleTap})
	}
}

// Pressed reports whether a button is down now, and when it last went down. A press still reads as
// down while its listeners hear the release, so whatever a tap does is done before it is let go: the
// mute's watch after a hold leaves the line alone in between, where the hardware may have moved it
// for the press before the tap arrives.
func (c *Controller) Pressed(name Name) (down bool, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.down[name] > 0, c.went[name]
}

// mark records a button going down or coming up, for Pressed.
func (c *Controller) mark(name Name, down bool) {
	var edge *Edge
	c.mu.Lock()
	if c.down == nil {
		c.down, c.went = map[Name]int{}, map[Name]time.Time{}
	}
	if down {
		c.down[name]++
		c.went[name] = time.Now()
		if c.down[name] == 1 {
			delete(c.holds, name)
			edge = &Edge{Name: name, Down: true, At: c.went[name]}
		}
	} else if c.down[name] > 0 {
		c.down[name]--
		if c.down[name] == 0 {
			delete(c.spent, name)
			edge = &Edge{Name: name, At: time.Now()}
		}
	}
	c.mu.Unlock()
	if edge != nil {
		c.Edges.Emit(*edge)
	}
}

func (c *Controller) watch(ctx context.Context, d *input.Device) error {
	down := map[uint16]*held{}
	defer func() {
		for code, h := range down {
			c.abandon(codes[code], h)
		}
	}()

	for {
		e, err := d.Read()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("buttons: reading %s: %w", d.Path, err)
		}
		if e.Type == input.EvSw {
			if name, ok := switchTaps[e.Code]; ok {
				c.emit(name, Tap)
			}
			continue
		}
		if e.Type != input.EvKey {
			continue
		}
		name, ok := codes[e.Code]
		if !ok {
			continue
		}

		switch e.Value {
		case 1:
			down[e.Code] = c.pressed(name)
		case 0:
			h, ok := down[e.Code]
			if !ok {
				continue
			}
			delete(down, e.Code)
			c.released(name, h)
		}
	}
}

// boardInit, where a board sets it, readies its buttons before they are read (iris.go: the pins).
var boardInit func() error

// boardPoll, where a board sets it, reads buttons that are no input device's (sparrow.go: the Lenovo
// Smart Clock's, read off its pins) alongside the input nodes, until ctx ends. An error restarts the
// buttons as a failed node does.
var boardPoll func(ctx context.Context, c *Controller) error

// boardGestures, where a board sets it, reports the holds a board with fewer buttons makes of those it
// has (gestures_churro.go), until ctx ends. It is not boardPoll: that one stands in for input devices,
// and Start takes its being set to mean a board may have none.
var boardGestures func(ctx context.Context, c *Controller) error

// switchTaps, where a board sets it, are switches (EV_SW codes) reported as a tap of a button each
// time they move: a slide switch where another device has a button. Nil on every Echo.
var switchTaps map[uint16]Name

// isUp, where a board sets it, reads from the hardware that a button is up, past the kernel's events. It is
// false for a button that is down or cannot be read.
var isUp func(Name) bool

// releaseMissed is whether the button of a press that is due to become a hold is up already. The press is
// then released here.
func (c *Controller) releaseMissed(name Name, h *held) bool {
	if isUp == nil || !isUp(name) {
		return false
	}
	slog.Info("button already up: its release was missed", "button", name)
	c.released(name, h)
	return true
}

// abandon ends a press without an event.
func (c *Controller) abandon(name Name, h *held) {
	if h.end() {
		c.mark(name, false)
	}
}

// pressed starts tracking a button that has just gone down.
func (c *Controller) pressed(name Name) *held {
	c.mark(name, true)
	h := &held{}

	// A repeating button acts at once and then ramps, so a tap moves one step.
	if repeats(name) {
		c.emit(name, Tap)

		h.done = make(chan struct{})
		h.ticker = time.NewTicker(RepeatInterval)
		go func(done <-chan struct{}, t *time.Ticker) {
			for {
				select {
				case <-done:
					return
				case <-t.C:
					c.emit(name, Repeat)
				}
			}
		}(h.done, h.ticker)
	}

	// Held while the timers are set: the first of them can end the press (releaseMissed), which stops both.
	h.mu.Lock()
	defer h.mu.Unlock()
	h.timer = time.AfterFunc(LongPress, func() {
		if c.releaseMissed(name, h) {
			return
		}
		// The release can have come while the level was read, and has then reported the tap.
		h.mu.Lock()
		over := h.over
		h.long = !over
		h.mu.Unlock()
		if over {
			return
		}

		// A repeating button keeps ramping until it is let go, and anything else may still reach a
		// long hold, so nothing is stopped here: the timer has fired, and release stops the rest.
		c.emit(name, Hold)
	})
	if longHoldAfter > 0 && !repeats(name) {
		h.longer = time.AfterFunc(longHoldAfter, func() {
			if c.releaseMissed(name, h) {
				return
			}
			h.mu.Lock()
			over := h.over
			h.mu.Unlock()
			if !over {
				c.emit(name, LongHold)
			}
		})
	}
	return h
}

// released finishes a button. A tap is reported here for anything that did not already report one on
// the way down, and nothing is reported for a button that was held: the hold was the event.
func (c *Controller) released(name Name, h *held) {
	if !h.end() {
		return
	}
	defer c.mark(name, false)

	h.mu.Lock()
	long := h.long
	h.mu.Unlock()

	if long || repeats(name) {
		return
	}
	c.emit(name, Tap)
}
