// Package mute is the microphone mute: the switch in Home Assistant, the button on top of the
// device, and what the ring shows while the microphones are cut.
//
// The button's cut is in hardware. Home Assistant's is too on some devices, and on the others everything
// that listens is handed silence (hardware/privacy). Home Assistant asks for a state, the button asks for
// the other one, and start-up asks for whatever was stored — they move the line differently and then want
// exactly the same things to follow, so they share settled.
package mute

import (
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/camera"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

func init() {
	component.Register(component.Device, Get(), component.Order(30))
}

// The two levels the mute LED has. Neither way of reaching it offers anything between them.
const (
	dim    = "Dim"
	bright = "Bright"
)

// mutedColor is what an inheriting animation runs in while the microphones are cut. Red, like the
// button's own LED and like a failure: the device cannot hear, which is closer to being broken than
// to being a color someone chose.
var mutedColor = led.Color{R: 0xC0, G: 0x00, B: 0x00}

type Mute struct {
	sw         *esphome.Switch
	brightness *esphome.Select
	line       privacy.Mute
	led        privacy.LED

	// ring is the animation to show while the microphones are cut, and claim is where it goes. The
	// select lives here rather than with the other settings because choosing one has to take effect
	// immediately: being muted has no next occurrence to wait for, it is already happening.
	ring  *esphome.Select
	claim *led.Claim

	// Changed fires when the microphones are actually cut or brought back, with the new state. It is
	// what lets the detector stop running models over silence.
	Changed hook.Hook[bool]

	// LiftedByButton fires when the mute button, letting the latch go, took a mute set from Home
	// Assistant or the screen with it, so the screen can say why the microphones are live.
	LiftedByButton hook.Hook[struct{}]

	// mu takes whatever publishes the line one at a time: Home Assistant, the screen, the button, a
	// press that went to a ring, and the watch after a hold. Each reads the switch as the state it
	// starts from, so none may publish a move that another is in the middle of.
	mu sync.Mutex

	// moves is whether the line reports each move of the latch (moved). A press is then published as it
	// moves the latch, not when the button comes up. movedAt is when the move of the press that is not dealt
	// with yet was heard (moved), and zero once its tap or hold has been (dealtWith); before is whether the
	// microphones were muted until then. early is when a press was dealt with before its move was heard, and
	// zero once it is.
	moves   bool
	movedAt time.Time
	before  bool
	early   time.Time

	// latched is the button's latch as last saved, where the line tells it apart (buttonLatch). standIn is
	// whether the software mute stands in for a latch that would not set (Toggle, restoreButtonMute): the mute
	// is still saved as the button's, so that the next start tries the latch again.
	latched bool
	standIn bool

	// button is whether the mute button is down, and when it last went down (buttons.Pressed). Tests
	// stand in for it.
	button func() (down bool, went time.Time)

	// announce is what follows once the switch says what the line reads: announced, unless a test
	// stands in for it.
	announce func(muted, asked bool)

	// store is where save writes, unless a test stands in for it: the setting.
	store func(saved bool)

	// storeButton is where save writes who muted, unless a test stands in for it: the setting.
	storeButton func(byButton bool)
}

var (
	once   sync.Once
	shared *Mute
)

func Get() *Mute {
	once.Do(func() { shared = build() })
	return shared
}

func build() *Mute {
	m := &Mute{
		sw: &esphome.Switch{
			Base: esphome.Base{
				ObjectID: "mic_mute",
				DeviceID: component.DeviceMicrophone,
				Name:     "Microphone mute",
				Icon:     "mdi:microphone-off",
			},
		},
		claim: led.Get().Claim(led.PriorityMute),
		ring: &esphome.Select{
			Base: esphome.Base{
				ObjectID: "ring_muted",
				DeviceID: component.DeviceRing,
				Name:     "Ring while muted",
				Icon:     "mdi:microphone-off",
				Category: esphome.CategoryConfig,
			},
		},
	}
	m.sw.OnCommand = m.Set
	component.BindEffect(m.ring, led.EffectNames(), m.show, config.Set().Ring().Muted)

	// The entities exist whether or not the pins do. A device that hides controls when its hardware
	// fails is a device nobody can tell has failed, and the log says which of the two went missing. A
	// device whose mute light never had a brightness to set is another matter: Entities leaves it out.
	m.brightness = &esphome.Select{
		Base: esphome.Base{
			ObjectID: "mute_led_brightness",
			DeviceID: component.DeviceMicrophone,
			Name:     "Mute LED brightness",
			Icon:     "mdi:brightness-6",
			Category: esphome.CategoryConfig,
		},
		Options: []string{dim, bright},
	}
	m.brightness.OnCommand = m.setBrightness

	var err error
	if m.line, err = privacy.Microphone(); err != nil {
		slog.Error("mute unavailable", "err", err)
	}
	if m.led, err = privacy.Light(); err != nil {
		slog.Error("mute LED unavailable", "err", err)
	}

	if line, ok := m.line.(interface{ OnMove(func()) bool }); ok {
		m.moves = line.OnMove(m.moved)
	}
	buttons.Get().Events.Listen(m.pressed) // after moves is set, which a press reads
	if line, ok := m.line.(interface{ Observe(func()) func() }); ok {
		line.Observe(m.external)
	}
	return m
}

// external follows a panel's physically silent microphone without saving that hardware position as
// a software mute. The next boot must follow the slider's actual state, not replay yesterday's cut.
//
// It also follows a latch that moved without a press (the 2nd gen Show 5, and the 2nd gen Show 8 on
// TECHO5's mainline kernel, where something drove the latch's enable line). A move made by the button is left to the press: the
// latch moves as the button goes down, and the tap that follows publishes it, chime and all, from the
// state before the press, which publishing here first would take from it.
func (m *Mute) external() {
	if down, _ := m.pressedState(); down {
		return
	}
	m.mu.Lock()
	before := m.sw.Get()
	m.settled(false)
	after := m.sw.Get()
	m.mu.Unlock()
	if before != after {
		slog.Info("microphone mute followed the hardware", "muted", after)
		m.Changed.Emit(after)
	}
}

// moved is the latch having moved. While something rings, the move is left to the tap that follows, which
// puts the latch back (keep).
func (m *Mute) moved() {
	m.mu.Lock()
	defer m.mu.Unlock()
	early := m.early
	m.early = time.Time{}
	is, err := m.line.Get()
	if err != nil {
		slog.Error("reading mute state failed", "err", err)
		return
	}
	// The latch going on over a software mute is a press too, though the line read muted already.
	latched, ok := m.latchedNow()
	over := ok && latched && !m.latched
	if is == m.sw.Get() && !over {
		return
	}
	// With the button up, this is the press just dealt with, or one that has not been heard yet.
	if down, _ := m.pressedState(); down || time.Since(early) > buttons.LongPress {
		m.movedAt, m.before = time.Now(), m.sw.Get()
	}
	if ring.IsSounding() || ring.Offered() {
		return
	}
	if !m.publishMove() && over {
		m.publish(true, true) // heard, and saved as the button's too
	}
}

// dealtWith is a press having had its answer: a tap, or a hold that went to something else. Held with mu.
func (m *Mute) dealtWith() {
	m.early = time.Time{}
	if m.movedAt.IsZero() {
		m.early = time.Now()
	}
	m.movedAt = time.Time{}
}

// publishMove publishes the line if it differs from the switch, and reports whether it did. Held with mu.
func (m *Mute) publishMove() bool {
	is, err := m.line.Get()
	if err != nil {
		slog.Error("reading mute state failed", "err", err)
		return false
	}
	if is == m.sw.Get() {
		return false
	}
	m.settled(true)
	return true
}

// CutHere is whether a mute is one the device made: on a panel, the software cut, rather than Android's
// capture found silent (external), which shows as muted but cuts nothing of the device's own. Everywhere
// else every mute is.
func (m *Mute) CutHere() bool {
	if line, ok := m.line.(interface{ Persisted() bool }); ok {
		return line.Persisted()
	}
	return true
}

func (m *Mute) Name() string { return "microphone mute" }

func (m *Mute) Entities() []esphome.Entity {
	out := []esphome.Entity{m.sw}
	if led.HasRing {
		out = append(out, m.ring)
	}
	if privacy.LightHasLevels() {
		out = append(out, m.brightness)
	}
	return out
}

// UnlitMute is whether a mute is on that no mute light shows: the software mute beside the button's
// latch on the Show 5, the 1st gen Show 8 and the 2nd gen Show 8 on TECHO5's mainline kernel, whose red
// light is wired to the latch alone. The screen always says such a mute, whatever Show Microphone off is
// set to.
func (m *Mute) UnlitMute() bool {
	if line, ok := m.line.(interface{ SoftwareMuted() bool }); ok {
		return line.SoftwareMuted()
	}
	return false
}

// Muted reports whether the line is cut, which is what a turn has to check before opening the
// microphones.
func (m *Mute) Muted() (bool, error) {
	if m.line == nil {
		return false, nil
	}
	return m.line.Get()
}

// Restore cuts the microphones if they were cut when the device was last on. The line does not
// survive a reboot, so what was stored is applied rather than read — and it is the line that
// decides, so a device whose mute cannot be reached comes up live and says so rather than claiming
// to be muted.
func (m *Mute) Restore(c config.Config) {
	if m.line == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	was, err := m.line.Get()
	if err != nil {
		slog.Error("reading mute state failed", "err", err)
		// A mute made with the button still comes back, in hardware or in software.
		if m.restoreButtonMute(c.Microphone.MutedByButton) {
			m.sw.Set(true)
		}
		return
	}

	// What to show while cut, before cutting, so the ring is right the first time settled looks.
	component.RestoreEffect(m.ring, c.Ring.Muted, nil, config.Set().Ring().Muted)

	want := m.restoreLine(was, c.Microphone)
	m.settled(false)
	slog.Info("restored", "what", "microphone mute", "muted", m.sw.Get(), "asked", want)

	if privacy.LightHasLevels() {
		m.applyBrightness(c.Microphone.LEDBright)
		slog.Info("restored", "what", m.brightness.ObjectID, "using", label(c.Microphone.LEDBright))
	}
}

// restoreLine puts the saved mute back on a line that reads was, and reports whether there was one.
func (m *Mute) restoreLine(was bool, saved config.Microphone) (want bool) {
	// A latch that is on without having been saved: from a version that didn't save it, or set while the
	// daemon was down.
	latched, ok := m.latchedNow()
	unsaved := ok && latched && !saved.MutedByButton
	want = saved.Muted || saved.MutedByButton || unsaved
	// A mute to restore is put on even where the line already reads muted: with a software mute beside a
	// button's latch that can be the latch alone, and the software mute that was saved has to be under it
	// for when the button lets the latch go. Everywhere else muting a muted line changes nothing.
	//
	// A line that saves its software mute apart from the latch isn't given one for a mute that was the
	// button's alone: restoreButtonMute puts that back.
	_, apart := m.line.(interface{ Saved() bool })
	if (want != was || want) && (!apart || want == saved.Muted) {
		if err := m.line.Set(want); err != nil {
			slog.Error("setting mute failed", "muted", want, "err", err)
		}
	}
	m.latched = saved.MutedByButton
	m.restoreButtonMute(saved.MutedByButton)
	if latched, ok := m.latchedNow(); ok {
		m.latched = latched // still off where software can't set it
	}
	if unsaved {
		m.save(true)
	}
	return want
}

// Set is the switch in Home Assistant.
func (m *Mute) Set(muted bool) {
	if m.line == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.set(muted)
}

func (m *Mute) set(muted bool) {
	if err := m.line.Set(muted); err != nil {
		slog.Error("setting mute failed", "muted", muted, "err", err)
		// A button's latch refuses an unmute from Home Assistant or the screen: the button alone lets it
		// go. The switch is published back as the line reads at once, quietly, rather than left to
		// Home Assistant to take back its own flip of the switch.
		if errors.Is(err, privacy.ErrButtonOnly) {
			m.settled(false)
		}
		return
	}
	m.settled(true)
}

// Flip is the microphone switch on the screen. It asks for the other state, as Home Assistant does,
// rather than standing in for the button: a press is news where the hardware has already moved, and
// from the screen nothing has, so on a Show the switch did nothing to the line and only played the
// sound again. Unmuting over a button's latch fails the way it does from Home Assistant.
func (m *Mute) Flip() {
	if m.line == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	is, err := m.line.Get()
	if err != nil {
		slog.Error("reading mute state failed", "err", err)
		return
	}
	m.set(!is)
}

// Toggle is the button on top of the device. Where the hardware has already acted on the press, the
// press is only news: what follows is the same either way. Whether it has can depend on which way
// the press goes, and the switch still holds the state from before it.
func (m *Mute) Toggle() {
	if m.line == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dealtWith()
	if m.moves {
		m.publishMove()
		return
	}
	was := m.sw.Get()
	if m.mustMove(was) {
		if _, err := m.line.Toggle(); err != nil {
			slog.Error("toggling mute failed", "err", err)
			return
		}
		if was {
			m.followPress()
		} else if _, ok := m.line.(buttonLatch); ok && m.UnlitMute() {
			m.standIn = true // the latch did not set, and the line cut the microphones in software
		}
	} else if p, ok := m.line.(interface{ Pressed(was bool) }); ok && m.line.HardwareActs(was) {
		// The hardware moved its own part of the line; a line with a software part beside it lets
		// that go too, or a mute left on it holds the microphones whatever the button does.
		p.Pressed(was)
	}
	m.settled(true)
}

// followPress watches the line after a press that the hardware had not acted on when it was heard, where the
// latch can be read: Amazon's gating driver sets the latch a moment after a press of half a second or more.
func (m *Mute) followPress() {
	if _, ok := m.line.(buttonLatch); ok {
		safe.Go("mute after a press", m.followHold)
	}
}

// mustMove reports whether a press has to move the line itself, given the switch from before it. Not
// where the hardware acts on the press, and not where the line has already left that state: Amazon's
// gating driver sets the latch itself on a press of half a second or more, which is still a tap
// here, and toggling after it asked for an unmute the latch refuses - the press was dropped and the
// switch left saying live over a set latch, so the next tap set it again instead of letting it go
// (#153). A line that cannot be read is left to Toggle, which says so.
func (m *Mute) mustMove(was bool) bool {
	if m.line.HardwareActs(was) {
		return false
	}
	is, err := m.line.Get()
	return err != nil || is == was
}

// snoozeFirst, where a board sets it (iris.go), has the first press at a ring snooze it, rather than quiet
// it and offer the snooze to a second.
var snoozeFirst bool

// pressed is the mute button. A hold only sounds: nothing is bound to it, and the tone says the
// press was heard. Where the latch's own move was published, that sounded already.
func (m *Mute) pressed(e buttons.Event) {
	if e.Name != buttons.Mute {
		return
	}
	switch e.Kind {
	case buttons.Tap:
		// A ring takes the press, and the microphone is left where it was (keep, which undoes it
		// where the hardware has already moved). Cutting the microphone is the last thing somebody
		// wants at a ringing alarm, since it would take the stop word with it — and on a device with
		// no action button this is one of the three that can stop a ring.
		if ring.Offered() || snoozeFirst && ring.IsSounding() {
			ring.Accept()
			m.keep()
			return
		}
		if ring.Silence() {
			m.keep()
			return
		}
		m.Toggle()
	case buttons.Hold:
		if !m.moves {
			speaker.Sound().Chime(speaker.ButtonSound())
		}
		// A hold is what tells the kernel's camera driver the privacy latch is off, on the Show 8
		// and the 1st gen Show 5 with an older boot image; a camera held off since a tap to unmute
		// can be tried again. On a newer one the hold mutes instead (camera.ErrNeedsReboot).
		camera.Get().Unwedge()
		safe.Go("mute after a hold", m.followHold)
	}
}

// After a hold the switch can be behind the line. Amazon's gating driver (the 1st gen Show 5, the
// Show 8) takes a press of half a second or more as its own mute toggle and sets the latch when the
// button is let go, and any press releases it; where the hardware acts on the press itself (the 2nd
// gen, the Dot) a press held long enough to be a hold moves it all the same. Nothing here acts on a
// hold, so the line is watched instead. Left behind, the switch said live over a latch that was set,
// and the next tap - taken for a press with the microphones live - set the latch again instead of
// letting it go: the button seemed unable to unmute (#153).
var (
	// followFor is how long after a hold the line is watched. The driver moves it when the button
	// is let go, which can be any time after the hold is reported, and a release can be followed
	// by the driver's own set.
	followFor = 15 * time.Second

	// followPoll is how often it looks.
	followPoll = 100 * time.Millisecond
)

// following keeps it to one watch, and followUntil is when that watch ends: a hold during it moves
// the end on rather than starting a second one. The end is kept as a span from followEpoch, which
// carries the monotonic clock, not as a wall-clock time: the clock set by NTP after boot, a step of
// seconds, ended the watch early and left the switch saying live over a set latch (#153).
var (
	following   atomic.Bool
	followUntil atomic.Int64 // nanoseconds after followEpoch
	followEpoch = time.Now()
)

// followHold publishes whatever the line does during and after a hold.
func (m *Mute) followHold() {
	if m.line == nil {
		return
	}
	followUntil.Store(int64(time.Since(followEpoch) + followFor))
	for following.CompareAndSwap(false, true) {
		m.follow(followEnd, followPoll)
		following.Store(false)
		// A hold that came in as the watch was ending moved the end on, and found it still running.
		if !time.Now().Before(followEnd()) {
			return
		}
	}
}

// followEnd is when the watch ends, on the monotonic clock.
func followEnd() time.Time { return followEpoch.Add(time.Duration(followUntil.Load())) }

// follow publishes the line whenever it differs from the switch, looking every poll until until has
// passed.
//
// A difference is taken only once two looks in a row have read it, the second with the button up,
// and the button not pressed since the first was taken. The hardware moves the line for a tap as the button goes down, and the tap
// arrives when it comes up; published in between, the switch already said where the press went, and
// the tap - taken for a press from there - set the latch straight back on a Show (#153 again) or
// played its sound a second time elsewhere. The button reads as down until its tap has been dealt
// with, and the second look covers a press the hardware acted on just before it was heard.
func (m *Mute) follow(until func() time.Time, poll time.Duration) {
	var prev look
	for {
		prev = m.look(prev)
		if !time.Now().Before(until()) {
			return
		}
		time.Sleep(poll)
	}
}

// look is one read of the line during a watch.
type look struct {
	at    time.Time
	muted bool
	ok    bool
}

// look reads the line once, and publishes it if prev read the same and nothing has pressed the
// button since; see follow.
func (m *Mute) look(prev look) look {
	m.mu.Lock()
	defer m.mu.Unlock()
	at := time.Now()
	is, err := m.line.Get()
	if err != nil {
		return look{}
	}
	down, went := m.pressedState()
	if prev.ok && prev.muted == is && !down && went.Before(prev.at) {
		if is != m.sw.Get() {
			m.settled(true)
		} else if latched, ok := m.latchedNow(); ok && latched != m.latched {
			m.save(is) // a hold at a ring moved the latch over a software mute
		}
	}
	return look{at: at, muted: is, ok: true}
}

// pressedState is whether the mute button is down, and when it last went down.
func (m *Mute) pressedState() (bool, time.Time) {
	if m.button != nil {
		return m.button()
	}
	return buttons.Get().Pressed(buttons.Mute)
}

// keep leaves the microphones where they were after a press that went to a ring. Where the hardware
// acts on the button itself - the Dot's keypad driver, the 2nd gen Show 5's - it has already moved
// the mute by the time the press arrives, and nothing here followed: a Dot muted before an alarm was
// live after the press that stopped it, with its wake words still stopped and the stored state
// still muted, so it answered nothing and came back muted after a restart (techo5-dot#4). The same
// press on a live Dot cut its microphones behind Home Assistant's back.
//
// So the line is put back. If it will not go back, what the hardware did is taken as the press it
// was, and published like any other, so that the device at least says what it is doing.
func (m *Mute) keep() {
	if m.line == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keepAs(m.beforePress(), "a press that went to a ring")
}

// KeepThroughHold leaves the microphones as they are through a hold of the mute button that went to
// something else (Improv on the Dot, feature/improv): the Dot's hardware moves the latch on a hold
// all the same. Called on the long hold; the latch is put back to where it was before the press once the
// button is up.
func (m *Mute) KeepThroughHold(what string) {
	if m.line == nil {
		return
	}
	m.mu.Lock()
	was := m.beforePress()
	m.mu.Unlock()
	safe.Go("mute kept through a hold", func() {
		for deadline := time.Now().Add(keepHoldFor); time.Now().Before(deadline); time.Sleep(followPoll) {
			if down, _ := m.pressedState(); !down {
				break
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.keepAs(was, what)
	})
}

// beforePress is where the microphones were before the button that is down now went down. follow publishes
// nothing with the button down, so the switch still says it, unless the latch's move was heard. Held
// with mu.
func (m *Mute) beforePress() bool {
	_, went := m.pressedState()
	// The latch and the button are reported by two input devices, so either can be heard first.
	if m.moves && !went.IsZero() && m.movedAt.After(went.Add(-buttons.LongPress)) {
		return m.before
	}
	return m.sw.Get()
}

// keepHoldFor is how long KeepThroughHold waits for the button to come up: the PMIC switches the Dot
// off at 20 s of holding.
var keepHoldFor = 25 * time.Second

// keepAs puts the latch back to was if the hardware moved it, and publishes that. Held with mu.
func (m *Mute) keepAs(was bool, what string) {
	m.dealtWith()
	if !m.line.HardwareActs(was) {
		m.followPress()
		return
	}
	m.await(was)
	is, err := m.line.Get()
	if err != nil {
		slog.Error("reading mute state failed", "err", err)
		return
	}
	if is != was {
		put := func() error { return m.line.Set(was) }
		if line, ok := m.line.(interface{ PutBack() error }); ok && was {
			put = line.PutBack
		}
		if err := put(); err != nil {
			slog.Error("putting the mute back failed", "after", what, "muted", was, "err", err)
		}
		// What the press let go of was the button's latch, so that is put back too where software can set it.
		if was {
			m.restoreButtonMute(true)
		}
		if now, err := m.line.Get(); err == nil && now != was {
			m.publishMove()
			return
		}
		// A latch released under the microphones may take the chip down with it; see settled.
		if !was {
			m.rewire()
		}
		// Saved as well: where the mute was put back as another kind than it was (the 2nd gen Show 5 and
		// Show 8, whose button released its latch and whose mute is now the software one), what is kept
		// for the next start has changed, and left unsaved the microphones would come up live after a
		// restart.
		m.save(was)
		slog.Info("microphone mute left as it was", "after", what, "muted", was)
	} else if latched, ok := m.latchedNow(); ok && latched != m.latched {
		// The press moved the latch over a software mute: on, or off with the software mute's lift still to
		// come, and then it is put back.
		if was && !latched {
			m.restoreButtonMute(true)
		}
		m.save(was)
	}
	// The move may have been published before it was put back: by a line that reports it, with a sound, and
	// then the way back has one too, or by the watch after a hold.
	if m.sw.Get() != was {
		m.settled(m.moves)
	}
}

// settled publishes what the line now reads — not what was asked for, so a line that did not move
// says so — and shows it on the ring. asked is false at start-up, where nobody asked.
func (m *Mute) settled(asked bool) {
	if asked {
		m.await(m.sw.Get())
	}

	muted, err := m.line.Get()
	if err != nil {
		slog.Error("reading mute state failed", "err", err)
		return
	}
	m.publish(muted, asked)
}

// publish has the switch say muted, and everything that follows from it.
func (m *Mute) publish(muted, asked bool) {
	if m.announce != nil {
		m.sw.Set(muted)
		m.announce(muted, asked)
		return
	}
	// First of all, so that the sound follows the press at once: the switch is sent to Home Assistant as it
	// is set, which can wait on the network.
	if asked {
		speaker.Sound().Chime(speaker.MuteSound(muted))
	}
	m.sw.Set(muted)
	m.announced(muted, asked)
}

// announced shows what the line reads on the ring and, when somebody asked, tells everything else.
func (m *Mute) announced(muted, asked bool) {
	m.show(component.ChosenEffect(m.ring))

	// A latch that has just been released may have taken the microphone chip down with it, which
	// brings it back muted and its stream dead (hardware/mic.Rewire). Only on a real change: at
	// start-up the capture device has just been opened.
	if asked && !muted {
		m.rewire()
	}

	if !asked {
		return
	}

	m.save(muted)
	slog.Info("microphone mute", "muted", muted)

	m.Changed.Emit(muted)

	if !muted {
		m.liftedNote()
	}
}

// rewire has the capture opened again after a mute that may have taken the microphone chip down. A line that
// can tell (MicsReset) skips it after a software mute, which left the chip alone.
func (m *Mute) rewire() {
	if line, ok := m.line.(interface{ MicsReset() bool }); ok && !line.MicsReset() {
		return
	}
	reopenMics()
}

// reopenMics is mic.Rewire, unless a test stands in for it.
var reopenMics = mic.Rewire

// liftedNote tells the screen (LiftedByButton) that the mute button took a mute set from Home
// Assistant or the screen with it, where it can (the Show 5, the 1st gen Show 8, the 2nd gen Show 8 on
// TECHO5's mainline kernel): pressing the button to let the latch go lifts both, so the microphones are
// live, and whoever muted it from afar would otherwise find it listening with no word of why.
func (m *Mute) liftedNote() {
	line, ok := m.line.(interface{ LiftedByButton() bool })
	if !ok || !line.LiftedByButton() {
		return
	}
	slog.Info("microphone mute: the button lifted the mute set from Home Assistant or the screen")
	m.LiftedByButton.Emit(struct{}{})
}

// save keeps the mute for the next start: what the line reads, or, where only part of it is the
// device's to bring back, that part. A panel keeps its software cut and not the slider found silent;
// the Shows with both mutes keep their software mute and not the button's latch.
func (m *Mute) save(muted bool) {
	saved := muted
	if line, ok := m.line.(interface{ Persisted() bool }); ok {
		saved = line.Persisted()
	}
	if line, ok := m.line.(interface{ Saved() bool }); ok {
		saved = line.Saved()
	}
	byButton, latch := m.latchedNow()
	if _, is := m.line.(buttonLatch); is && !latch && muted && !m.UnlitMute() {
		// The latch could not be read, but the line read muted with no software mute under it: the
		// mute is the latch's.
		byButton, latch = true, true
	}
	if latch {
		m.latched = byButton
	}
	m.standIn = m.standIn && muted && !byButton
	m.persist(saved, byButton || m.standIn, latch || m.standIn)
}

// persist writes the mute, and who made it where the line has a button latch to tell by, in one write.
func (m *Mute) persist(saved, byButton, latch bool) {
	if m.store != nil {
		m.store(saved)
		if latch && m.storeButton != nil {
			m.storeButton(byButton)
		}
		return
	}
	var err error
	if latch {
		err = config.Set().Microphone().MuteState(saved, byButton)
	} else {
		err = config.Set().Microphone().Muted(saved)
	}
	if err != nil {
		slog.Error("saving mute state failed", "err", err)
	}
}

// buttonLatch is a line whose button latch reads apart from the rest of it and that software can set
// again where the board has the line for it (gpio-privacy, amazon-gating, the Echo Dot 4th gen's MUTE_SET); SetLatch's
// first answer says whether it has.
type buttonLatch interface {
	Latched() (bool, error)
	SetLatch() (bool, error)
}

// latchedNow is who muted, for saving beside the mute: whether the button's latch is on now. The
// second answer is false where the line has no latch to read apart, or it cannot be read.
func (m *Mute) latchedNow() (byButton, ok bool) {
	line, is := m.line.(buttonLatch)
	if !is {
		return false, false
	}
	latched, err := line.Latched()
	if err != nil {
		slog.Error("reading the mute latch failed", "err", err)
		return false, false
	}
	return latched, true
}

// restoreButtonMute puts a mute made with the button back in hardware when the latch did not survive
// the device going off (a reboot keeps it, a power cut does not), or a press meant for a ring. Where the
// board cannot set the latch nothing changes here; where setting it fails the microphones are cut in software
// instead, so a Dot muted with the button never comes back live.
//
// It reports whether it cut the microphones in software.
func (m *Mute) restoreButtonMute(byButton bool) (cutInSoftware bool) {
	line, ok := m.line.(buttonLatch)
	if !ok || !byButton {
		return false
	}
	if latched, err := line.Latched(); err == nil && latched {
		return false
	}
	can, err := line.SetLatch()
	switch {
	case !can:
		return false
	case err != nil:
		slog.Error("microphone mute: setting the button's mute again failed; cutting the microphones in software", "err", err)
		if err := m.line.Set(true); err != nil {
			slog.Error("setting mute failed", "muted", true, "err", err)
		}
		// Saved, and still as the button's, so that the next start tries the latch again.
		m.latched, m.standIn = false, true
		m.persist(true, true, true)
		return true
	default:
		slog.Info("microphone mute: the button's mute put back in hardware")
	}
	return false
}

// pollInterval is how often await looks while it waits.
const pollInterval = 25 * time.Millisecond

// await gives the hardware the time it says it needs to leave from, so what gets published is where
// the microphones ended up rather than where they were. It returns as soon as they have moved, and
// gives up quietly: a request that changed nothing is not an error.
func (m *Mute) await(from bool) {
	for waited := time.Duration(0); waited < m.line.Lag(); waited += pollInterval {
		if is, err := m.line.Get(); err != nil || is != from {
			return
		}
		time.Sleep(pollInterval)
	}
}

// show puts an animation on the ring for as long as the microphones are cut, or takes it off. Unlike
// a failure this has no duration of its own, so the claim is held and cleared rather than timed.
//
// It takes the name rather than reading the setting, because it is called both when the mute state
// changes and when the choice does, and on that second path the setting has not been written yet.
func (m *Mute) show(name string) {
	// Without a ring there is nothing to show, and a choice saved before its control was taken away
	// (led.HasRing) would run for nothing for as long as the device is muted.
	if name == "" || !m.sw.Get() || !led.HasRing {
		m.claim.Clear()
		return
	}
	m.claim.Play(name, mutedColor)
}

func (m *Mute) setBrightness(v string) {
	on := v == bright
	m.applyBrightness(on)
	if err := config.Set().Microphone().LEDBright(on); err != nil {
		slog.Error("saving mute LED brightness failed", "err", err)
	}
}

func (m *Mute) applyBrightness(on bool) {
	if m.led == nil {
		return
	}
	if err := m.led.SetBright(on); err != nil {
		slog.Error("setting mute LED brightness failed", "bright", on, "err", err)
		return
	}
	if now, err := m.led.Bright(); err == nil {
		m.brightness.Set(label(now))
	}
}

func label(on bool) string {
	if on {
		return bright
	}
	return dim
}
