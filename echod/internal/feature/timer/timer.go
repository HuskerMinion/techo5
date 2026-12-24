// Package timer is a kitchen timer: Home Assistant keeps the timers, the device counts them down on
// the ring and rings when one finishes.
//
// Home Assistant sends an event when a timer starts, is changed, is canceled or finishes, and
// nothing in between — so the countdown here is local arithmetic against a monotonic clock, corrected
// whenever an event arrives. A finished timer is dropped at that end, so the ringing is entirely this
// device's to start and to stop.
package timer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

func init() {
	component.Register(component.Device, Get(), component.Order(31))

	// Only a silence, and no snooze: a timer cannot be put off, so an offer accepted beside a
	// ringing alarm stops the timer and snoozes the alarm, which is what somebody means.
	ring.Silences(func() bool { return Get().Stop() })
}

const (
	// refresh is how often the countdown is redrawn. The frame is only sent when it changes, so a long
	// timer costs nothing between segments.
	refresh = 250 * time.Millisecond
)

// lostAfter is how long a timer from Home Assistant may sit at zero before the device ends it itself. Its
// finishing event crosses the same link the timer was set over, so it arrives in a moment; this is only
// about how long to wait for one that is not coming, and being generous costs a stuck line for a while.
const lostAfter = 10 * time.Second

// resumeWithin is how late a timer of the device's own may still ring after a restart; the alarm's
// ResumeWithin, and for the same reasons. Not imported: alarm imports this package.
const resumeWithin = 2 * time.Minute

// ForgetGrace is how long Home Assistant's timers are kept after it stops listening, in case the
// link is only reconnecting: they are still Home Assistant's, and dropping them at once takes the
// countdown off the screen and off the wall clock for a blink. A link that is back within it carries
// on as if nothing happened; one that is not leaves a countdown this device can no longer follow.
const ForgetGrace = time.Minute

// Timers is every timer Home Assistant has told this device about.
type Timers struct {
	countdown *led.Claim
	look      *look

	// names is what is counting down and what is left of each, which is also what Home Assistant is told:
	// the ring itself can only ever say that something is, and after a restart of Home Assistant this is
	// the one place a timer of its own can still be watched.
	names *esphome.TextSensor

	// next is the timer that ends soonest, as a countdown for a dashboard and for automations (next.go).
	next next

	// woke is how a new timer restarts the redraw, which stops while there is nothing counting down.
	woke chan struct{}

	// forgetWait is a ForgetAfter waiting out its grace, closed to call it off if Home Assistant
	// listens again before the grace runs out.
	forgetWait chan struct{}

	mu   sync.Mutex
	held map[string]*timer

	// ended is when a timer was ended here because its event from Home Assistant never came, so that an
	// event arriving late does not ring it a second time.
	ended map[string]time.Time

	// waiting is saved timers not yet restored, because the clock was not set when the device came
	// up. Kept so a save meanwhile writes them back rather than dropping them.
	waiting []config.LocalTimer
	stop    func()
	rang    string    // the name of what is ringing, for the screen
	rangAt  time.Time // when it began, for alarms_list's ringing
	shown   []led.Color

	// listState is whether the Home Assistant connected now takes the device's actions, as far as the
	// device found out, and listConn counts its connections, so that an answer from an earlier one is not
	// taken for this one's. listGone is the stand-ins of timers canceled here that Home Assistant could
	// not be told about yet, and listQuiet until when what Home Assistant says of a stand-in is what it
	// had before it went away (mirror.go).
	listState listState
	listConn  int
	listGone  []string
	listQuiet time.Time

	// Changed fires when a timer starts, changes, ends or rings, and when the ringing stops.
	Changed hook.Hook[struct{}]

	// Owned fires when a timer an add-on owns rings, when that ring is stopped, and when the timer is
	// canceled by anything but the add-on itself: the add-on is told what became of its timer.
	Owned hook.Hook[OwnedEvent]

	// owners are the add-on timers ringing now, told when the ring is stopped (rungOut).
	ringingOwned []OwnedEvent
}

// OwnedEvent is what became of a timer an add-on owns: State is "ringing", "stopped" or "canceled".
// Name is the add-on's own name for it. Quiet is a timer that ran out in quiet hours: it made no sound,
// and no ring follows to be stopped.
type OwnedEvent struct {
	Owner, ID, Name, State string
	Quiet                  bool
}

// Countdown is a timer as the screen shows it. Local is one of the device's own, which the screen
// may cancel; Home Assistant's are canceled where they were set. Silent is one of the device's own
// started with timer_start_silent: it shows a wait an automation keeps, so the automation ends it, and
// the screen and the assistant leave it alone the way they leave Home Assistant's.
type Countdown struct {
	ID     string
	Name   string
	Left   time.Duration
	Total  time.Duration
	Active bool
	Local  bool
	Silent bool
	// Owner is the add-on that set it, if one did; it is the device's own timer all the same. Name then
	// says whose it is ("Meals: rice"), and OwnName is the add-on's own name for it ("rice").
	Owner   string
	OwnName string
}

// List is every timer, soonest running first and paused ones after.
func (t *Timers) List(now time.Time) []Countdown {
	t.mu.Lock()
	out := make([]Countdown, 0, len(t.held))
	for id, c := range t.held {
		out = append(out, Countdown{ID: id, Name: c.name, Left: c.remaining(now), Total: c.total, Active: c.active,
			Local: c.local, Silent: c.silent, Owner: c.owner, OwnName: c.ownName})
	}
	t.mu.Unlock()
	slices.SortFunc(out, func(a, b Countdown) int {
		if a.Active != b.Active {
			if a.Active {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.Left, b.Left), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// RingingName is the name of the timer ringing now, if one is.
func (t *Timers) RingingName() (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rang, t.stop != nil
}

// Rung is a timer ringing now: its name, and when it began to ring.
type Rung struct {
	Name  string
	Since time.Time
}

// RingingNow is the timer ringing now, if one is. It is what alarms_list answers as its ringing when no
// alarm is (#736): a ringing timer has left the list of timers, so nothing else there would say so.
func (t *Timers) RingingNow() (Rung, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return Rung{Name: t.rang, Since: t.rangAt}, t.stop != nil
}

// timer is one of them. left is what was last known and at is when that was true, so a running timer
// is left minus however long ago that was.
type timer struct {
	name   string
	total  time.Duration
	left   time.Duration
	at     time.Time
	active bool

	// local is a timer set on the device rather than by Home Assistant: it finishes here, from this
	// clock, so it runs with Home Assistant away.
	local bool

	// silent is a timer that only shows (timer_start_silent): it runs out without ringing, and is not
	// saved, since what it shows is a wait in Home Assistant that a restart has ended anyway. color is
	// the ring's, Timer countdown color when it is unset.
	silent bool
	color  led.Color

	// owner is the add-on that set it (StartOwned), which alone lists and cancels it through the API,
	// and ownName its name for it; name carries the add-on's name before it, for whoever sees it.
	owner, ownName string

	// ha is the id of this timer's stand-in in Home Assistant's timer list, for one of the device's own
	// while it has one, and listing is a stand-in being added (mirror.go).
	ha      string
	listing bool
}

// due is when this timer runs out, as well as the device can tell: from when it was started and how long
// it was set for. A paused timer holds where it was stopped, so its due time is not a moment.
func (t *timer) due() time.Time { return t.at.Add(t.left) }

func (t *timer) remaining(now time.Time) time.Duration {
	if !t.active {
		return t.left
	}
	return max(t.left-now.Sub(t.at), 0)
}

var (
	once   sync.Once
	shared *Timers
)

func Get() *Timers {
	once.Do(func() { shared = build() })
	return shared
}

func build() *Timers {
	t := &Timers{
		countdown: led.Get().Claim(led.PriorityTimer),
		names: &esphome.TextSensor{
			Base: esphome.Base{
				ObjectID: "timers",
				Name:     "Timers",
				Icon:     "mdi:timer-outline",
				Category: esphome.CategoryDiagnostic,
			},
		},
		next: newNext(),
		woke: make(chan struct{}, 1),
		held: map[string]*timer{},
	}
	// No timers yet, the state the sensor returns to when the last one ends; until something was set,
	// Home Assistant showed it as unknown.
	t.names.Set("")
	t.look = newLook(t.show)
	return t
}

func (t *Timers) Name() string { return "timers" }

func (t *Timers) Entities() []esphome.Entity {
	return append([]esphome.Entity{t.names, t.next.ends, t.next.label}, t.look.entities()...)
}

// Actions let Home Assistant set and cancel the device's own timers, which run and ring here with Home
// Assistant away. Its own timers, set by voice through Assist, are canceled the same way they were set.
func (t *Timers) Actions() []*esphome.Action {
	return append([]*esphome.Action{
		{
			Name:    "timer_start",
			Args:    []esphome.Arg{{Name: "duration", Type: esphome.ArgString}, {Name: "label", Type: esphome.ArgString}},
			Answers: true,
			Run: func(c esphome.Call) (any, error) {
				d, err := ParseDuration(c.String("duration"))
				if err != nil {
					return nil, err
				}
				return map[string]string{"id": t.Start(strings.TrimSpace(c.String("label")), d)}, nil
			},
		},
		{
			Name: "timer_cancel",
			Args: []esphome.Arg{{Name: "id", Type: esphome.ArgString}},
			Run: func(c esphome.Call) (any, error) {
				return nil, t.cancelFromHA(strings.TrimSpace(c.String("id")))
			},
		},
		{
			// timer_start that never rings, in a color of its own. Home Assistant requires every argument on
			// every call, so these could not be added to timer_start: this is its own action.
			Name: "timer_start_silent",
			Args: []esphome.Arg{
				{Name: "duration", Type: esphome.ArgString},
				{Name: "label", Type: esphome.ArgString},
				{Name: "color", Type: esphome.ArgString},
			},
			Answers: true,
			Run: func(c esphome.Call) (any, error) {
				d, err := ParseDuration(c.String("duration"))
				if err != nil {
					return nil, err
				}
				col, err := parseColor(c.String("color"))
				if err != nil {
					return nil, err
				}
				return map[string]string{"id": t.StartSilent(strings.TrimSpace(c.String("label")), d, col)}, nil
			},
		},
	}, t.controlActions()...)
}

// cancelFromHA cancels one of the device's own timers by id, or every one of them for "all".
func (t *Timers) cancelFromHA(id string) error {
	if id == "all" {
		n := 0
		for _, c := range t.List(time.Now()) {
			if c.Local && t.Cancel(c.ID) {
				n++
			}
		}
		slog.Info("timers canceled from home assistant", "count", n)
		return nil
	}
	if id != "" && !strings.HasPrefix(id, localPrefix) {
		named, err := t.localNamed(id)
		if err != nil {
			return err
		}
		id = named
	}
	if !t.Cancel(id) {
		return fmt.Errorf("timers: no timer %q on this device", id)
	}
	slog.Info("timer canceled from home assistant", "id", id)
	return nil
}

// localNamed is the id of the one timer of the device's own with this label, for a caller that has the
// label and not the id: an assistant that started it and was not given the answer, say. Two with the same
// label are named by their ids rather than guessed between, and a label none of the device's own timers
// has is taken for one of Home Assistant's, which are canceled where they were set.
func (t *Timers) localNamed(label string) (string, error) {
	var ids []string
	for _, c := range t.List(time.Now()) {
		if c.Local && strings.EqualFold(strings.TrimSpace(c.Name), label) {
			ids = append(ids, c.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", errors.New("timers: the timer of that name was set through Home Assistant; cancel it there")
	case 1:
		return ids[0], nil
	}
	slices.Sort(ids)
	return "", fmt.Errorf("timers: %d timers have that name; give one of their ids: %s", len(ids), strings.Join(ids, ", "))
}

// Run redraws the countdown while there is one, and waits to be woken while there is not.
func (t *Timers) Run(ctx context.Context) error {
	for {
		if !t.counting() {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.woke:
			}
			continue
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(refresh):
		}
		t.ripe(time.Now())
		t.show()
	}
}

func (t *Timers) counting() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.soonest(time.Now()) != nil
}

// localPrefix marks the ids of timers set on the device. Home Assistant's ids are its own and never
// look like this.
const localPrefix = "local:"

// localList is the device's own timers as they are saved, with an absolute finish time rather than a
// duration left: a duration left means nothing once the process has stopped. Call it with the lock
// held.
func localList(held map[string]*timer, now time.Time) []config.LocalTimer {
	var out []config.LocalTimer
	for id, c := range held {
		// An add-on's timer is not written down: it belongs to a program that is running, and setting
		// one must cost the flash nothing, however often an add-on does it. One that outlives a restart
		// of the daemon is set again by the add-on, which is told nothing is left (timer.list).
		if !c.local || c.silent || c.owner != "" {
			continue
		}
		saved := config.LocalTimer{ID: id, Name: c.name, Total: c.total, HA: c.ha}
		if c.active {
			saved.Finish = now.Add(c.remaining(now))
		} else {
			saved.Left = c.left
		}
		out = append(out, saved)
	}
	slices.SortFunc(out, func(a, b config.LocalTimer) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// saved is what is written down: the timers held, and any still waiting for the clock to be
// restored, which a save made meanwhile must not drop. Call it with the lock held.
func (t *Timers) saved(now time.Time) []config.LocalTimer {
	return append(localList(t.held, now), t.waiting...)
}

// clockSet reports whether the wall clock has been set: before NTP a device reads 1970. The alarm
// scheduler's test, repeated here because alarm imports this package.
func clockSet(now time.Time) bool { return now.Year() >= 2025 }

// clockPoll is how often restoring timers looks for the clock to have been set.
const clockPoll = 5 * time.Second

// saveLocal writes the device's own timers down. Called when one is set, canceled or finishes, and
// never on a tick: every set marshals the whole config and fsyncs it.
func saveLocal(list []config.LocalTimer) {
	if err := config.Set().Timers().Local(list); err != nil {
		slog.Warn("saving the timers failed", "err", err)
	}
}

// Restore brings back the timers the device set itself.
//
// One that finished while the device was off does not ring. A crash loop would otherwise be a device
// that screams every time it boots, and a timer whose moment went by unheard is not made right by
// sounding an hour later — it is said out loud instead, which is more than it used to get.
//
// With the clock not yet set it waits for it: a finish time read against 1970 is a timer that runs
// for fifty years, or one that finished while the device was off taken for one still to come.
func (t *Timers) Restore(c config.Config) {
	t.look.restore(c.Ring)
	if len(c.Timers.Local) == 0 {
		return
	}
	if !clockSet(time.Now()) {
		t.mu.Lock()
		t.waiting = c.Timers.Local
		t.mu.Unlock()
		slog.Info("timers wait for the clock before they are restored", "count", len(c.Timers.Local))
		safe.Go("timers wait for the clock", func() {
			for !clockSet(time.Now()) {
				time.Sleep(clockPoll)
			}
			t.mu.Lock()
			list := t.waiting
			t.waiting = nil
			t.mu.Unlock()
			t.restore(list, time.Now())
		})
		return
	}
	t.restore(c.Timers.Local, time.Now())
}

// restore brings back saved timers against a clock that can be trusted.
func (t *Timers) restore(list []config.LocalTimer, now time.Time) {
	var live []config.LocalTimer
	var resume string

	t.mu.Lock()
	for _, s := range list {
		switch {
		case !s.Finish.IsZero() && !s.Finish.After(now):
			// Just finished, as when a restart lands on it, rings; longer ago is written down and
			// shown instead, or a device that crashes while ringing would ring on every start.
			if now.Sub(s.Finish) <= resumeWithin {
				resume = cmp.Or(s.Name, "Timer")
			} else {
				ring.Missed("timer", s.Name, s.Finish)
			}
			continue
		case !s.Finish.IsZero():
			t.held[s.ID] = &timer{name: s.Name, total: s.Total, left: s.Finish.Sub(now), at: now, active: true, local: true, ha: s.HA}
		default:
			t.held[s.ID] = &timer{name: s.Name, total: s.Total, left: s.Left, at: now, local: true, ha: s.HA}
		}
		live = append(live, s)
	}
	// Everything held, not just what came back: timers may have been set while this waited.
	saved := t.saved(now)
	t.mu.Unlock()

	if len(live) != len(list) {
		saveLocal(saved)
	}
	if resume != "" {
		slog.Info("ringing a timer that finished as the device was starting", "label", activity.Said(resume))
		t.startRinging(resume)
	}
	if len(live) > 0 {
		slog.Info("timers restored", "count", len(live))
		select {
		case t.woke <- struct{}{}:
		default:
		}
		t.show()
		t.publish()
		t.Changed.Emit(struct{}{})
	}
}

// Start sets a timer of the device's own and returns its id. It counts down, shows and rings exactly
// as one from Home Assistant does, because from here on it is the same timer.
func (t *Timers) Start(name string, d time.Duration) string {
	return t.start(&timer{name: name, total: d}, d)
}

// StartSilent sets a timer of the device's own that only shows, in c (Timer countdown color when it is unset):
// at zero it leaves the ring without ringing. Home Assistant's wait for something, a device joining the
// home say, shown on the ring; what happens when the wait runs out is Home Assistant's to say.
func (t *Timers) StartSilent(name string, d time.Duration, c led.Color) string {
	return t.start(&timer{name: name, total: d, silent: true, color: c}, d)
}

// StartOwned is Start for an add-on (feature/addonapi): the same timer, which the add-on alone lists and
// cancels through the API, and which goes when the add-on is removed. It is shown as the add-on's,
// "label: name" (label alone for one with no name), so nobody takes it for a timer they set. It is
// not saved, and rings silently in quiet hours (end).
func (t *Timers) StartOwned(owner, label, name string, d time.Duration) string {
	shown := label
	if name != "" {
		shown = label + ": " + name
	}
	return t.start(&timer{name: shown, ownName: name, total: d, owner: owner}, d)
}

// OwnedBy is the timers an add-on owns, soonest first.
func (t *Timers) OwnedBy(owner string, now time.Time) []Countdown {
	var out []Countdown
	for _, c := range t.List(now) {
		if owner != "" && c.Owner == owner {
			out = append(out, c)
		}
	}
	return out
}

// CancelOwned cancels one of an add-on's timers, and is false for one that is not its own. The add-on
// asked, so it is not told.
func (t *Timers) CancelOwned(owner, id string) bool {
	t.mu.Lock()
	c, ok := t.held[id]
	mine := ok && owner != "" && c.owner == owner
	t.mu.Unlock()
	return mine && t.cancel(id, false)
}

// CancelAllOwned cancels every timer an add-on owns, for one being removed, and stops its ring if its
// timer is ringing: nothing of an add-on that is gone keeps going.
func (t *Timers) CancelAllOwned(owner string) int {
	n := 0
	for _, c := range t.OwnedBy(owner, time.Now()) {
		if t.cancel(c.ID, false) {
			n++
		}
	}
	t.mu.Lock()
	var mine, others bool
	for _, e := range t.ringingOwned {
		if e.Owner == owner {
			mine = true
		} else {
			others = true
		}
	}
	stop := t.stop
	t.mu.Unlock()
	// A ring of its timer alone is stopped; one it shares with another timer goes on for that one.
	if mine && !others && stop != nil {
		stop()
	}
	return n
}

func (t *Timers) start(c *timer, d time.Duration) string {
	if d <= 0 {
		return ""
	}
	id := localPrefix + strconv.FormatInt(time.Now().UnixNano(), 36)
	t.mu.Lock()
	now := time.Now()
	c.left, c.at, c.active, c.local = d, now, true, true
	t.held[id] = c
	saved := t.saved(now)
	t.mu.Unlock()

	if !c.silent && c.owner == "" {
		saveLocal(saved)
	}
	// An add-on's are not logged at Info: it may set them as often as its limit lets it, and the log is
	// on the flash.
	if c.owner != "" {
		slog.Debug("timer set by an add-on", "owner", c.owner, "for", d)
	} else {
		slog.Info("timer set here", "label", activity.Said(c.name), "for", d, "silent", c.silent)
	}
	t.listAdd(id)

	select {
	case t.woke <- struct{}{}:
	default:
	}
	t.show()
	t.publish()
	t.Changed.Emit(struct{}{})
	return id
}

// Cancel drops one of the device's own timers. Home Assistant's are left alone: they are canceled
// where they were set, and it would tell us about that itself.
func (t *Timers) Cancel(id string) bool { return t.cancel(id, true) }

// cancel drops one of the device's own timers; tell says whether an add-on that owns it is told.
func (t *Timers) cancel(id string, tell bool) bool {
	if !strings.HasPrefix(id, localPrefix) {
		return false
	}
	t.mu.Lock()
	c, had := t.held[id]
	delete(t.held, id)
	haID := ""
	if had {
		haID = c.ha
		t.endedHere(haID, time.Now())
	}
	saved := t.saved(time.Now())
	t.mu.Unlock()
	if !had {
		return false
	}
	if tell && c.owner != "" {
		t.Owned.Emit(OwnedEvent{Owner: c.owner, ID: id, Name: c.ownName, State: "canceled"})
	}
	if c.owner == "" {
		saveLocal(saved)
	}
	t.listDrop(haID)
	t.show()
	t.publish()
	t.Changed.Emit(struct{}{})
	return true
}

// ripe finishes any timer that has run out: the device's own, which nothing else will end, and one from
// Home Assistant whose finishing event never arrived.
//
// Home Assistant sends an event for its own, and while it does, that event is what ends them. It cannot
// arrive while the device is restarting, updating or offline — and a timer left at zero stays there, the
// screen showing 00:00 until something ends it, which nothing would. So one that has been at zero for
// longer than the link it was set over could take is ended here, the way one that went by while the device
// was off is: rung if it has only just gone, and recorded as missed otherwise.
func (t *Timers) ripe(now time.Time) {
	t.mu.Lock()
	var done []string
	for id, c := range t.held {
		if !c.active || c.remaining(now) > 0 {
			continue
		}
		if c.local || now.Sub(c.due()) > lostAfter {
			done = append(done, id)
		}
	}
	t.mu.Unlock()
	t.end(done, now)
}

// end takes timers off the held list and says what became of each.
//
// It is the one place that decides, so that a timer ended by the clock running out and one ended because
// Home Assistant stopped listening cannot be told different stories. A timer of the device's own that has
// run out rings. One of Home Assistant's rings if it has only just gone — the event for it is late or was
// never coming — and is recorded as missed if it went by while nothing was listening. One that is still
// counting, or paused, is dropped quietly: Home Assistant keeps its own timer and will end it itself, and a
// ring here would be one nobody asked for.
//
// Only a timer rung or recorded as missed here is remembered as ended, so that its late event is not a
// second ring. One dropped quietly is still Home Assistant's to finish, and its event is the only ring it gets.
func (t *Timers) end(ids []string, now time.Time) {
	for _, id := range ids {
		t.mu.Lock()
		c := t.held[id]
		if c == nil {
			// Ended already, between being picked out and now.
			t.mu.Unlock()
			continue
		}
		name, due, local, silent, owner, ownName := c.name, c.due(), c.local, c.silent, c.owner, c.ownName
		dropped := !local && (!c.active || now.Before(due))
		delete(t.held, id)
		t.pruneEnded(now)
		if !local && !dropped {
			t.endedHere(id, now)
		}
		// Its stand-in in Home Assistant's list finishes too, and its event must not ring it again.
		t.endedHere(c.ha, now)
		saved := t.saved(now)
		t.mu.Unlock()

		switch {
		case silent:
			slog.Info("a silent timer ran out", "label", activity.Said(name))
		case local && owner != "" && quiet():
			// An add-on's timer in quiet hours makes no sound: nobody asked for it at this hour the way
			// they set an alarm, and an add-on is not let make noise then by any other way. It is told.
			slog.Debug("an add-on's timer ran out in quiet hours, silently", "owner", owner)
			t.Owned.Emit(OwnedEvent{Owner: owner, ID: id, Name: ownName, State: "ringing", Quiet: true})
		case local && owner != "":
			slog.Debug("an add-on's timer finished", "owner", owner)
			e := OwnedEvent{Owner: owner, ID: id, Name: ownName, State: "ringing"}
			t.mu.Lock()
			t.ringingOwned = append(t.ringingOwned, e)
			t.mu.Unlock()
			t.Owned.Emit(e)
			t.startRinging(cmp.Or(name, "Timer"))
		case local:
			saveLocal(saved)
			slog.Info("timer finished here", "label", activity.Said(name))
			t.startRinging(cmp.Or(name, "Timer"))
		case dropped:
			slog.Info("a timer dropped as Home Assistant stopped listening", "label", activity.Said(name))
		case now.Sub(due) <= resumeWithin:
			slog.Info("a timer finished and the event for it never came", "label", activity.Said(name))
			t.startRinging(cmp.Or(name, "Timer"))
		default:
			slog.Info("a timer finished while this device was not listening", "label", activity.Said(name))
			ring.Missed("timer", name, due)
		}
		t.publish()
		t.Changed.Emit(struct{}{})
	}
}

// Event is a timer event from Home Assistant.
func (t *Timers) Event(e esphome.TimerEvent) {
	slog.Info("timer",
		"event", e.Type, "id", e.TimerID, "label", activity.Said(e.Name), "left", e.SecondsLeft, "total", e.TotalSeconds, "active", e.IsActive)

	if t.listEvent(e) {
		t.show()
		t.publish()
		t.Changed.Emit(struct{}{})
		return
	}

	switch e.Type {
	case api.VoiceAssistantTimerEvent_VOICE_ASSISTANT_TIMER_STARTED,
		api.VoiceAssistantTimerEvent_VOICE_ASSISTANT_TIMER_UPDATED:
		t.set(e)
	case api.VoiceAssistantTimerEvent_VOICE_ASSISTANT_TIMER_CANCELLED:
		t.forget(e.TimerID)
	case api.VoiceAssistantTimerEvent_VOICE_ASSISTANT_TIMER_FINISHED:
		t.finished(e)
	}
	t.show()
	t.publish()
	t.Changed.Emit(struct{}{})
}

// publish names what is counting down, soonest first, and which timer is next. It follows the table
// rather than the clock, so it does not send Home Assistant anything four times a second.
func (t *Timers) publish() {
	now := time.Now()
	t.names.Set(t.describe(now))
	t.publishNext(now)
}

// describe is what Home Assistant is told is counting down: each timer by name and what is left of it,
// soonest first. A name on its own does not say whether it is the timer somebody is waiting on, and a
// timer Home Assistant has forgotten — a restart takes its own, and it never re-sends them — can still be
// watched from there by its remaining time.
//
// A paused timer, of the device's own or one Assist paused, has no time it ends at, so it is said with
// what it has left, after the running ones, and without a comma, which is what separates the timers.
//
// The timers are copied under the lock: a pause or a change from Home Assistant writes to them under it
// while this runs.
//
// It takes the moment rather than reading the clock, so what it says can be tested without waiting.
func (t *Timers) describe(now time.Time) string {
	t.mu.Lock()
	running := make([]timer, 0, len(t.held))
	var paused []timer
	for _, c := range t.held {
		if c.active {
			running = append(running, *c)
		} else {
			paused = append(paused, *c)
		}
	}
	t.mu.Unlock()

	soonest := func(a, b timer) int { return cmp.Compare(a.remaining(now), b.remaining(now)) }
	slices.SortFunc(running, soonest)
	slices.SortFunc(paused, soonest)

	said := make([]string, 0, len(running)+len(paused))
	for _, c := range running {
		said = append(said, cmp.Or(c.name, "Timer")+" at "+clockText(c.due()))
	}
	for _, c := range paused {
		said = append(said, cmp.Or(c.name, "Timer")+" paused ("+LeftText(c.left)+" left)")
	}
	return strings.Join(said, ", ")
}

// quiet is whether it is quiet hours; a variable for the tests.
var quiet = config.Quiet

// clockText is a time of day as this device writes one, following the screen's twelve or twenty-four hour
// setting, so that a timer read in Home Assistant is written the way the panel would write it.
func clockText(t time.Time) string {
	if config.Get().Screen.Clock24 {
		return t.Format("15:04")
	}
	return t.Format("3:04 PM")
}

// Forget drops every timer, for a Home Assistant that has stopped listening: it holds them in memory
// and comes back without them, so a countdown that outlived the connection is counting down to
// nothing. Whatever is already ringing carries on, since that no longer depends on Home Assistant.
func (t *Timers) Forget() {
	t.mu.Lock()
	var gone []string
	for id, c := range t.held {
		if !c.local {
			gone = append(gone, id)
		}
	}
	t.mu.Unlock()
	t.end(gone, time.Now())
}

// ForgetAfter drops Home Assistant's timers once the grace has passed, unless Keep comes first: a
// link that is only reconnecting is back in a moment, and the countdown it still holds must not go
// with it. One that stays away leaves timers this device can no longer follow, which are dropped
// when the grace runs out.
func (t *Timers) ForgetAfter(grace time.Duration) {
	t.mu.Lock()
	if t.forgetWait != nil {
		close(t.forgetWait)
	}
	wait := make(chan struct{})
	t.forgetWait = wait
	t.mu.Unlock()

	safe.Go("timers waiting for home assistant", func() {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-timer.C:
			t.mu.Lock()
			still := t.forgetWait == wait
			if still {
				t.forgetWait = nil
			}
			t.mu.Unlock()
			if still {
				t.Forget()
			}
		case <-wait:
		}
	})
}

// Keep calls off a pending ForgetAfter: Home Assistant is listening again, so its timers are still
// its own.
func (t *Timers) Keep() {
	t.mu.Lock()
	if t.forgetWait != nil {
		close(t.forgetWait)
		t.forgetWait = nil
	}
	t.mu.Unlock()

	// Home Assistant's timer list is brought in line with the device's own timers once it is listening:
	// a moment later, since it subscribes to the voice satellite before it is done setting up the rest.
	// Until then what it says of their stand-ins is what it had before it went (listEvent).
	t.mu.Lock()
	t.listQuiet = time.Now().Add(listSyncDelay)
	t.listState = listUnknown
	t.listConn++
	t.mu.Unlock()
	time.AfterFunc(listSyncDelay, t.listSync)
}

// Ringing reports whether a finished timer is sounding, which is one of the things that makes the
// device audible.
func (t *Timers) Ringing() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stop != nil
}

// Stop silences a ringing timer and reports whether there was one. The timer itself is Home
// Assistant's, and it has already dropped it.
func (t *Timers) Stop() bool {
	t.mu.Lock()
	stop := t.stop
	t.mu.Unlock()

	if stop == nil {
		return false
	}
	stop()
	return true
}

func (t *Timers) set(e esphome.TimerEvent) {
	t.mu.Lock()
	t.held[e.TimerID] = &timer{
		name:   e.Name,
		total:  time.Duration(e.TotalSeconds) * time.Second,
		left:   time.Duration(e.SecondsLeft) * time.Second,
		at:     time.Now(),
		active: e.IsActive,
	}
	t.mu.Unlock()

	select {
	case t.woke <- struct{}{}:
	default:
	}
}

func (t *Timers) forget(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.held, id)
}

// finished starts the ringing, or joins a timer that is already ringing: one alarm covers however
// many of them went off.
func (t *Timers) finished(e esphome.TimerEvent) {
	t.mu.Lock()
	delete(t.held, e.TimerID)
	t.pruneEnded(time.Now())
	_, ended := t.ended[e.TimerID]
	delete(t.ended, e.TimerID)
	t.mu.Unlock()

	if ended {
		// Ended here already, when this event was too late to matter: a second ring for one timer is
		// worse than none.
		return
	}
	t.startRinging(cmp.Or(e.Name, "Timer"))
}

// pruneEnded lets go of timers ended here longer ago than a late event for them could still be coming. It
// runs wherever ended is written or read, so an entry does not wait on the next timer to end. Call it with
// the lock held.
func (t *Timers) pruneEnded(now time.Time) {
	for id, at := range t.ended {
		if now.Sub(at) > resumeWithin {
			delete(t.ended, id)
		}
	}
}

// startRinging rings for a timer that has run out, or joins the ringing already going: one alarm
// covers however many of them went off, whoever set them.
func (t *Timers) startRinging(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.stop != nil {
		// One ring covers them all, but a timer finishing into a ring somebody silenced is a new
		// reason to make a noise, and it is owed one.
		ring.Again()
		return
	}
	t.rang, t.rangAt = name, time.Now()
	t.stop = ring.Start("timer", name, speaker.TimerSound(), t.rungOut)
}

// rungOut is the bell telling the timers their ring is over, however that came about.
func (t *Timers) rungOut() {
	t.mu.Lock()
	t.stop, t.rang, t.rangAt = nil, "", time.Time{}
	owned := t.ringingOwned
	t.ringingOwned = nil
	t.mu.Unlock()
	for _, e := range owned {
		e.State = "stopped"
		t.Owned.Emit(e)
	}
	t.show()
	t.Changed.Emit(struct{}{})
}

// show draws the soonest timer, or clears the ring when there is none. It sends nothing when the
// frame has not moved, so the driver is not woken four times a second for a timer with an hour to go.
func (t *Timers) show() {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := time.Now()
	var next []led.Color
	if soon := t.soonest(now); soon != nil {
		next = t.look.frame(soon.remaining(now), soon.total, cmp.Or(soon.color, t.look.countdown.color()))
	}
	if slices.Equal(t.shown, next) {
		return
	}
	t.shown = next

	if next == nil {
		t.countdown.Clear()
		return
	}
	t.countdown.Paint(next)
}

// soonest is the running timer with the least left. A paused one is shown as nothing rather than as a
// ring that has stopped moving, because a paused timer is not counting and the light underneath says
// more.
func (t *Timers) soonest(now time.Time) *timer {
	var soon *timer
	for _, c := range t.held {
		if !c.active {
			continue
		}
		if soon == nil || c.remaining(now) < soon.remaining(now) {
			soon = c
		}
	}
	return soon
}

// frame is how much is left, drawn as a fraction of the ring: whole segments for the part still to
// run and the leading one dimmed by the fraction it holds, the same shape Voice PE draws.
func frame(left, total time.Duration, c led.Color) []led.Color {
	lit := float64(led.Segments) * left.Seconds() / math.Max(total.Seconds(), 1)

	out := make([]led.Color, led.Segments)
	for i := range out {
		switch part := lit - float64(i); {
		case part >= 1:
			out[i] = c
		case part > 0:
			out[i] = dim(c, part)
		}
	}
	return out
}

func dim(c led.Color, by float64) led.Color {
	scale := func(v byte) byte { return byte(math.Round(float64(v) * by)) }
	return led.Color{R: scale(c.R), G: scale(c.G), B: scale(c.B)}
}

// endedHere remembers that a timer, or a stand-in, was ended here, so that a late event for it does not
// ring it again. Nothing for an empty id. Call it with the lock held.
func (t *Timers) endedHere(id string, now time.Time) {
	if id == "" {
		return
	}
	if t.ended == nil {
		t.ended = map[string]time.Time{}
	}
	t.ended[id] = now
}
