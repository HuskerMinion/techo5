package ring

import (
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

const (
	// RingFor is how long a ring sounds if nobody stops it, and RingEvery how often its chime
	// repeats. A sound longer than RingEvery is let finish first (see ringBreath).
	RingFor   = 15 * time.Minute
	RingEvery = 2 * time.Second

	// ringBreath is the quiet after a round too long for RingEvery, before the next.
	ringBreath = 700 * time.Millisecond

	// level is the chime's loudness: louder than the device's feedback tones, since a ring is meant
	// to fetch somebody from another room.
	level = 0.6
)

// Light is what the ring shows while something rings: an effect in a color, or the color alone without one.
type Light struct {
	Color  led.Color
	Effect string
}

// DefaultLight is the light until SetLight sets another, so a ring that starts before the settings are
// restored is seen as well as heard.
var DefaultLight = Light{Color: led.Color{R: 0xFF, G: 0x40}, Effect: led.EffectPulse}

func init() { bell.light = DefaultLight }

// Content is what to give a claim on the ring for this light: nothing for the zero Light.
func (l Light) Content() led.Content {
	switch {
	case l == Light{}:
		return led.Content{}
	case l.Effect == "":
		return led.Content{Frame: led.Solid(l.Color)}
	}
	return led.Content{Effect: l.Effect, Base: l.Color}
}

// The bell's timing and what it does to the rest of the device, as variables so a test can run it
// fast and listen to it without a speaker or a light.
var (
	ringFor   = RingFor
	ringEvery = RingEvery

	// chime plays one round of a ring at step, in volume steps (stepFor).
	chime = func(notes []speaker.Note, gain float64, step int) {
		speaker.Sound().Interject(func(p *speaker.Player) { p.Bell(step, level*gain, notes...) })
	}

	// cutChime drops the round still playing, for a hush (Hush).
	cutChime = func() { speaker.Sound().Interject(func(p *speaker.Player) { p.DropBell() }) }

	light = sync.OnceValue(func() *led.Claim { return led.Get().Claim(led.PriorityAlarm) })

	// shine is the light while anything rings (SetLight), the zero Light when nothing does.
	shine = func(on Light) { light().Show(on.Content()) }

	// attend is the bell taking the room while anything rings: the music is ducked under the chime.
	// Ducked rather than suspended: it is one room of what may be a whole house, and the chime is audible
	// over it.
	attend = func(on bool) {
		step := Level()
		speaker.Sound().Interject(func(p *speaker.Player) { p.Ringing(on, step) })
	}

	// duck is the music ducked under the chime. Apart from attend, since a ring that makes no sound of
	// its own (StartQuiet) takes the room without ducking it: the music is what it wakes somebody with.
	duck = func(on bool) { speaker.Sound().Backgrounds().Duck("ring", on) }
)

// bell is the one thing on the device that rings. An alarm and a timer used to have a loop each,
// with a light each and a duck each, and ducking is a switch rather than a count: whichever of the
// two stopped first brought the music back up under the other one still ringing. One bell has one
// light and one duck, taken when the first ring starts and given back when the last one ends.
var bell struct {
	mu      sync.Mutex
	rings   []*ringer
	running bool
	// ducked is whether the music is ducked, which it is while any ring on the bell chimes.
	ducked bool
	light  Light // what the ring shows while anything rings (SetLight)
	wake   chan struct{}
}

func init() { bell.wake = make(chan struct{}, 1) }

// ringer is one ring on the bell.
type ringer struct {
	what    string
	notes   []speaker.Note
	until   time.Time     // when it rings out
	length  time.Duration // how long it rings, for Again to renew
	stopped bool

	// from and rise are a ring that comes up from quiet (StartRising): it started at from, and is at
	// full once rise has passed. A rise of 0 is full from the first chime.
	from time.Time
	rise time.Duration

	// silenced is a ring a button quieted, waiting on the snooze offer. Per ring rather than for the
	// whole bell, so one that starts during the offer still sounds rather than joining a silence
	// nobody asked of it, and is not ended when the offer runs out.
	silenced bool
	// quiet is a ring with no chime of its own, until sound gives it one (StartQuiet).
	quiet bool
	// step is how loud it rings, in volume steps; 0 is the ring volume set on the device (Level).
	// stepFrom and stepRise are a ring that climbs to step from stepFrom over stepRise (StartAt), in
	// whole steps; a stepRise of 0 is step from the first chime.
	step     int
	stepFrom int
	stepRise time.Duration
	done     func() // its share of Sounding
	ended    func()
}

// Start rings: the chime every RingEvery, the light pulsing and the music ducked under it, until
// the returned stop is called, the ring is silenced and left unanswered, or it has sounded for
// RingFor. what names it in the log, and with label says which one it is to Home Assistant.
//
// ended is called once, whatever ended it, and always from the bell's own goroutine rather than
// from whoever called stop: an engine may hold its own lock while it stops a ring, and its ended
// will want that lock. Until ended is called the ring is still sounding, so an engine that clears
// its ringing state in ended stays consistent with IsSounding.
//
// Start counts as Sounding before it returns, so nothing can see a ring started and not sounding.
func Start(what, label string, notes []speaker.Note, ended func()) (stop func()) {
	return StartRising(what, label, notes, 0, ended)
}

// StartRising is Start for a ring that comes up from quiet to its full level over rise (#284): an
// alarm that wakes somebody gently. Its first chime is riseFloor below full.
func StartRising(what, label string, notes []speaker.Note, rise time.Duration, ended func()) (stop func()) {
	return StartRisingFor(what, label, notes, rise, 0, ended)
}

// StartRisingFor is StartRising for a ring that rings out after length rather than RingFor (an alarm,
// whose length is set on the device, #977); a length of 0 or less is RingFor.
func StartRisingFor(what, label string, notes []speaker.Note, rise, length time.Duration, ended func()) (stop func()) {
	r := start(what, label, notes, rise, false, loudness{length: length}, ended)
	return r.stop
}

// StartAt is Start for a ring at a loudness of its own, step in volume steps (1 to VolumeSteps), rather
// than the ring volume set on the device: a critical notification from Home Assistant that asked for
// one. A step of 0 or less is the device's ring volume, as Start. With a rise, it starts at step from
// (at least one step) and climbs to step evenly over rise; one that would start at step or above it
// rings at step from the first chime.
func StartAt(what, label string, notes []speaker.Note, step, from int, rise time.Duration, ended func()) (stop func()) {
	sl := loudness{step: min(max(step, 0), config.VolumeSteps)}
	if rise > 0 {
		sl.from, sl.rise = min(max(from, 1), config.VolumeSteps), rise
	}
	return start(what, label, notes, 0, false, sl, ended).stop
}

// stepFor is how loud r rings at now: its own step, or the ring volume set on the device, or on its way
// there from stepFrom.
func (r *ringer) stepFor(now time.Time) int {
	to := r.step
	if to <= 0 {
		to = Level()
	}
	if r.stepRise <= 0 || r.stepFrom >= to {
		return to
	}
	f := float64(now.Sub(r.from)) / float64(r.stepRise)
	if f >= 1 {
		return to
	}
	return r.stepFrom + int(math.Round(float64(to-r.stepFrom)*max(f, 0)))
}

// StartQuiet is Start for a ring that makes no sound of its own: an alarm that wakes somebody with
// music (#651), which is all the sound there is. It is a ring in every other way - it sounds, it is
// stopped, silenced, snoozed and rung out as any other - and the music is not ducked under it. sound
// gives it the chime notes after all, rising from now over rise, for music that did not start.
func StartQuiet(what, label string, ended func()) (stop func(), sound func(notes []speaker.Note, rise time.Duration)) {
	return StartQuietFor(what, label, 0, ended)
}

// StartQuietFor is StartQuiet for a ring that rings out after length rather than RingFor; a length of 0
// or less is RingFor.
func StartQuietFor(what, label string, length time.Duration, ended func()) (stop func(), sound func(notes []speaker.Note, rise time.Duration)) {
	r := start(what, label, nil, 0, true, loudness{length: length}, ended)
	return r.stop, func(notes []speaker.Note, rise time.Duration) {
		bell.mu.Lock()
		r.notes, r.from, r.rise, r.quiet = notes, time.Now(), rise, false
		duckForRings()
		bell.mu.Unlock()
		nudge()
	}
}

// start puts a ring on the bell, and the bell up if it is not.
// loudness is a ring's own volume (StartAt): its step, and the step it climbs from over rise. The zero
// value is the ring volume set on the device.
type loudness struct {
	step, from int
	rise       time.Duration
	// length is how long the ring sounds if nobody stops it; 0 is ringFor.
	length time.Duration
}

func start(what, label string, notes []speaker.Note, rise time.Duration, quiet bool, sl loudness, ended func()) *ringer {
	sound, leave := Sounding(), begin(what, label)
	now := time.Now()
	length := sl.length
	if length <= 0 {
		length = ringFor
	}
	r := &ringer{what: what, notes: notes, length: length, until: now.Add(length), from: now, rise: rise, quiet: quiet, step: sl.step, stepFrom: sl.from, stepRise: sl.rise, ended: ended,
		done: func() { sound(); leave() }}

	bell.mu.Lock()
	bell.rings = append(bell.rings, r)
	if !bell.running {
		bell.running = true
		attend(true)
		shine(bell.light)
		safe.Go("bell", ringBell)
	}
	duckForRings()
	bell.mu.Unlock()
	nudge()
	return r
}

// SetLight sets what the ring shows while anything rings, at once for a ring that sounds now.
func SetLight(on Light) {
	bell.mu.Lock()
	defer bell.mu.Unlock()
	bell.light = on
	if bell.running {
		shine(on)
	}
}

// stop is the stop Start hands back.
func (r *ringer) stop() {
	bell.mu.Lock()
	r.stopped = true
	bell.mu.Unlock()
	nudge()
}

// duckForRings ducks the music while a ring on the bell chimes, and only then. Called with bell.mu held.
func duckForRings() {
	want := slices.ContainsFunc(bell.rings, func(r *ringer) bool { return !r.quiet })
	if want != bell.ducked {
		bell.ducked = want
		duck(want)
	}
}

// silenceBell quiets every ring sounding now.
func silenceBell() {
	bell.mu.Lock()
	for _, r := range bell.rings {
		r.silenced = true
	}
	bell.mu.Unlock()
	nudge()
}

// Again is a new reason to ring arriving while a ring already sounds - a second timer finishing into
// a silenced one, say. Every ring sounds again, for its full length from now: the new reason is owed a
// chime of its own, not a place in a silence somebody asked of the last one.
func Again() {
	state.mu.Lock()
	state.offer = time.Time{}
	state.mu.Unlock()

	bell.mu.Lock()
	now := time.Now()
	for _, r := range bell.rings {
		r.silenced = false
		until := now.Add(r.length)
		if until.After(r.until) {
			r.until = until
		}
	}
	bell.mu.Unlock()
	nudge()
}

// Sample plays one round of a ring's chime as it would ring, for somebody choosing a sound or a level.
func Sample(notes []speaker.Note) { chime(notes, 1, Level()) }

// riseFloor is how far below full a rising ring starts, in dB: quiet enough to wake rather than
// startle, still a sound in a quiet bedroom.
const riseFloor = 30.0

// gain is how loud the ring is at now, as a share of its full level: full for one that does not rise
// and for one whose rise is over, and in between a steady climb in dB, which the ear hears as even.
func (r *ringer) gain(now time.Time) float64 {
	return math.Pow(10, RiseDB(now.Sub(r.from), r.rise)/20)
}

// RiseDB is how far under full a ring that comes up over rise is, since it started, in dB: riseFloor
// at first, then a steady climb, and 0 once the rise is over or for no rise at all. An alarm's music
// comes up the same way (#651).
func RiseDB(since, rise time.Duration) float64 {
	if rise <= 0 {
		return 0
	}
	f := float64(since) / float64(rise)
	if f >= 1 {
		return 0
	}
	return -riseFloor * (1 - max(f, 0))
}

// Level is how loud a ring goes, in the media volume's steps: its own setting, not the media volume.
func Level() int {
	c := config.Get()
	return c.Alarms.Ring(c.Speaker.Daytime())
}

func nudge() {
	select {
	case bell.wake <- struct{}{}:
	default:
	}
}

// ringBell is the bell's loop. It runs while anything rings, and chimes every ring on it each
// round: an alarm and a timer going off together are both heard, as they always were.
func ringBell() {
	// ending is a ring leaving the bell and why, read under the lock: stop may still be called on a
	// ring after it has left.
	type ending struct {
		r   *ringer
		why string
	}
	var next time.Time
	for {
		now := time.Now()
		lapsed := Lapsed()

		bell.mu.Lock()
		var over []ending
		bell.rings = slices.DeleteFunc(bell.rings, func(r *ringer) bool {
			switch {
			case r.stopped:
				over = append(over, ending{r, ""})
			case lapsed && r.silenced:
				// A silenced ring whose offer ran out takes the answer it did not get, and stops.
				over = append(over, ending{r, " silenced by a button and left unanswered, stopping"})
			case !now.Before(r.until):
				over = append(over, ending{r, " rang out"})
			default:
				return false
			}
			return true
		})
		// What to chime and how long to wait, taken under the lock: Silence and Again change both.
		var loud [][]speaker.Note
		var gains []float64
		var steps []int
		wait := time.Duration(-1)
		duckForRings()
		for _, r := range bell.rings {
			if !r.silenced && !r.quiet {
				loud = append(loud, r.notes)
				gains = append(gains, r.gain(now))
				steps = append(steps, r.stepFor(now))
			}
			if d := r.until.Sub(now); wait < 0 || d < wait {
				wait = d
			}
		}
		last := len(bell.rings) == 0
		if last {
			// Under the lock, so a ring started now finds the bell stopped and takes the room
			// itself, rather than having this one give it back from under it.
			attend(false)
			shine(Light{})
			bell.running = false
		}
		bell.mu.Unlock()

		if lapsed {
			lapsedDone()
		}
		for _, e := range over {
			switch e.why {
			case "":
			case " rang out":
				rang := e.r.length
				if rang <= 0 {
					rang = ringFor
				}
				slog.Info(e.r.what+e.why, "for", rang)
			default:
				slog.Info(e.r.what + e.why)
			}
			// ended first: until it is called the ring is still sounding, as Start says.
			e.r.ended()
			e.r.done()
		}
		if last {
			return
		}

		// A near miss on the stop word holds every chime back for a moment; a button press holds
		// back only the rings it silenced. The light goes on pulsing through both, so the ring stays
		// obviously alive while it is silent.
		if !now.Before(next) {
			if !Hushed() {
				for i, notes := range loud {
					chime(notes, gains[i], steps[i])
				}
				next = now.Add(roundGap(loud))
			} else {
				next = now.Add(ringEvery)
			}
		}

		wait = min(wait, next.Sub(now))
		select {
		case <-bell.wake:
		case <-time.After(wait):
		}
	}
}

// roundGap is how long until the next round of rings that just sounded: ringEvery, unless a round
// outlasts RingEvery - a recorded sound can, Home Assistant's timer sound is nearly three seconds -
// and then that round and a breath, so two rounds never play over each other.
func roundGap(loud [][]speaker.Note) time.Duration {
	every := ringEvery
	for _, notes := range loud {
		if l := speaker.Length(notes); l > RingEvery {
			every = max(every, l+ringBreath)
		}
	}
	return every
}
