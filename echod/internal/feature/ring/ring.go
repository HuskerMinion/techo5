// Package ring is the device's one bell, and the state a sounding ring shares with the rest of the
// device: that one is sounding at all, and that its chime should be held back for a moment so a word
// can be heard.
//
// Alarms and timers decide when something rings and what it is for; this package does the ringing,
// in bell.go, so whatever has to be true of every ring is true in one place. Nothing here imports
// another feature, so anything may import it.
package ring

import (
	"sync"
	"time"
)

// HushFor is how long a chime is held back. Long enough to say a word into the gap and be heard,
// short enough that an alarm nobody stops is audibly still an alarm. Exported because whatever
// decides to hush has to rate-limit itself against it.
const HushFor = 3 * time.Second

// OfferFor is how long a silenced ring waits to be told what to do with itself.
//
// Silencing and deciding are two acts, and only the first is urgent: what somebody wants at 6am is
// quiet, not a choice between Stop and Snooze. So the first press quiets the ring and offers the
// snooze, and this is how long the offer stands before the ring takes the answer it did not get and
// stops. Long enough to read it and reach out again, short enough that a device nobody answers is
// not still waiting on somebody a minute later.
const OfferFor = 8 * time.Second

// answerFor bounds how long an offer is kept past OfferFor while the answer is still on its way (Answers),
// counted from the silencing. Long enough for a slow speech-to-text to come back, and an end to it if a
// turn hangs: a silenced ring must not wait on one for good.
const answerFor = time.Minute

// state is package level because the thing being described is: the device is making a noise. There
// is one device.
var state struct {
	mu sync.Mutex

	// sounding counts the rings in progress rather than flagging one, so an alarm and a timer going
	// off together do not have the first to finish report silence.
	sounding int

	// until is when the current hush ends. A deadline rather than a flag: a hush that is never
	// lifted expires by itself, and an alarm that cannot be silenced by a bug is worth more than
	// one that can.
	until time.Time
	// cut is whether this hush has cut the chime playing yet: a Hold starts one that has not, so the
	// first Hush during it still cuts.
	cut bool

	// offer is when a silenced ring stops waiting for an answer. Zero means nothing was silenced.
	//
	// It runs the other way round from until, and deliberately: a hush that gets stuck must expire
	// so the alarm comes back, where an offer that gets stuck must expire so the alarm goes away.
	// Both are the safe direction for what they are.
	offer time.Time

	// answerBy is when the offer ends whatever answers says; set and cleared with offer.
	answerBy time.Time
	// answers reports that something said to the device is still being heard or recognized (Answers).
	answers func() bool

	// silences and snoozes are what can actually end a ring. They live here as functions because
	// this package must not import the ring engines - alarm and timer both import this one - and
	// because there are two of them: a caller should not have to know that, which is how Home
	// Assistant ended up able to stop an alarm but not a timer.
	silences []func() bool
	snoozes  []func(minutes int) bool
	// releases let go of what a ring leaves on after it ends (Release).
	releases []func() bool

	now func() time.Time
}

func init() { state.now = time.Now }

// Sounding marks a ring as sounding until the returned function is called. Call it from the ring
// loop with defer.
func Sounding() (done func()) {
	state.mu.Lock()
	state.sounding++
	state.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			state.mu.Lock()
			state.sounding--
			if state.sounding == 0 {
				// Nothing is ringing, so a hush or an offer left over from the last one must not
				// apply to the next.
				state.until, state.offer, state.answerBy = time.Time{}, time.Time{}, time.Time{}
			}
			state.mu.Unlock()
		})
	}
}

// IsSounding reports whether any ring is sounding.
func IsSounding() bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.sounding > 0
}

// Hush holds the chime back for a moment, so a word said into the gap reaches the microphones
// without the ring on top of it. The screen and the LED are untouched: the alarm stays obviously
// alive while it is quiet.
//
// A hush that starts cuts the chime playing as well (cutChime), so the gap opens at once rather than
// after the round: a recorded sound plays for seconds, and the second try landed in it (#852). One that
// only pushes a running hush out cuts nothing, since the chime is already held back.
//
// It does nothing when nothing is ringing, so a near miss in a quiet room costs nothing.
func Hush() {
	state.mu.Lock()
	holdLocked()
	cut := state.sounding > 0 && !state.cut
	state.cut = state.cut || cut
	state.mu.Unlock()
	if cut {
		cutChime()
	}
}

// Hold holds the chime back like Hush but lets the round playing finish: for a gap the device makes
// for itself, such as an alarm's words (spoken), where the chime that just started is what turns
// somebody's head and cutting it would leave the alarm silent until the words come.
//
// A hush said during a hold still cuts once (state.cut), so a "stop" over an alarm's first chime is
// heard as at any other time.
func Hold() {
	state.mu.Lock()
	defer state.mu.Unlock()
	holdLocked()
}

// holdLocked starts or pushes out the hush, with state.mu held. A hush that starts has cut nothing
// yet (state.cut), so a Hush in it cuts once, whether a Hold or a Hush started it.
func holdLocked() {
	if state.sounding == 0 {
		return
	}
	now := state.now()
	if !now.Before(state.until) {
		state.cut = false
	}
	if end := now.Add(HushFor); end.After(state.until) {
		state.until = end
	}
}

// Hushed reports whether the chime should be skipped this time round the ring loop.
func Hushed() bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.now().Before(state.until)
}

// Silences registers a way to end a ring, and Snoozes a way to put one off. Each ring engine
// registers its own from init, so by the time anything can press a button they are all here.
//
// A timer registers only a silence: a timer cannot be put off, so snoozing one stops it.
func Silences(f func() bool) {
	state.mu.Lock()
	defer state.mu.Unlock()
	state.silences = append(state.silences, f)
}

// Snoozes registers a way to put a ring off for a while, for minutes or, at 0, the length set on the
// device. See Silences.
func Snoozes(f func(minutes int) bool) {
	state.mu.Lock()
	defer state.mu.Unlock()
	state.snoozes = append(state.snoozes, f)
}

// Releases registers a way to let go of something a ring leaves on after it ends: the alarm's wake
// light, held at full after it rings (#161). See Silences.
func Releases(f func() bool) {
	state.mu.Lock()
	defer state.mu.Unlock()
	state.releases = append(state.releases, f)
}

// Release lets go of what rings left on after they ended, and reports whether there was anything. It
// is for a stop on the device with nothing sounding - the stop word, the action button, a tap on the
// screen - since somebody who reaches for stop then wants the light off, as Stop in Home Assistant
// already did. With a ring sounding, End is the stop and this is not asked.
func Release() bool {
	state.mu.Lock()
	releases := append([]func() bool(nil), state.releases...)
	state.mu.Unlock()

	did := false
	for _, f := range releases {
		did = f() || did
	}
	return did
}

// Silence quiets a sounding ring and offers to snooze it, reporting whether there was one to quiet.
//
// It does not end the ring. The noise stops at once, which is the urgent part, and the ring stays
// alive and unheard for OfferFor, or until a voice turn's words are in (Answers), so that a second press
// or a word can still snooze it — a ring that had
// already ended would have nothing left to put off. If no answer comes, Lapsed goes true and the
// ring loop ends itself.
//
// It silences the rings sounding now and only those: one that starts while the offer stands is a
// new reason to make a noise, and it sounds.
func Silence() bool {
	state.mu.Lock()
	if state.sounding == 0 {
		state.mu.Unlock()
		return false
	}
	now := state.now()
	state.offer, state.answerBy = now.Add(OfferFor), now.Add(answerFor)
	state.mu.Unlock()

	// Outside state.mu: the bell takes its own lock first and state.mu under it.
	silenceBell()
	return true
}

// lapsedDone clears an offer that ran out once the bell has ended what it silenced, so the rings
// that started after it are not taken for silenced too.
func lapsedDone() {
	state.mu.Lock()
	defer state.mu.Unlock()
	if !state.offer.IsZero() && !state.now().Before(state.offer) {
		state.offer, state.answerBy = time.Time{}, time.Time{}
	}
}

// Offered reports whether a ring is silenced and waiting to be told what to do — what the screen
// draws the snooze offer on, and what makes a second press mean "yes" rather than "quiet".
func Offered() bool {
	silenced, open := offer()
	return silenced && open
}

// Answers registers how to tell that an answer to an offer may still be on its way: a voice turn listening,
// or waiting for its words. A "snooze" said in time can come back from speech-to-text after OfferFor, and
// found the alarm already stopped (#1170), so the offer stands until the words are in, or answerFor.
func Answers(f func() bool) {
	state.mu.Lock()
	defer state.mu.Unlock()
	state.answers = f
}

// offer reports whether a ring is silenced, and whether its offer still stands.
func offer() (silenced, open bool) {
	state.mu.Lock()
	if state.offer.IsZero() {
		state.mu.Unlock()
		return false, false
	}
	now, end, by, answers := state.now(), state.offer, state.answerBy, state.answers
	state.mu.Unlock()

	// answers is asked outside state.mu: it is another feature's, with locks of its own.
	return true, now.Before(end) || now.Before(by) && answers != nil && answers()
}

// Quiet reports whether the chime should be skipped this time round the ring loop, for any reason:
// a hush for a word, or a silence waiting on an answer.
// A silenced ring is quiet from then on, expired offer or not. There are only two ways out of being
// silenced — snoozed, or stopped — and a chime between the offer running out and the loop noticing
// would be a ring that somebody had already quieted speaking up again.
func Quiet() bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.now().Before(state.until) || !state.offer.IsZero()
}

// Lapsed reports that a ring was silenced and the offer ran out, so the ring should end. The loops
// ask each time round rather than a timer firing, which keeps this package free of goroutines: the
// cost is that a ring ends within one turn of the loop of the offer expiring, and nobody can hear
// the difference because it has been silent the whole time.
func Lapsed() bool {
	silenced, open := offer()
	return silenced && !open
}

// Accept takes the offer up: it puts off every ring that can be put off, for the length set on the
// device, and stops the rest. Reports whether anything was ringing to accept for.
func Accept() bool { return SnoozeFor(0) }

// SnoozeFor puts off every ring that can be put off, for minutes or, at 0, the length set on the
// device, and stops the rest: what a spoken "snooze for ten minutes" does. Reports whether anything
// was ringing.
//
// Snoozes run before silences so that an alarm is put off rather than stopped, and the silences that
// follow catch whatever had no snooze of its own — a ringing timer beside it, say.
func SnoozeFor(minutes int) bool {
	state.mu.Lock()
	snoozes, silences := append([]func(int) bool(nil), state.snoozes...), append([]func() bool(nil), state.silences...)
	state.offer, state.answerBy = time.Time{}, time.Time{}
	state.mu.Unlock()

	did := false
	for _, f := range snoozes {
		did = f(minutes) || did
	}
	for _, f := range silences {
		did = f() || did
	}
	return did
}

// End stops every ring, whether or not one was silenced first. It is what the offer running out
// comes to, and what anything that means "stop" should call.
func End() bool {
	state.mu.Lock()
	silences := append([]func() bool(nil), state.silences...)
	// A hush is for the rings being ended here; one left over would hold back the first chime of the
	// next ring to start within HushFor.
	state.offer, state.answerBy, state.until = time.Time{}, time.Time{}, time.Time{}
	state.mu.Unlock()

	did := false
	for _, f := range silences {
		did = f() || did
	}
	return did
}
