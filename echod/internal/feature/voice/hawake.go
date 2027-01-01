package voice

import (
	"context"
	"log/slog"
	"math"
	"strings"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// Home Assistant's own wake word engine (config.OnHA), two ways:
//
//   - Streaming: while the device is idle its microphones go up to Home Assistant in a run that starts
//     at the wake word stage, and the pipeline's engine listens for the word as well as the device.
//     Whatever engine and model the pipeline has is the one that listens: one the device cannot run,
//     or one trained on the household's own language.
//   - Confirming: a wake of the first slot's word the device's own engine was not sure of, one that
//     scored between the confirm threshold and the wake word threshold, is asked about. The last two
//     seconds go up in a run that starts at the wake word stage, then what follows until Home
//     Assistant answers or confirmFor runs out, and the turn opens only if its engine heard the word.
//     Nothing is sent until then, nothing at all for a wake the device was sure of, and the questions
//     are spaced out (confirmGapMin) so a steady sound near the word is not asked about over and over.
//
// Either way the run is ESPHome's own: the satellite's request with the wake word flag set, which Home
// Assistant answers with WAKE_WORD_START, then WAKE_WORD_END once its engine hears the word, and from
// there the same run goes on to speech-to-text, so the turn opens on a run that is already listening.
//
// The stop word, the timer's ring, announcements and the second slot's word stay on the device: Home
// Assistant listens for one word per pipeline, and not while a turn is running.

// watchMode is why a run is open at the wake word stage.
type watchMode int

const (
	watchStream watchMode = iota
	watchConfirm
)

func (m watchMode) String() string {
	if m == watchConfirm {
		return "confirming"
	}
	return "streaming"
}

// How long Home Assistant has to hear a wake the device was not sure of: confirmStartFor for its engine
// to say it is listening (WAKE_WORD_START), then confirmFor from there. Not hearing it in time is the
// only "no" there is: Home Assistant's engine never says it heard nothing while the audio goes on
// (its Wyoming client drops the connection when the run is stopped, without asking for a verdict), so
// whatever it had yet to work through when the time ran out is lost, the word included (#795).
//
// Measured on a Raspberry Pi 5, two seconds of audio sent at once was answered in about half a second.
// But openWakeWord 2.x starts every run on a fresh connection and fills eight seconds of silence in
// front of the first chunk, so each question costs it about five times the audio it is sent, and a
// slower or busier server than the Pi 5 ran past the 1.5 s this used to be: a household on 0.80 had
// 13 of 16 real wakes refused. confirmFor gives it six times the Pi 5's time. A wake it does hear opens
// as soon as it says so; only one it does not hear waits it out, and a wake the device is sure of meanwhile
// opens its turn at once (start closes the question).
//
// Sending the two seconds at speaking pace instead would not help: openWakeWord works through what it
// is sent in order either way, and at speaking pace the word would only reach it later.
const (
	confirmStartFor = 2 * time.Second
	confirmFor      = 3 * time.Second
)

// A run that fails is tried again after a while, longer each time it fails in a row: a short wait for
// one that went wrong, a long one when Home Assistant's pipeline has no wake word engine to run it with,
// which only changes when somebody sets one up.
const (
	retryShort    = 2 * time.Second
	retryShortMax = time.Minute
	retryLong     = time.Minute
	retryLongMax  = 15 * time.Minute
)

// briefRun is a run so short that starting the next one at once would be a loop.
const briefRun = time.Second

// startFor is how long a streaming run has for Home Assistant to say its engine is listening. One that
// never does (Home Assistant takes the satellite's audio for something else, such as setting up a wake
// word) would otherwise take the room's audio for as long as nothing else closed it.
const startFor = 5 * time.Second

// The wait between asking about one wake and the next: the first, and the most it grows to.
const (
	confirmGapMin = 5 * time.Second
	confirmGapMax = time.Minute
	// confirmStronger is how much more a candidate must score than the one Home Assistant just turned down
	// to be asked about without waiting out the gap: the same word said again more clearly, not the same
	// noise again (#1032, a 0.884 seven seconds after a refused 0.772 went unasked).
	confirmStronger = 0.05
)

// unheardWarn is how many wakes in a row Home Assistant can be asked about and hear none of before the
// log says so. A check that cannot work looks the same as a real no from here: a voice assistant whose
// wake word is one the engine no longer lists answers no to every ask, and nothing on Home Assistant's
// side says why. Steady noise near the word can reach it too, so it is a hint, not an error.
const unheardWarn = 10

// later is the later of two times.
func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// localErrors are the device's own, posted for the run it is opening now: never an earlier run's.
var localErrors = map[string]bool{"refused": true, "send": true}

// staleApplies is whether an error may be the let-go run's: only while one is still to close, and only
// on Home Assistant's pipeline, whose runs say when they start. The direct brain's never do.
func (c *conversation) staleApplies() bool {
	return c.staleRun && c.onHA()
}

// Errors Home Assistant ends a wake word run with that say nothing is wrong: the run is over, and
// streaming starts another.
var ordinaryWakeErrors = map[string]bool{
	"wake-word-timeout":           true,
	"wake_word_detection_aborted": true,
	"no_wake_word":                true,
}

// Errors that say the pipeline has no wake word engine to run.
var missingWakeEngine = map[string]bool{
	"wake-provider-missing": true,
	"wake-engine-missing":   true,
}

// watching is a run open at the wake word stage. It belongs to the conversation's loop.
type watching struct {
	mode watchMode
	slot int

	// peak is what the device's own engine scored the wake that is being confirmed, and clarity and mean
	// how clearly the microphones heard it stand out then, at its peak and on average, for the
	// nearest-device decision once Home Assistant has heard it too (#685). mean is NaN when it was not
	// measured.
	peak    float64
	clarity float64
	mean    float64

	// weighed is clarity having been weighed by Nearest device in its decision, so the turn reports it
	// (#727): a faint wake's, measured as it was claimed, or a confirmed one's that was claimed.
	// overTurn is that a device in that contest had a turn running when the word was heard (#102).
	weighed  bool
	overTurn bool

	at      time.Time
	stop    func()
	timeout *time.Timer

	// waitFor is what timeout was last set to: confirmStartFor as the question goes, confirmFor once Home
	// Assistant's engine is listening.
	waitFor time.Duration

	// faint is a wake over the threshold that this device won with a low nearest-device score (#503),
	// asked about all the same; from is when it was heard, which the turn reaches back to. A wake under
	// the threshold is asked about as it is scored, so its from is at.
	faint bool
	from  time.Time

	// ended is when a faint wake's word ended, zero when the engine does not say. It is taken as the
	// question goes: the word said again before the answer has an end of its own (#1444).
	ended time.Time

	// heard is when a wake under the threshold was first heard, its early claim's time, which its claim
	// against the other devices is dated from (#802): the question goes once the score has fallen
	// away, up to detect's CandidateFor later, and a claim dated then looks back too short a way for
	// one another device made as the word was said. Zero dates the claim from.
	heard time.Time

	// started is Home Assistant having said its engine is listening (WAKE_WORD_START).
	started bool

	// closing is a run told to stop, or ended with an error, whose RUN_END is still to come.
	closing bool

	// byHA is a run Home Assistant ended (with an error) rather than one told to stop.
	byHA bool

	// settled ends the unsure claim the other devices were told of as this wake was asked about (#685):
	// told whether Home Assistant heard it. Nil when none was made, and once it has run.
	settled func(confirmed bool)
}

// settle ends w's unsure claim, once.
func (w *watching) settle(confirmed bool) {
	if f := w.settled; f != nil {
		w.settled = nil
		f(confirmed)
	}
}

// Confirmation is a wake the device was not sure of that Home Assistant heard too.
type Confirmation struct {
	Slot int
	Peak float64
}

// The nearest-device decision for a wake Home Assistant confirmed (#685). feature/nearest sets it, which
// this package cannot import; without it the turn opens at once. decide is told whether this device
// answers, whether that came of a claim made with clarity (claimed), which the turn then reports, and
// whether any device in the contest had a turn running when the word was heard (overTurn, #102).
var confirmedContest atomic.Pointer[func(slot int, at time.Time, clarity, mean float64, settled func(confirmed bool), decide func(answer, claimed, overTurn bool))]

// SetConfirmedContest is feature/nearest putting a confirmed wake through its decision. settled is the
// unsure claim's, if one was made (nil if not): the decision takes it back when it answers without
// claiming the word, so a device waiting on the unsure claim is not left waiting.
func SetConfirmedContest(f func(slot int, at time.Time, clarity, mean float64, settled func(confirmed bool), decide func(answer, claimed, overTurn bool))) {
	confirmedContest.Store(&f)
}

// The unsure claim for a wake being asked about (#685): feature/nearest sets it, and tells the other
// devices, so one that heard the word for sure but less well waits on Home Assistant's answer. What it
// returns is run once the question ends, with whether Home Assistant heard the word; nil for no claim.
// mean is the claim's mean standout, NaN when it was not measured.
var askingClaim atomic.Pointer[func(slot int, clarity, mean float64) func(confirmed bool)]

// SetAskingClaim is feature/nearest telling the others of a wake being asked about.
func SetAskingClaim(f func(slot int, clarity, mean float64) func(confirmed bool)) {
	askingClaim.Store(&f)
}

// Whether another device in the house is asking Home Assistant about, or already had Home Assistant
// confirm, the same wake word (#832). feature/nearest sets it.
var peerWake atomic.Pointer[func(slot int, since time.Time) (active, confirmed bool)]

// SetPeerWake is feature/nearest reporting whether another device in the house has an active unsure or
// Home Assistant-confirmed claim for slot's wake word since from.
func SetPeerWake(f func(slot int, since time.Time) (active, confirmed bool)) {
	peerWake.Store(&f)
}

// Whether another device claimed a faint wake heard at at better while Home Assistant was asked about it
// (#944): by and theirs name it. A faint win is only provisional until Home Assistant hears the word too,
// so a clearer device's claim that came late is still weighed then; when none beat it, the win becomes
// this device's answer. feature/nearest sets it; without it the faint wake opens as before.
var faintBeaten atomic.Pointer[func(at time.Time) (by string, theirs float64, beaten bool)]

// SetFaintBeaten is feature/nearest looking again at the claims for a faint wake Home Assistant heard.
func SetFaintBeaten(f func(at time.Time) (by string, theirs float64, beaten bool)) {
	faintBeaten.Store(&f)
}

// A faint wake heard at at that opens without asking Home Assistant (#944): feature/nearest then holds it
// as answered here, as it does any wake it won. feature/nearest sets it.
var faintAnswered atomic.Pointer[func(at time.Time) (by string, theirs float64, beaten bool)]

// SetFaintAnswered is feature/nearest told that a faint win opened without being asked about.
func SetFaintAnswered(f func(at time.Time) (by string, theirs float64, beaten bool)) {
	faintAnswered.Store(&f)
}

func (c *conversation) peerWakeState(slot int, since time.Time) (active, confirmed bool) {
	if f := peerWake.Load(); f != nil {
		return (*f)(slot, since)
	}
	return false, false
}

// PeerConfirmed tells the conversation that another device in the house just had Home Assistant confirm
// word (#832), so a candidate wake being asked about here can join the nearest-device decision rather than
// lose to the device whose question reached Home Assistant first.
func (v *Voice) PeerConfirmed(word string) {
	v.turn.post(event{kind: evPeerConfirmed, text: word})
}

// earlyClaim is an unsure claim made as a candidate's score first went over the confirm threshold, at
// at with clarity and mean, before it is known whether it stays unsure and is asked about. The question takes
// it over (confirm); one that never comes takes it back after earlyFor.
type earlyClaim struct {
	slot    int
	at      time.Time
	clarity float64
	mean    float64
	settled func(confirmed bool)
}

// earlyFor is how long an early unsure claim waits for its question: the longest a candidate is
// followed before it is reported (detect's CandidateFor, 600 ms), and a little more.
const earlyFor = 900 * time.Millisecond

// claimEarly is a candidate's score going over the confirm threshold: the others are told at once,
// as a device sure of the word tells them as its score crosses, so one that heard it less well holds
// its decision for this one's question. Only when the question could be asked now.
func (c *conversation) claimEarly(slot int) {
	f := askingClaim.Load()
	if f == nil || c.early != nil || !c.mayConfirm(slot) {
		return
	}
	clarity, mean := 0.0, math.NaN()
	if c.source != nil {
		clarity, mean = c.source.Standout(claimSpan), c.source.StandoutMean(claimSpan)
	}
	if settled := (*f)(slot, clarity, mean); settled != nil {
		c.early = &earlyClaim{slot: slot, at: c.now(), clarity: clarity, mean: mean, settled: settled}
	}
}

// dropEarly takes back an early unsure claim no question took over.
func (c *conversation) dropEarly() {
	if e := c.early; e != nil {
		c.early = nil
		e.settled(false)
	}
}

// claimSpan is how far back a candidate's clarity is measured: the span feature/nearest measures a wake
// word over (its heard).
const claimSpan = 1200 * time.Millisecond

// decideMost is the longest a confirmed wake waits on the devices' decision: the longest window, and
// time for a claim to cross the network. A decision lost on the way gives the run up rather than leave
// the device waiting.
const decideMost = config.MaxNearestWindowMs*time.Millisecond + 2*time.Second

// deciding is a wake Home Assistant confirmed, with its run open (continued) or a fresh run to open once
// won, and its audio held back while the devices decide which of them answers it. It belongs to the
// conversation's loop.
type deciding struct {
	w         *watching
	at        time.Time
	gen       uint64
	continued bool

	// afterWord is not the devices' decision but whether the request ran straight on from a word heard in
	// a streaming run (afterword.go). w's audio goes on meanwhile.
	afterWord bool

	// passed is whether Home Assistant's own check of the word (D912), if it has one, let the run go on to
	// speech-to-text. ranOn is a request that ran straight on, waiting for that, and reach how far back it goes.
	passed, ranOn bool
	reach         time.Duration
}

// Confirmed is told of every wake Home Assistant confirmed, as the turn opens.
var Confirmed hook.Hook[Confirmation]

// startWatch opens a run at the wake word stage. The satellite has no call for it, so it is sent on
// Home Assistant's connection directly; everything after it, the audio, the stop and the events, is
// the satellite's as for any other run.
func (c *conversation) startWatch(phrase string) error {
	conn := c.conn.Load()
	if conn == nil || !c.vs.Subscribed() {
		return esphome.ErrNoSubscriber
	}
	return conn.Send(&api.VoiceAssistantRequest{
		Start:          true,
		Flags:          uint32(api.VoiceAssistantRequestFlag_VOICE_ASSISTANT_REQUEST_USE_WAKE_WORD),
		WakeWordPhrase: phrase,
		AudioSettings:  audioSettings(),
	})
}

// watchEvent handles what belongs to a run at the wake word stage, and reports whether it did. The rest
// goes to the turn.
func (c *conversation) watchEvent(e event) bool {
	if d := c.deciding; d != nil && d.afterWord && (e.kind == evError || ofRun(e.kind) && e.kind != evSTTStart && e.kind != evRunEnd) {
		// The run has moved on before it was known whether the request ran straight on: what it says is a
		// turn's, which opens on it now. One that could not open has said so itself.
		c.afterWord(false, 0)
		if c.phase == phaseIdle {
			e.dropped()
			return true
		}
	}
	switch e.kind {
	case evWatch:
		// Kept whether or not anything reads it yet: Home Assistant can ask for wake word audio a moment
		// after a call ends, and the first wake after that must not reach back into the call.
		if c.micBusy() {
			c.setBusyAt(c.now())
		}
		return true

	case evRunStart:
		// Whatever comes now is this run's: a run let go of before it closed has nothing more to say.
		c.staleRun = false
		c.leftRun.Store(false)
		c.endless = ""
		c.runTail, c.lateRun = false, false
		c.runURL = e.url
		return true

	case evWakeStart:
		// Home Assistant's engine is listening, so the pipeline has one and the connection works.
		if w := c.watch; w != nil && !w.closing {
			if w.timeout != nil && !w.started {
				// A question's time runs from here: what Home Assistant took to open the run and reach its
				// engine is not the engine's to make up (#795).
				w.timeout.Reset(confirmFor)
				w.waitFor = confirmFor
			}
			w.started = true
			if c.fallback {
				slog.Info("home assistant is listening for the wake word again")
			}
			c.failures, c.fallback, c.proven = 0, false, true
		}
		return true

	case evWakeEnd:
		c.heardOnHA()
		return true

	case evPeerConfirmed:
		c.peerHeardOnHA(e.text)
		return true

	case evContested:
		c.contested(e)
		return true

	case evAfterWord:
		if d := c.deciding; d != nil && d.afterWord && d.gen == e.gen {
			if e.answer && !d.passed && c.wakeWordAudio.Load() {
				// Stopping the run now would stop Home Assistant's check of the word with it, and a run of
				// the request's own is not checked: it waits for the answer.
				d.ranOn, d.reach = true, e.reach
				return true
			}
			c.afterWord(e.answer, e.reach)
		}
		return true

	case evSTTStart:
		if d := c.deciding; d != nil && d.afterWord {
			d.passed = true
			if d.ranOn {
				c.afterWord(true, d.reach)
			}
			return true
		}
		return false

	case evCancel:
		// Given up on while the devices decide: no turn opens for that wake, and its run is stopped.
		if d := c.deciding; d != nil {
			c.undecide()
			if d.continued {
				c.closeRun()
			}
		}
		return false

	case evWakeRejected:
		// Home Assistant's check of the word (D912) comes after WAKE_WORD_END, which for a confirmed wake
		// waiting on the devices' decision leaves the phase idle, where the turn's handling has nothing
		// to end. The run it rejected is stopped as a cancel stops it, and a decision now opens nothing.
		if d := c.deciding; d != nil && d.continued {
			c.undecide()
			slog.Info("Home Assistant's wake word check said no while the devices decided; not answering",
				"slot", d.w.slot+1)
			c.closeRun()
			return true
		}
		// The same for one that comes while a request run straight on waits for that run to close.
		if p := c.pending; c.phase == phaseIdle && p != nil && p.ranOn {
			slog.Info("Home Assistant's wake word check said no to a request about to open; not answering", "slot", p.slot+1)
			c.clearPending()
			c.draining = true
			c.grace = time.NewTimer(drainFor)
			return true
		}
		// One while the question is still open is its answer, a no: the question closes now rather than
		// waiting out its time, and the next is spaced out as after one not heard. It is not counted as
		// not heard (unheardWarn): the engine did hear something, and its wake word list is not at fault.
		if w := c.watch; w != nil && !w.closing && w.mode == watchConfirm {
			if !w.faint {
				c.confirmGap = min(2*c.confirmGap, confirmGapMax)
				c.nextConfirm = c.now().Add(c.confirmGap)
				c.refusedPeak = w.peak
			}
			slog.Info("Home Assistant's wake word check said no to the wake asked about", "slot", w.slot+1,
				"peak", w.peak, "faint", w.faint)
			c.closeWatch()
			return true
		}
		return false

	case evUnconfirmed:
		if w := c.watch; w != nil && !w.closing && w.mode == watchConfirm && w.faint {
			// A faint wake not heard is the setting doing its job, a TV turned down (#503): it holds
			// back no question about a wake under the threshold, and is no sign of a wake word the
			// engine doesn't list.
			slog.Info("home assistant did not hear the faint wake", "slot", w.slot+1)
			c.closeWatch()
		} else if w != nil && !w.closing && w.mode == watchConfirm {
			c.confirmGap = min(2*c.confirmGap, confirmGapMax)
			c.nextConfirm = c.now().Add(c.confirmGap)
			c.refusedPeak = w.peak
			slog.Info("home assistant did not hear the wake word", "slot", w.slot+1, "peak", w.peak,
				"next_ask_after", c.confirmGap)
			if c.unheard++; c.unheard == unheardWarn {
				slog.Warn("home assistant has heard none of the last wakes it was asked about; if real ones "+
					"were among them, check that the voice assistant's wake word is one its engine still lists",
					"asked", c.unheard)
			}
			c.closeWatch()
		}
		return true

	case evCandidate:
		c.confirm(e.slot, e.peak)
		c.dropEarly() // a question that went ahead took it over
		return true

	case evCandidateStart:
		c.claimEarly(e.slot)
		return true

	case evFaint:
		if !c.confirmFaint(e.slot, e.at, e.clarity) && e.then != nil {
			safe.Go("faint wake", e.then)
		}
		return true

	case evNeverRan:
		if c.endless != "" && c.endless == e.text {
			c.endless = ""
			// Of this turn alone: a run asked for since is its own to close.
			if c.phase != phaseIdle && c.turn.ID() == e.text {
				c.runOpen = false
				c.turnEvent(event{kind: evRunEnd})
			}
		}
		return true

	case evRunEnd:
		if c.leftRunEnds() {
			return true
		}
		c.runOpen = false
		if c.deciding != nil && c.deciding.continued {
			// The confirmed wake's run ended before the devices decided: a decision now opens nothing.
			slog.Info("the confirmed wake's run ended before the devices decided")
			c.undecide()
		}
		w := c.watch
		if w == nil {
			// A turn of the device's own (the direct brain, realtime voice) ends with its own: never the
			// let-go run's, which is still to close.
			if c.staleRun && (c.phase == phaseIdle || c.onHA()) {
				// The run let go of has closed. A turn opened since is still waiting on its own.
				c.staleRun = false
				if c.phase != phaseIdle {
					slog.Debug("the wake word run let go of has closed")
					return true
				}
			}
			return false
		}
		c.dropWatch()
		switch {
		case !w.closing && !w.started:
			// Ended before its engine was ever listening, and without saying why.
			c.failed("the run ended before listening", false)
		case (!w.closing || w.byHA) && c.now().Sub(w.at) < briefRun:
			// Ended by Home Assistant almost as soon as it began: the next waits, or a pipeline that ends
			// every run at once would have them opened back to back.
			c.retryAt = later(c.retryAt, c.now().Add(briefRun))
		}
		// What was held back for the run to close: a turn asked for meanwhile.
		c.startPending()
		return true

	case evError:
		if c.deciding != nil && c.deciding.continued && c.watch == nil {
			// The confirmed wake's run failed while the devices decided: no turn is open to fail with it,
			// and Home Assistant ends the run itself. A decision now opens nothing.
			slog.Info("the confirmed wake's run ended while the devices decided", "code", e.code)
			c.undecide()
			return true
		}
		w := c.watch
		if w == nil && c.phase == phaseIdle && c.draining && !localErrors[e.code] {
			// A run told to stop: whatever it ends with is how it took that, and a turn waiting on it still
			// opens.
			slog.Debug("a stopped run ended", "code", e.code)
			return true
		}
		if w == nil {
			// The end of a run at the wake word stage that was let go of before it closed: nothing failed,
			// and a turn opened since must not end for it. A run a turn opens never reaches the wake word
			// stage, so these codes cannot be its own.
			if c.staleApplies() && !localErrors[e.code] || ordinaryWakeErrors[e.code] {
				slog.Debug("an earlier wake word run's error", "code", e.code, "phase", c.phase)
				return true
			}
			return false
		}
		if w.closing {
			// Told to stop: whatever it ends with is how it took that, not a failure of Home Assistant's.
			slog.Debug("a stopped wake word run ended", "code", e.code)
			return true
		}
		w.byHA = true
		switch {
		case ordinaryWakeErrors[e.code]:
			slog.Debug("wake word run ended", "code", e.code)
		case e.code == errDuplicate:
			// When two devices both ask Home Assistant to confirm the same wake word (#832), the fainter
			// one's score drops below ConfirmAt first and reaches Home Assistant first, so the clearer
			// one's question comes back as a duplicate while the fainter one waits in the nearest-device
			// contest. If a house peer had an active unsure or confirmed wake for this word, Home Assistant
			// heard the word: join the decision rather than hand it to whichever device asked first.
			if c.promoteCandidateOnDuplicate(w) {
				return true
			}
			// Another device heard the same word first.
			slog.Info("another device answered first", "slot", w.slot+1)
			c.leds.Busy().Flash(led.WorkElsewhere, yieldFlash)
		case missingWakeEngine[e.code]:
			c.failed("home assistant's pipeline has no wake word engine: "+e.msg, true)
		default:
			c.failed("wake word run failed: "+e.code+" "+e.msg, false)
		}
		// Home Assistant ends the run itself after an error; its RUN_END is what closes it here.
		c.endWatch()
		return true

	case evPending:
		// Waited long enough for a run told to stop: it is taken as closed, and what it still sends is
		// stale.
		if w := c.watch; w != nil && w.closing {
			c.dropWatch()
			c.runOpen = false
			c.staleRun = true
		} else if w == nil && c.draining && c.runOpen {
			// The same for one closeRun stopped, which a turn has been waiting on.
			c.runOpen = false
			c.staleRun = true
			c.runTail = c.runTail || c.pending != nil // nor is what it heard that turn's
		}
		return false
	}
	return false
}

// leftRunFor is how long a turn waits for its own run to start once the end of one from before the
// connection has come.
const leftRunFor = 2 * time.Second

// leftRunEnds is whether a RUN_END is that of a run from before this connection, which ends nothing here.
//
// Home Assistant keeps a satellite's run open when the connection goes, as it does when an update restarts
// the device, and closes it when the next one is asked for: its RUN_END comes first, then the new run's
// RUN_START. Taken for the new run's end, it had the device give that up while Home Assistant kept it open,
// so every try after it ended the same way, and so did the next request, however much later (#1472).
//
// Home Assistant ends no run it has not started, but for one: a wake word its setup asked for is answered
// with a RUN_END alone. So a turn is ended after all when its run does not start in leftRunFor.
func (c *conversation) leftRunEnds() bool {
	w := c.watch
	switch {
	case !c.leftRun.Load() || !c.runOpen:
		return false
	case w != nil && (w.started || w.byHA):
		return false
	case w == nil && c.phase != phaseIdle && !c.onHA():
		return false
	case w == nil && c.phase == phaseIdle && !c.draining:
		return false // the run of a turn given up before it started: nothing else would close it
	}
	c.leftRun.Store(false)
	slog.Info("home assistant closed a voice run from before this connection", "phase", c.phase)
	if c.phase != phaseIdle {
		id := c.turn.ID()
		c.endless = id
		time.AfterFunc(leftRunFor, func() { c.post(event{kind: evNeverRan, text: id}) })
	}
	return true
}

// failed notes a run that went wrong: the device listens for itself until another has worked, and the
// next is tried after a wait that grows with every failure in a row.
func (c *conversation) failed(why string, missing bool) {
	c.failures++
	wait, most := retryShort, retryShortMax
	if missing {
		wait, most = retryLong, retryLongMax
	}
	for range min(c.failures-1, 10) {
		wait *= 2
	}
	wait = min(wait, most)
	c.retryAt = c.now().Add(wait)
	c.proven = false
	if !c.fallback {
		slog.Warn("listening for the wake word on the device instead", "why", why, "retry_in", wait)
	} else {
		slog.Info("home assistant wake word still unavailable", "why", why, "retry_in", wait)
	}
	c.fallback = true
}

// heardOnHA is Home Assistant's engine hearing the word. The run goes on to speech-to-text by itself,
// so the turn opens on it rather than starting another.
func (c *conversation) heardOnHA() {
	w := c.watch
	if w == nil || w.closing {
		return
	}
	if w.mode == watchStream && waitsForWord(w.slot) && !c.micBusy() {
		slog.Info("home assistant heard the wake word", "slot", w.slot+1, "mode", w.mode, "local_peak", w.peak)
		c.watch = nil
		c.listenAfterWord(w)
		return
	}
	// Heard: the claim the devices' decision makes stands in for the unsure one, unless nothing is
	// claimed after all (no decision to put it through, or the microphones taken since).
	settled := w.settled
	w.settled = nil
	c.dropWatch()
	if confirmedContest.Load() == nil || c.micBusy() || w.mode != watchConfirm || w.faint {
		if settled != nil {
			settled(false)
		}
	}

	// A call or a talk through a camera began after the run did: whatever was heard was not somebody
	// in the room asking.
	if c.micBusy() {
		slog.Info("home assistant heard the wake word with the microphones cut or busy, ignored")
		c.closeRun()
		return
	}
	slog.Info("home assistant heard the wake word", "slot", w.slot+1, "mode", w.mode, "local_peak", w.peak)
	if w.mode == watchConfirm {
		c.confirmGap, c.nextConfirm, c.unheard, c.refusedPeak = 0, time.Time{}, 0, 0
	}

	if w.mode == watchConfirm && !w.faint && c.contestConfirmed(w, settled, true) {
		return
	}
	if w.mode == watchConfirm && w.faint {
		// A faint win waited on Home Assistant, and a device that heard the word clearly better may
		// have claimed it meanwhile (#944): that one answers, and this run gives way as a lost contest
		// does.
		if f := faintBeaten.Load(); f != nil {
			if by, theirs, beaten := (*f)(w.from); beaten {
				slog.Info("nearest device: another heard it better while home assistant was asked",
					"by", by, "score", math.Round(theirs*10)/10, "slot", w.slot+1)
				c.leds.Busy().Flash(led.WorkElsewhere, yieldFlash)
				c.closeRun()
				return
			}
		}
	}
	c.answerHeard(w, true)
}

// contestConfirmed puts a candidate wake w into feature/nearest's decision (#685, #832) and reports
// whether it did. continued says whether Home Assistant's run is already open on speech-to-text (true when
// this device's own watch heard the word; false when another device's did, so winning opens a fresh run
// with no wake phrase).
func (c *conversation) contestConfirmed(w *watching, settled func(bool), continued bool) bool {
	f := confirmedContest.Load()
	if f == nil {
		return false
	}
	c.decided++
	gen, slot, from, clarity, mean := c.decided, w.slot, w.from, w.clarity, w.mean
	if !w.heard.IsZero() {
		from = w.heard
	}
	c.deciding = &deciding{w: w, at: c.now(), gen: gen, continued: continued}
	safe.Go("confirmed wake claim", func() {
		(*f)(slot, from, clarity, mean, settled, func(answer, claimed, overTurn bool) {
			c.post(event{kind: evContested, gen: gen, answer: answer, claimed: claimed, overTurn: overTurn})
		})
	})
	return true
}

// peerHeardOnHA promotes an open candidate confirmation run into the nearest-device decision when a house
// peer's claim arrives already confirmed by Home Assistant (#832).
func (c *conversation) peerHeardOnHA(word string) {
	w := c.watch
	if w == nil || w.closing || w.mode != watchConfirm || w.faint {
		return
	}
	// The other device's claim names the word without a trial version on the end (wakeword.SharedName),
	// as feature/nearest compares them; an older release's names it whole, which SharedName leaves the
	// same or brings to the same.
	if id := c.wordID(w.slot); word != "" && id != "" && wakeword.SharedName(word) != wakeword.SharedName(id) {
		return
	}
	if confirmedContest.Load() == nil || c.micBusy() {
		return
	}
	settled := w.settled
	w.settled = nil
	c.closeWatch()
	c.confirmGap, c.nextConfirm, c.unheard, c.refusedPeak = 0, time.Time{}, 0, 0
	slog.Info("another device's wake was confirmed by home assistant, joining the decision",
		"slot", w.slot+1, "local_peak", w.peak)
	c.contestConfirmed(w, settled, false)
}

// promoteCandidateOnDuplicate promotes w into the nearest-device decision when Home Assistant refused w as
// a duplicate of another house peer's candidate or confirmed wake (#832).
func (c *conversation) promoteCandidateOnDuplicate(w *watching) bool {
	if w == nil || w.mode != watchConfirm || w.faint || confirmedContest.Load() == nil || c.micBusy() {
		return false
	}
	since := w.at
	if !w.heard.IsZero() {
		since = w.heard
	}
	active, _ := c.peerWakeState(w.slot, since.Add(-3*time.Second))
	if !active {
		return false
	}
	settled := w.settled
	w.settled = nil
	c.endWatch()
	c.confirmGap, c.nextConfirm, c.unheard, c.refusedPeak = 0, time.Time{}, 0, 0
	slog.Info("home assistant already heard this wake on another device, joining the decision",
		"slot", w.slot+1, "local_peak", w.peak)
	return c.contestConfirmed(w, settled, false)
}

// contested is the devices' decision on a wake Home Assistant confirmed: the turn opens here, or the
// run is given up to the device that answers. One for a wake whose run has since ended, or that a turn
// asked for here took over, is too late to open anything.
func (c *conversation) contested(e event) {
	d := c.deciding
	if d == nil || d.gen != e.gen {
		slog.Debug("a late nearest-device decision on a confirmed wake, ignored", "answer", e.answer)
		return
	}
	c.undecide()
	d.w.weighed = e.claimed
	d.w.overTurn = e.overTurn
	if !e.answer {
		slog.Info("another device answers the wake home assistant confirmed", "slot", d.w.slot+1)
		c.leds.Busy().Flash(led.WorkElsewhere, yieldFlash)
		if d.continued {
			c.closeRun()
		}
		return
	}
	if c.micBusy() {
		slog.Info("home assistant heard the wake word with the microphones cut or busy, ignored")
		if d.continued {
			c.closeRun()
		}
		return
	}
	c.answerHeard(d.w, d.continued)
}

// answerHeard opens the turn for a wake Home Assistant confirmed, either on w's open run (continued) or on
// a fresh run with no wake phrase once another device's run heard the word (#832).
func (c *conversation) answerHeard(w *watching, continued bool) {
	// As the device's own wake word does (Voice.open): a word said over a ringing alarm or timer
	// silences it first.
	if ring.IsSounding() && ring.Silence() {
		slog.Info("wake word over a ring, silencing it")
	}
	n := nextTurn{slot: w.slot, woke: true, at: c.now(), continued: continued, afterWatch: !continued, overTurn: w.overTurn}
	if w.mode == watchConfirm {
		// The request went on from the word while Home Assistant was asked: the turn reaches back to
		// when the device scored it (historyFor, #477, #832).
		n.at, n.confirmed, n.candidate, n.peak = w.from, true, !w.faint, w.peak
		n.wordEnded = w.ended
	}
	if w.weighed {
		n.clarity = wakeClarity{dB: w.clarity, measured: true}
	}
	if !c.start(n) && continued {
		c.closeRun()
	}
}

// closeRun stops a run that opened no turn, and holds anything new back until it has closed.
func (c *conversation) closeRun() {
	c.send("stop", c.ha.Stop)
	c.stoppedAt = c.now()
	c.draining = true
	if c.grace == nil {
		c.grace = time.NewTimer(graceStart)
	}
}

// isAddonSlot reports whether slot is currently running a wake1 add-on wake word, which Home
// Assistant's wake word verifier does not have a model for.
func (c *conversation) isAddonSlot(slot int) bool {
	return strings.HasPrefix(c.wordID(slot), wake.AddonPrefix)
}

// confirm asks Home Assistant about a wake the device was not sure of. Only the first slot's: a run at
// the wake word stage carries no phrase (openWatch), which reaches the first pipeline.
func (c *conversation) confirm(slot int, peak float64) {
	on := config.Get().Wake.OnHA
	switch {
	case !on.Confirm || slot != 0 || c.isAddonSlot(slot):
		return
	case c.phase != phaseIdle || c.watch != nil || c.deciding != nil || c.pending != nil || c.draining || c.grace != nil:
		slog.Debug("wake candidate not asked about, busy", "slot", slot+1, "phase", c.phase)
		return
	case !c.ha.Ready() || !haAnswers(slot) || c.micBusy():
		return
	case c.now().Before(c.retryAt):
		slog.Debug("wake candidate not asked about, home assistant unavailable", "slot", slot+1)
		return
	case !c.busyAt.IsZero() && c.now().Sub(c.busyAt) < mic.Confirming+time.Second:
		// What would go up starts two seconds back, and the microphones were a call's or a camera's then.
		slog.Debug("wake candidate not asked about, the microphones were busy just now", "slot", slot+1)
		return
	case c.now().Before(c.nextConfirm) && !(c.refusedPeak > 0 && peak >= c.refusedPeak+confirmStronger):
		slog.Debug("wake candidate not asked about, asked too recently", "slot", slot+1)
		return
	}
	if c.now().Before(c.nextConfirm) {
		slog.Info("wake candidate asked about before the wait: clearly stronger than the one turned down",
			"slot", slot+1, "peak", peak, "refused_peak", c.refusedPeak)
	}
	if c.confirmGap == 0 {
		c.confirmGap = confirmGapMin
	}
	now := c.now()
	if e := c.early; e != nil && e.slot == slot {
		if _, peerConf := c.peerWakeState(slot, e.at.Add(-600*time.Millisecond)); peerConf && confirmedContest.Load() != nil {
			c.early = nil
			w := &watching{
				mode: watchConfirm, slot: slot, peak: peak, at: now, from: now,
				clarity: e.clarity, mean: e.mean, heard: e.at,
			}
			c.confirmGap, c.nextConfirm, c.unheard, c.refusedPeak = 0, time.Time{}, 0, 0
			slog.Info("another device's wake was already confirmed by home assistant, joining the decision",
				"slot", slot+1, "local_peak", peak)
			c.contestConfirmed(w, e.settled, false)
			return
		}
	}
	c.nextConfirm = now.Add(c.confirmGap)
	c.openWatch(watchConfirm, slot, peak)
	if e := c.early; e != nil && e.slot == slot {
		// Told of as its score went over: the question keeps that claim, and the clarity it was made with.
		c.early = nil
		c.watch.clarity, c.watch.mean, c.watch.settled = e.clarity, e.mean, e.settled
		// Its claim is dated then too, as the word was heard, not now that the score has fallen away.
		c.watch.heard = e.at
		return
	}
	c.watch.mean = math.NaN()
	if c.source != nil {
		c.watch.clarity, c.watch.mean = c.source.Standout(claimSpan), c.source.StandoutMean(claimSpan)
	}
	if f := askingClaim.Load(); f != nil {
		c.watch.settled = (*f)(slot, c.watch.clarity, c.watch.mean)
	}
}

// mayConfirm is whether a candidate could be asked about now, as confirm would: what claimEarly asks
// before telling the others of one.
func (c *conversation) mayConfirm(slot int) bool {
	on := config.Get().Wake.OnHA
	switch {
	case !on.Confirm || slot != 0 || c.isAddonSlot(slot):
		return false
	case c.phase != phaseIdle || c.watch != nil || c.deciding != nil || c.pending != nil || c.draining || c.grace != nil:
		return false
	case !c.ha.Ready() || !haAnswers(slot) || c.micBusy():
		return false
	case c.now().Before(c.retryAt), c.now().Before(c.nextConfirm):
		return false
	case !c.busyAt.IsZero() && c.now().Sub(c.busyAt) < mic.Confirming+time.Second:
		return false
	}
	return true
}

// confirmFaint asks Home Assistant about a wake over the threshold that this device won with a low
// nearest-device score (#503), heard at at, and reports whether it did. One that can't be asked opens as
// any wake does, so nothing said to the device is lost to the setting: unlike confirm, the spacing between
// questions doesn't hold it back, since a wake over the threshold is not a steady sound near the word.
func (c *conversation) confirmFaint(slot int, at time.Time, heard wakeClarity) bool {
	switch {
	case slot != 0 || config.Get().Wake.OnHA.FaintBelow() <= 0 || c.isAddonSlot(slot):
		return false
	case c.phase != phaseIdle || c.watch != nil || c.deciding != nil || c.pending != nil || c.draining || c.grace != nil:
		slog.Info("faint wake not asked about, busy; answering it", "phase", c.phase)
		return false
	case !c.ha.Ready() || !haAnswers(slot) || c.micBusy() || c.now().Before(c.retryAt):
		slog.Info("faint wake not asked about, home assistant can't be; answering it")
		return false
	case !c.busyAt.IsZero() && c.now().Sub(c.busyAt) < mic.Confirming+time.Second:
		return false
	}
	// The spacing between questions is the ordinary candidates' own: a faint ask leaves it as it was.
	c.openWatch(watchConfirm, slot, 0)
	c.watch.faint, c.watch.from, c.watch.ended = true, at, c.wordEndedAt(slot, at)
	// Measured as the wake was claimed: the turn Home Assistant opens on reports it.
	c.watch.clarity, c.watch.weighed = heard.dB, heard.measured
	return true
}

// consider opens a streaming run when one should be open and none is, closes one that should not be,
// and says whether Home Assistant is listening for the first slot's word. It runs after every event and once a
// second, so a mute, a call or a change of setting reaches the stream without needing an event of its
// own.
func (c *conversation) consider() {
	if e := c.early; e != nil && (c.now().Sub(e.at) > earlyFor || c.phase != phaseIdle) {
		// No question came: the word went over the threshold after all, and its own claim stands in,
		// or it fell away too low or was not asked about.
		c.dropEarly()
	}
	defer func() {
		w := c.watch
		c.hears.Store(w != nil && w.mode == watchStream && !w.closing && c.proven)
	}()

	if c.watch == nil {
		if d := c.deciding; d != nil {
			// Nothing else opens while the devices decide on a confirmed wake, and a decision lost on its
			// way gives that run up rather than hold the device for good.
			if c.now().Sub(d.at) > decideMost {
				slog.Warn("no nearest-device decision on the confirmed wake, giving it up", "slot", d.w.slot+1)
				c.undecide()
				if d.continued {
					c.closeRun()
				}
			}
			return
		}
		// The cheap questions first: this runs on every event, a reply's audio included.
		switch {
		case c.phase != phaseIdle, c.pending != nil, c.draining, c.grace != nil:
			return
		case !config.Get().Wake.OnHA.Stream:
			return
		case c.runOpen && c.now().Sub(c.stoppedAt) < drainFor:
			// The last run has yet to close, and its RUN_END would end this one.
			return
		case c.now().Before(c.retryAt):
			return
		case !c.ha.Ready():
			c.runOpen, c.proven = false, false
			return
		case !c.mayStream():
			return
		}
		c.openWatch(watchStream, 0, 0)
		return
	}

	w := c.watch
	switch {
	case !c.ha.Ready():
		slog.Info("home assistant went away, the wake word is the device's again")
		c.dropWatch()
		c.runOpen, c.proven = false, false
	case w.closing && c.now().Sub(c.stoppedAt) > drainFor:
		// Its RUN_END never came. If it still does, it is stale.
		c.dropWatch()
		c.runOpen = false
		c.staleRun = true
	case w.mode == watchStream && !w.closing && !w.started && c.now().Sub(w.at) > startFor:
		c.failed("home assistant never said it was listening", false)
		c.closeWatch()
	case !w.closing && (c.micBusy() || w.mode == watchStream && !c.mayStream()):
		c.closeWatch()
	}
}

// mayStream is whether the microphones may go to Home Assistant now, all the time the device is idle.
func (c *conversation) mayStream() bool {
	return config.Get().Wake.OnHA.Stream && haAnswers(0) && !c.micBusy()
}

// haAnswers is whether a slot's wake word is answered by Home Assistant's pipeline: not when the direct
// brain answers, nor for a word chosen for realtime voice or an add-on (backendFor) or to call a contact
// (wakecall.go). Home Assistant hearing a word is a turn on its pipeline, so it is never asked to listen
// for one of those.
func haAnswers(slot int) bool {
	if config.Get().Brain.Direct() {
		return false
	}
	w := config.Get().Wake.Words
	return !(slot >= 0 && slot < len(w) && (w[slot].Realtime || w[slot].Talk != "" || w[slot].CallContact != ""))
}

// micBusy is the microphones being cut or somebody else's: a call, a talk through a camera, or takes
// being recorded. A test sets busy in its place.
func (c *conversation) micBusy() bool {
	if c.busy != nil {
		return c.busy()
	}
	if phone.Get().Busy() || micTaken() {
		return true
	}
	muted, err := c.muted()
	return err == nil && muted
}

// openWatch starts a run at the wake word stage and the audio that goes with it: from now on when
// streaming, the last two seconds and then from now on when confirming.
//
// The run carries no wake word phrase, as ESPHome's own satellites send none for one. Home Assistant
// notes the phrase its engine heard and, given the same one again in the run, refuses it as a second
// device hearing the word: no phrase means the first pipeline, and nothing to refuse.
func (c *conversation) openWatch(mode watchMode, slot int, peak float64) {
	watch := c.ha.watch
	c.send("wake word run", func() error { return watch("") })
	c.runOpen = true

	w := &watching{mode: mode, slot: slot, peak: peak, at: c.now()}
	w.from = w.at
	var history time.Duration
	if mode == watchConfirm {
		history = mic.Confirming
		w.timeout, w.waitFor = time.NewTimer(confirmStartFor), confirmStartFor
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.stop = cancel
	c.watch = w
	frames, pre, unlisten := c.source.ListenHistory("wake word on home assistant", history)
	safe.Go("wake word audio", func() {
		defer unlisten()
		c.watchAudio(ctx, pre, frames)
	})

	if mode == watchConfirm {
		slog.Info("asking home assistant about a wake", "slot", slot+1, "peak", peak)
	} else {
		slog.Debug("listening for the wake word on home assistant")
	}
}

// closeWatch tells Home Assistant to stop listening, and waits for its RUN_END.
func (c *conversation) closeWatch() {
	c.endWatch()
	c.send("stop wake word run", c.ha.Stop)
	c.stoppedAt = c.now()
}

// endWatch stops the audio of a run that is ending, which stays the open run until it has closed.
func (c *conversation) endWatch() {
	w := c.watch
	if w == nil || w.closing {
		return
	}
	w.closing = true
	w.settle(false)
	w.stop()
	if w.timeout != nil {
		w.timeout.Stop()
	}
	if c.stoppedAt.Before(w.at) {
		c.stoppedAt = c.now()
	}
}

// dropWatch forgets the run, whatever state it was in.
func (c *conversation) dropWatch() {
	w := c.watch
	if w == nil {
		return
	}
	w.settle(false)
	w.stop()
	if w.timeout != nil {
		w.timeout.Stop()
	}
	c.watch = nil
}

// watchTimeout is the confirming run's deadline, nil when there is none to wait on.
func (c *conversation) watchTimeout() <-chan time.Time {
	if w := c.watch; w != nil && w.timeout != nil && !w.closing {
		return w.timeout.C
	}
	return nil
}

// confirmChunk is how much of what came before goes in one message, in samples: the queue to Home
// Assistant is sized for frames, and two seconds at once would overflow it. A turn's history goes in
// the same pieces (sendHistory), well under the 65515 bytes one encrypted message carries (#728).
const confirmChunk = mic.Rate / 2

// watchAudio sends the microphones to a run at the wake word stage until told to stop. Nothing is sent
// while a call or a talk through a camera has them.
func (c *conversation) watchAudio(ctx context.Context, pre []int16, frames <-chan []int16) {

	var buf []byte
	send := func(samples []int16) {
		buf = buf[:0]
		for _, s := range samples {
			buf = append(buf, byte(s), byte(s>>8))
		}
		c.sendAudio(c.ha, buf)
	}
	for len(pre) > 0 {
		n := min(len(pre), confirmChunk)
		send(pre[:n])
		pre = pre[n:]
	}
	for {
		select {
		case <-ctx.Done():
			return
		case frame, ok := <-frames:
			if !ok {
				return
			}
			if c.busy == nil && (phone.Get().Busy() || micTaken()) {
				continue
			}
			send(frame)
		}
	}
}

// CandidateStarting is a wake's score going over the confirm threshold, before it is known whether it
// stays under the word's own: the other devices are told of it at once (#685).
func (v *Voice) CandidateStarting(slot int) {
	if micTaken() {
		return
	}
	v.turn.post(event{kind: evCandidateStart, slot: slot})
}

// Candidate is a wake the device's own engine was not sure of, to be asked about when confirming is on.
func (v *Voice) Candidate(slot int, peak float64) {
	if micTaken() {
		return
	}
	v.turn.post(event{kind: evCandidate, slot: slot, peak: peak})
}

// WokeFaint is WokeAt for a wake word this device won with a low nearest-device score (feature/nearest,
// #503): Home Assistant is asked to hear it too before the turn opens, and when it can't be, the turn
// opens as WokeClear's does.
//
// Not over a ringing alarm or timer: the ring is what made the word sound faint, Home Assistant may not
// hear it over the ring either, and a wake word over a ring has always silenced it.
func (v *Voice) WokeFaint(slot int, at time.Time, dB float64) {
	v.wokeFaint(slot, at, dB, false)
}

// WokeFaintOver is WokeFaint for a wake word won while a device in the contest had a turn running
// (#102): when Home Assistant cannot be asked and the turn opens directly, it opens without wake word
// audio.
func (v *Voice) WokeFaintOver(slot int, at time.Time, dB float64) {
	v.wokeFaint(slot, at, dB, true)
}

func (v *Voice) wokeFaint(slot int, at time.Time, dB float64, overTurn bool) {
	fallback := func() {
		if f := faintAnswered.Load(); f != nil {
			if by, theirs, beaten := (*f)(at); beaten {
				slog.Info("nearest device: another heard it better before the faint wake opened", "by", by, "score", math.Round(theirs*10)/10)
				return
			}
		}
		if overTurn {
			v.WokeOver(slot, at, dB, time.Time{})
			return
		}
		v.WokeClear(slot, at, dB)
	}
	if micTaken() || slot != 0 || wakeCallApplies(slot) || ring.IsSounding() {
		fallback()
		return
	}
	v.turn.post(event{kind: evFaint, slot: slot, at: at, clarity: wakeClarity{dB: dB, measured: true},
		then: fallback})
}

// WakeOnHAChanged says a Home Assistant wake word setting changed, so a stream starts or stops now
// rather than at the next look a second later.
func (v *Voice) WakeOnHAChanged() { v.turn.post(event{kind: evWatch}) }

// HomeAssistantHears is whether Home Assistant is listening for a slot's wake word, so a wake the
// device was not sure of is not asked about as well.
func (v *Voice) HomeAssistantHears(slot int) bool { return slot == 0 && v.turn.hears.Load() }
