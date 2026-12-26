package detect

import (
	"log/slog"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// Ducking after a near miss, so the second try is heard.
//
// Measured on an Echo Dot 2 (techo5-dot docs/microphones.md): over playback the wake word stops
// firing once the echo at the microphones passes about -60 dBFS, and no filter recovers it — what the
// canceller leaves behind is the speaker's own distortion, which the reference it subtracts cannot
// contain. Ducking as the score rises was the obvious answer and does not work: the score passes
// NearMiss only 120-140 ms before it would fire, by which time the word is over.
//
// The near miss itself is the usable signal. Somebody said it, the device almost heard it, and they
// are about to say it again — so the music gets out of the way for a few seconds. It costs nothing
// when nothing is playing, and a false near miss costs a few seconds of quieter music.
const (
	// nearMissDuck is how long the music stays down: long enough to say it again after hearing the
	// music drop, short enough not to read as a fault.
	nearMissDuck = 4 * time.Second

	// nearMissQuiet is how long after a duck before another near miss may start one, so a room that
	// keeps nearly triggering does not hold the music down forever.
	nearMissQuiet = 6 * time.Second

	// ringHushQuiet is the same idea for a ring, and it matters more: music held down is an
	// annoyance, where an alarm held down is the failure this whole plan exists to prevent. Three
	// times the hush, so at most a third of a ringing alarm can be quiet however hard a noisy room
	// tries.
	ringHushQuiet = 3 * ring.HushFor

	// replyHushSteps is how far a reply goes down on a near miss, of the 30 volume steps: enough for
	// the echo at the microphones to fall well under the word, still loud enough to follow.
	replyHushSteps = 10
)

// ducker holds a playing track down for a while after a near miss.
//
// Everything it touches is a field, because what this is worth is in when it ducks and when it
// declines to, and that is only testable if the speaker and the turn can be stood in for.
type ducker struct {
	mu sync.Mutex

	// until is when the current duck ends; again is the earliest a new one may start.
	until time.Time
	again time.Time

	// ringAgain is the earliest a new ring hush may start. The hush's own end is kept by the ring,
	// which expires it by itself, so there is no deadline to track here — only a floor on how often.
	ringAgain time.Time

	// replyUntil is when a reply hushed for a near miss comes back up, replyAgain when another near
	// miss may hush one again, and replyStop the timer that brings it back.
	replyUntil, replyAgain time.Time
	replyStop              interface{ Reset(time.Duration) bool }

	// stop ends the current duck early enough to be extended, kept so a second near miss inside a duck
	// pushes the end out rather than leaving two timers racing to undo it.
	stop interface{ Reset(time.Duration) bool }

	// enabled, playing, duck, ringing and hush are the world; now and after are the clock.
	enabled func() bool
	playing func() bool
	duck    func(bool)
	ringing func() bool
	hush    func()

	replying  func() bool
	hushReply func(on bool)
	// ownStop is the most the device's own voice scored as the stop word just now (ownstop.go).
	ownStop func() float64
	now     func() time.Time
	after   func(time.Duration, func()) interface{ Reset(time.Duration) bool }
}

// newDucker wires a ducker to the device.
func newDucker() *ducker {
	return &ducker{
		enabled: func() bool { return config.Get().Media.DuckOnNearMiss },
		// The arbiter, rather than the player: the question is whether anything of ours is audible.
		playing:  func() bool { return speaker.Sound().Backgrounds().Playing() != nil },
		duck:     func(on bool) { speaker.Sound().Backgrounds().Duck("near miss", on) },
		ringing:  ring.IsSounding,
		hush:     ring.Hush,
		replying: func() bool { return speaker.Get().VoiceSounding() },
		hushReply: func(on bool) {
			if on {
				speaker.Get().HushVoice(replyHushSteps)
			} else {
				speaker.Get().HushVoice(0)
			}
		},
		ownStop: func() float64 { return 0 }, // watch has the engine's
		now:     time.Now,
		after: func(d time.Duration, f func()) interface{ Reset(time.Duration) bool } {
			return time.AfterFunc(d, f)
		},
	}
}

// heard is called on every near miss.
func (d *ducker) heard(slot int, peak float64) {
	// A ring is handled first and on its own terms. It is the stop word and the wake words, because
	// those are what somebody says at a ringing alarm ("stop", or "Alexa, stop" - a wake word heard
	// silences the ring too), and it is not gated on the media setting: that setting is about music
	// getting out of the way, where this is about an alarm being stoppable at all.
	if (slot == StopSlot || isWakeSlot(slot)) && d.ringing() {
		d.hushRing(slot, peak)
	}
	// A reply is the stop word's: "stop" said over the device's own voice, and a long answer from a
	// language model is the thing most worth stopping (#901). Not a wake word's near miss: what the
	// canceller leaves of the reply itself scores as one with a voice close to the wake word (the Lenovo
	// Smart Clock first; a Show 5 2nd gen turned 7 of 71 replies down for nothing, #1116), and "Alexa,
	// stop" says the stop word too. A wake word that fires still stops the reply, as before.
	if slot == StopSlot && d.replying() {
		d.quietReply(slot, peak)
	}
	// The command words are listened for only while music plays, and their near misses are mostly the
	// music: ducking for them would hold the music down for nobody.
	if isCommandSlot(slot) {
		return
	}

	if !d.enabled() || !d.playing() {
		return
	}

	now := d.now()

	d.mu.Lock()
	switch {
	case now.Before(d.until):
		// Already down: push the end out without restarting the cycle.
		d.until = now.Add(nearMissDuck)
		if d.stop != nil {
			d.stop.Reset(nearMissDuck)
		}
		d.mu.Unlock()
		slog.Info("near miss while ducked, holding the music down", "slot", slot+1, "peak", peak)
		return
	case now.Before(d.again):
		d.mu.Unlock()
		return
	}

	d.until = now.Add(nearMissDuck)
	d.stop = d.after(nearMissDuck, d.restore)
	d.mu.Unlock()

	slog.Info("near miss over playback, ducking so the next try is heard",
		"slot", slot+1, "peak", peak, "for", nearMissDuck)
	d.duck(true)
}

// faint is called on a near miss under NearMiss that its slot's floor let through. Only the stop word
// over a ring acts on one, with the hush (ringStopFloor, #852): music is never ducked for less than
// NearMiss, and a wake word's floor is NearMiss itself.
func (d *ducker) faint(slot int, peak float64) {
	if slot == StopSlot && peak >= ringStopFloor && d.ringing() {
		d.hushRing(slot, peak)
	}
	if slot == StopSlot && peak >= ringStopFloor && d.replying() {
		d.quietReply(slot, peak)
	}
}

// quietReply turns the reply playing now down for nearMissDuck, so the stop said again lands over a
// quieter device, no sooner than nearMissQuiet after the last one came back up. A near miss while it is
// down holds it down. A reply turned down for nothing is a few seconds of a quieter answer; one that
// is not is an answer that runs on however loudly "stop" is said.
//
// Not for the reply's own words: some of them sound like "stop" to the model ("Ja, het is", Dutch for
// "Yes, it is", #1219), and what the canceller leaves of them is a near miss nobody said. So the reply is
// scored first, as it was before it went out, and one that scores as the word itself stays as loud as it
// was. A "stop" that fires still ends the reply; only a faint one said over those very words is missed,
// and it can be said again.
func (d *ducker) quietReply(slot int, peak float64) {
	now := d.now()
	d.mu.Lock()
	waiting := !now.Before(d.replyUntil) && now.Before(d.replyAgain)
	d.mu.Unlock()
	if waiting {
		return // nothing would be turned down, so there is nothing to score
	}
	if own := d.ownStop(); own >= NearMiss {
		slog.Info("near miss over a reply was the reply's own words, leaving it as loud as it was",
			"slot", slot+1, "peak", peak, "own", hundredths(own))
		return
	}
	now = d.now()

	d.mu.Lock()
	switch {
	case now.Before(d.replyUntil):
		d.replyUntil = now.Add(nearMissDuck)
		if d.replyStop != nil {
			d.replyStop.Reset(nearMissDuck)
		}
		d.mu.Unlock()
		return
	case now.Before(d.replyAgain):
		d.mu.Unlock()
		return
	}
	d.replyUntil = now.Add(nearMissDuck)
	d.replyStop = d.after(nearMissDuck, d.restoreReply)
	d.mu.Unlock()

	slog.Info("near miss over a reply, turning it down so the next try is heard",
		"slot", slot+1, "peak", peak, "steps", replyHushSteps, "for", nearMissDuck)
	d.hushReply(true)
}

// restoreReply brings the reply back up, always: the turn's end does not, and a reply that ended
// while it was down leaves the next one to play at its own level.
//
// Always, that is, once the hush has run out. A timer that fired while quietReply held the lock waits for
// it here, and quietReply may meanwhile have pushed the end out or started a new hush (Reset on a timer
// that fired runs it again later): this stale call must not undo that, so it does nothing while
// replyUntil is still ahead, and nothing for a hush already undone.
func (d *ducker) restoreReply() {
	d.mu.Lock()
	if d.replyUntil.IsZero() || d.now().Before(d.replyUntil) {
		d.mu.Unlock()
		return
	}
	d.replyUntil = time.Time{}
	d.replyAgain = d.now().Add(nearMissQuiet)
	d.replyStop = nil
	d.mu.Unlock()

	d.hushReply(false)
}

// isWakeSlot is whether slot is one of Home Assistant's wake words: the stop, hang-up and command
// words all sit at StopSlot and above.
func isWakeSlot(slot int) bool { return slot >= 0 && slot < StopSlot }

// hushRing holds the chime back so the next try lands in a gap, no more often than ringHushQuiet,
// however many words nearly fire.
func (d *ducker) hushRing(slot int, peak float64) {
	now := d.now()

	d.mu.Lock()
	if now.Before(d.ringAgain) {
		d.mu.Unlock()
		return
	}
	d.ringAgain = now.Add(ringHushQuiet)
	d.mu.Unlock()

	slog.Info("near miss over a ring, hushing the chime so the next try is heard",
		"slot", slot+1, "peak", peak, "for", ring.HushFor)
	d.hush()
}

// restore lets go of this duck, always. A near miss that becomes a real detection has the turn duck
// the music under a name of its own ("turn"), and the arbiter keeps the deepest ask, so the music stays
// down for the turn and comes back when the turn lets go. Keeping this one held while a turn ran left it
// held for good: nothing else lets go of "near miss", and the music stayed down after the turn.
//
// A timer that fired while heard held the lock (pushing the end out, or starting a new duck) is stale by
// the time it gets here, as restoreReply's is: it does nothing while until is still ahead, or once the
// duck is already let go of.
func (d *ducker) restore() {
	d.mu.Lock()
	if d.until.IsZero() || d.now().Before(d.until) {
		d.mu.Unlock()
		return
	}
	d.until = time.Time{}
	d.again = d.now().Add(nearMissQuiet)
	d.stop = nil
	d.mu.Unlock()

	d.duck(false)
}

// watch wires the ducker to an engine.
func (d *ducker) watch(e *Engine) {
	d.ownStop = func() float64 { return ownStop(e, speaker.Get().Said()) }
	e.OnNearMiss = func(slot int, peak float64) {
		safe.Go("near miss duck", func() { d.heard(slot, peak) })
	}
	e.OnFaintMiss = func(slot int, peak float64) { d.faint(slot, peak) }
}
