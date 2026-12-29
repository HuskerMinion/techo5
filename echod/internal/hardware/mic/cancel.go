package mic

import (
	"log/slog"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/aec"
	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
)

// cancelTaps is how far the filter reaches, in samples, so 64 ms of tail. Not a setting: measured on
// this enclosure, cancellation rises with every tap available — 16.5 dB at 256, 18.6 at 512, 23.0 at
// 1024, 27.2 at 2048 — so there is no room-dependent best value to look for, only what the device can
// afford. This costs 6.4% of a core, and only while something is playing.
const cancelTaps = 1024

// cancelTapsJack is the filter's reach while the sound leaves by the headphone jack, 256 ms. A
// powered speaker on the jack sits across the room, not a few centimeters from the microphones, and
// its echo comes back late and spread out: measured on a Dot driving a portable speaker over AUX
// (2026-11-15, white noise, the seven microphones averaged), the path peaks at 22-33 ms and holds 90%
// of its energy by 88 ms and 99% by 185 ms. An ideal filter takes 7 dB off it at 1024 taps, 13 at
// 2048 and 19 at 4096, while a fixed delay in front of 1024 taps buys only 1.5 dB: the filter was too
// short, not too late. The capture replayed through this filter, six seconds of noise, gave 8.6, 14.5
// and 15.4 dB, the last still rising. On the device, replies and sounds had 6-8 dB taken off before,
// and a song 20.8 after. The filter's cost grows with its length, so this is about four times
// cancelTaps' 6.4% of a core, and only while the jack plays, on the builds where longJack is set.
const cancelTapsJack = 4096

// LongEchoPath reports whether playback currently leaves by a path whose echo needs cancelTapsJack:
// the speaker package sets it to "the output is the headphone jack". Nil, as in tests and tools that
// never start a speaker, keeps cancelTaps. Read when a run starts, never during one.
var LongEchoPath func() bool

// tapsWanted is the filter length for the run about to start.
func tapsWanted() int {
	if longJack && LongEchoPath != nil && LongEchoPath() {
		return cancelTapsJack
	}
	return cancelTaps
}

// cancelMu is how fast the filter adapts. It still takes 10 dB off the music within half a second of a
// reply, and keeps what it learned between replies, so the first second is not where it matters.
//
// Faster leaves less music between words but costs the voice over it. Measured on 127 wake word takes
// laid over a Dot's recorded music at 10 dB under its echo: 36 caught at 0.5, 72 at 0.1, 74 at 0.05,
// 66 at 0.02, with 2 dB more music left at 0.1 than at 0.5. Pausing the learning while somebody talks
// did not help (35 caught), which points at the fast learning itself bending the voice rather than at
// what it learns from it.
const cancelMu = 0.1

// refQuiet is the mean square per sample, at int16 scale, below which the loopback counts as silence.
// About -76 dBFS. Below it there is no echo to remove, so the filter is skipped entirely and the frame
// costs nothing — which is what keeps this free on an idle device. It has to sit well under a
// radio at a quiet volume: measured at -50 dBFS on the loopback, which a -60 dBFS gate flapped on
// every second, resetting the canceller each time.
const refQuiet = 1e-7 * 32768 * 32768 / 4

// refHold is how long the filter keeps running after the loopback goes quiet, in samples.
//
// Speech is full of gaps, and without this the gate flaps between every word. That is not only untidy:
// the room is still ringing with the echo of the word that just played, and the measured tail here runs
// past 100 ms, so disengaging on the gap stops canceling exactly as that tail arrives. A second
// covers it with room to spare, and rides across the pauses in a radio talk show.
const refHold = Rate

const (
	// nearMinMS is the absolute minimum output mean square per sample (at int16 scale, about
	// -58 dBFS) to count as near-end speech, preventing faint rustles in a dead-quiet room from
	// triggering. It, nearMinFloorMS and nearOverRef are the levels of every board that has none of
	// its own (nearLevels, boardNear).
	nearMinMS = 1.6e-6 * 32768 * 32768

	// nearMinFloorMS is the lowest value the adaptive room noise floor may drop to (about -64 dBFS),
	// preventing digital zeros (such as a muted microphone) from collapsing the floor while still
	// letting quiet across-the-room speech (-46 to -51 dBFS) clear +10 dB over a quiet room.
	nearMinFloorMS = 4e-7 * 32768 * 32768

	// nearOverFloor is how far output power must exceed the adaptive local room noise floor to
	// count as near-end speech: +10 dB (10x power), matching phone/call.go's farEndOver.
	nearOverFloor = 10.0

	// nearFloorFall and nearFloorRise control how fast the adaptive room floor follows the room
	// per 20 ms frame: quick down (ignoring single muted frames) and slow up (~10% per second,
	// matching phone/call.go's farEndRise, so speech does not pull the floor up).
	nearFloorFall = 0.25
	nearFloorRise = 1.002

	// nearWinFrames is the short sliding window length (20 frames = 400 ms at 20 ms/frame),
	// aligned with a typical ~0.4 s wake or hang-up word ("Stop"). Comparing output power to
	// echo-estimate power over this window averages out syllable-by-syllable far-end fluctuations
	// and naturally spans past the 64 ms filter reach (covering late room tails) without
	// peak-hold inflation on steady speech.
	nearWinFrames = 20

	// nearOverLeak is how far the 400 ms output-to-echo ratio must rise above the canceller's
	// learned pure-echo residual ratio (leak) to count as near-end speech: +6 dB (4x power).
	nearOverLeak = 4.0

	// nearMinLeak and nearMaxLeak bound the learned pure-echo residual ratio (outWin / estWin
	// on built-in, outWin / inWin on WebRTC). The floor (-20 dB, making 4*leak = -14 dB) keeps
	// brief speaker distortion dips on high-ERLE runs from looking like near-end speech, while
	// still catching quiet near-end speech (-32 to -38 dBFS over loud far-end echo). The ceiling
	// (-6 dB) caps the converged bar at 0 dB when convergence is marginal (~8 dB ERLE).
	nearMinLeak     = 0.010 // -20 dB
	nearMaxLeak     = 0.25  // -6 dB
	nearDefaultLeak = 0.063 // ~ -12 dB (used before leak is seeded or in stateless frame checks)

	// nearLeakFall, nearLeakRise, and nearLeakRiseSlow control how fast the echo-leakage
	// baseline tracks the 400 ms window ratio per 20 ms frame: quick down as cancellation
	// improves, slow up (~+0.9 dB/s) on gradual echo drift below the near-speech bar so word
	// onsets and brief far-end fluctuations cannot pull the baseline up, and very slow up
	// (~+0.2 dB/s) while near-end speech is active or held.
	nearLeakFall     = 0.25
	nearLeakRise     = 1.004
	nearLeakRiseSlow = 1.001

	// nearOverRef is the fallback output-to-reference power ratio when the filter has not yet
	// reached sustained convergence: +30 dB (1000x power), leaving 6 dB headroom above the +24 dB
	// maximum physical speaker-to-mic coupling allowed by aec.dtdMaxColdGainSq (including louder
	// far-end words and room reflections) while still passing #484's quiet-reference near-end
	// speech (~-32 dBFS over -66 dBFS reference = +34 dB).
	nearOverRef = 1000.0

	// nearWebRTCRatio is the fraction of input (or recent echo-tail) power surviving WebRTC's
	// canceller that counts as near-end speech on a converged run: -6 dB (0.25x). WebRTC's
	// suppressor can attenuate and phase-shift near-end speech, making sample-by-sample (mic - out)^2
	// unreliable, while pure far-end echo sits 20-45 dB down (outMS / inMS <= 0.01).
	nearWebRTCRatio = 0.25

	// nearTailDecay is the per-20 ms decay factor for the recent echo and reference power envelopes
	// (-1.55 dB per frame, about -7.7 dB per 100 ms), preventing late room reverberation tails beyond
	// the 64 ms filter reach from looking like near-end speech right after a loud far-end syllable.
	nearTailDecay = 0.70

	// nearBuiltinConvDB and nearWebRTCConvDB are the sustained ERLE thresholds (dB) required before
	// each engine is treated as converged for NearOverEcho. WebRTC's bar (10 dB) sits strictly above
	// its 6 dB nearWebRTCRatio so 3-6 dB warmup frames cannot false-trigger.
	nearBuiltinConvDB = 8.0
	nearWebRTCConvDB  = 10.0

	// nearConvFrames is how many consecutive active frames (300 ms at 20 ms/frame) ERLE must stay
	// at or above the convergence threshold before marking the canceller converged.
	nearConvFrames = 15

	// nearConvHold is how long sustained convergence remains valid after the last qualifying frame,
	// bridging a local user's utterance (whose own energy pulls running ERLE down) without carrying
	// stale all-time peak ERLE indefinitely.
	nearConvHold = 5 * time.Second
	// nearConvFailDB and nearConvFailFrames: a filter whose output is louder than the mic (ERLE below
	// -1 dB) for this many frames in a row on playback has stopped cancelling, and loses its
	// convergence at once rather than holding it for nearConvHold.
	nearConvFailDB     = -1.0
	nearConvFailFrames = 3

	// nearFrames is how many consecutive 20 ms frames (40 ms) must show near-end dominance before
	// NearOverEcho latches, rejecting single-frame clicks or pops.
	nearFrames = 2

	// nearHold is how long NearOverEcho stays true after the last near-end frame: long enough to
	// span from a wake or stop word's energy peak to its detection firing.
	nearHold = 1200 * time.Millisecond
	// nearClockSlack is how far a caller's clock read may trail the nearAt store (another
	// goroutine, a few frames at most) and still count as inside nearHold.
	nearClockSlack = 100 * time.Millisecond
)

// cancelEpoch is the monotonic reference time for nearAt and convAt, avoiding wall-clock NTP steps.
var cancelEpoch = time.Now()

// monoNS converts t to nanoseconds relative to cancelEpoch (offset by +1 so zero always means unset).
// When t comes from time.Now(), Go uses its monotonic clock reading and ignores wall-clock adjustments.
func monoNS(t time.Time) int64 {
	return t.Sub(cancelEpoch).Nanoseconds() + 1
}

// canceller subtracts the playback loopback from one fixed acoustic path, and replaces the mix while it
// runs.
//
// The path it reads cannot move: the filter learns one path from the speaker, and the beamformer steers
// at the loudest sound, which during playback is our own speaker. Steering into the echo is the opposite
// of useful when the echo is what is being removed. A fixed combination of microphones is as fixed as one
// microphone, though, because the microphones do not move: on the Dot, the average of seven canceled
// once measured exactly as well as seven cancellers averaged, and 5 dB better than the center microphone
// alone. Which path it reads is cancelInput's choice.
type canceller struct {
	// who names a canceller that is not the main one, for the log.
	who string

	// filter is swapped by fitTaps from the capture loop while SetAdapting reaches it from elsewhere.
	filter atomic.Pointer[filterSlot]

	// adapting is what SetAdapting last asked for, so a filter built by fitTaps starts the same way.
	adapting atomic.Bool

	// ext is WebRTC's canceller in a helper process (webrtc.go), used instead of filter while it is
	// set and healthy. engine names which one the user asked for.
	ext    *external
	engine string

	// ref and mono are reused every frame; decoding into them keeps the audio path free of allocation.
	ref  []int16
	mono []int16

	// erle is published for diagnostics, as thousandths of a dB so it fits an integer. best is the most
	// it reached during the current run: ERLE is averaged over the last half second, so reading it as
	// playback ends catches the reference fading out and says the filter did worse than it did.
	erle atomic.Int64
	best atomic.Int64

	// active says whether the last frame had playback in it, which is when any of this happened.
	active atomic.Bool

	// nearAt is when the canceller last heard near-end energy clearly above its echo residual, as
	// monotonic nanoseconds relative to cancelEpoch (zero is never). The remaining near-end fields
	// are reader-only: streak, adaptive room floor (kept across idle/engine switches), sustained
	// convergence state, 400 ms sliding power windows, learned echo-leakage baseline, and decaying
	// echo/reference envelopes.
	nearAt     atomic.Int64
	nearStreak int
	roomFloor  float64
	floorSet   bool
	convAt     int64
	convStreak int
	convFail   int           // frames in a row of playback the filter made louder (negative ERLE)
	band       aec.BandCheck // whether the reference is broadband, for the convergence latch
	tailMS     float64
	tailRefMS  float64
	winOut     [nearWinFrames]float64
	winEst     [nearWinFrames]float64
	winIn      [nearWinFrames]float64
	winRef     [nearWinFrames]float64
	winIdx     int
	winCount   int
	leak       float64
	leakSet    bool
	now        func() time.Time

	// lv is the board's near-voice levels at the analog gain the microphones run at (atGain, off the
	// audio path); unset, they are genericNear's.
	lv atomic.Pointer[nearLevels]

	// diagMu guards diag, the latest NearOverEcho diagnostic snapshot published once per 20 ms
	// frame without heap allocation.
	diagMu sync.Mutex
	diag   nearDiag

	// chime is what lets a filter new to the room learn from a wake sound (chime_learn.go), and louder
	// is what hands on the microphone while the filter makes things worse (louder.go).
	chime  chimeLearn
	louder louder

	// hold counts down the samples still to filter after the loopback went quiet. Reader-only.
	hold int
}

type nearDiag struct {
	outMS     float64
	estMS     float64
	outWin    float64
	estWin    float64
	tailMS    float64
	refMS     float64
	tailRefMS float64
	roomFloor float64
	sustained float64
	converged bool
	failed    string
}

// NearOverEchoInfo describes the latest inputs and decision of the canceller's NearOverEcho check,
// for call hang-up and wake decision logs. All power fields are rounded to 0.1 dBFS (-120 for
// silence).
type NearOverEchoInfo struct {
	Active          bool
	Near            bool
	Converged       bool
	OutDBFS         float64
	EstDBFS         float64
	OutWinDBFS      float64
	EstWinDBFS      float64
	TailDBFS        float64
	RefDBFS         float64
	TailRefDBFS     float64
	RoomFloorDBFS   float64
	SustainedERLEDB float64
	Failed          string
}

// LogAttrs returns structured slog key-value attributes for every input and the result of the
// NearOverEcho check.
func (n NearOverEchoInfo) LogAttrs() []any {
	return []any{
		"out_dbfs", n.OutDBFS,
		"est_dbfs", n.EstDBFS,
		"out_win_dbfs", n.OutWinDBFS,
		"est_win_dbfs", n.EstWinDBFS,
		"tail_dbfs", n.TailDBFS,
		"ref_dbfs", n.RefDBFS,
		"tail_ref_dbfs", n.TailRefDBFS,
		"room_floor_dbfs", n.RoomFloorDBFS,
		"sustained_erle_db", n.SustainedERLEDB,
		"converged", n.Converged,
		"failed", n.Failed,
	}
}

// echoFilter is the built-in canceller's filter: aec.Canceller, or on a board with freqCancel the
// frequency-domain one ahead of a short aec.Canceller (cascade).
type echoFilter interface {
	Process(mic, ref []int16) ([]int16, error)
	ERLE() float64
	SetAdapting(on bool)
	Adapting() bool
	Taps() int
}

// filterSlot holds the filter behind the atomic pointer.
type filterSlot struct{ echoFilter }

// newFilter is the filter of taps samples the board cancels with.
func newFilter(taps int) (echoFilter, error) {
	if freqCancel {
		return newCascade(taps)
	}
	return aec.New(aec.Config{Taps: taps, Mu: cancelMu})
}

// cascade is aec.Freq, which takes the echo off evenly across the band, followed by a short
// time-domain filter on what it left, which takes a few dB more off the bass, where the
// frequency-domain filter's step control holds back.
//
// Measured on an Echo Dot 5th gen's own captures of music through its speaker (2026-11-23, 30 s at
// 20 to 65% volume, the three microphones averaged, one pass as the daemon runs it), echo taken off
// against the 1024-tap time-domain filter alone, 100-300 / 300-1000 / 1000-2000 / 2000-4000 /
// 4000-7800 Hz:
//
//	35%:  28 / 27 / 31 / 24 / 17 dB   against 29 / 27 / 25 /  6 / 11
//	65%:  27 / 24 / 27 / 20 / 13 dB   against 30 / 24 / 18 /  5 /  7
//
// "Hey Jarvis" laid over the same captures at -56 dBFS and scored through the daemon's path at 0.55:
// 7 of 12 at 65% against 1 of 12, 8 against 7 at 50%, and nothing from the music alone with either. On
// the unit's CPU it costs 1.7 ms a 20 ms frame against the 1024-tap filter's 2.0.
type cascade struct {
	freq *aec.Freq
	tail *aec.Canceller

	sumD, sumE float64
}

const (
	cascadeTailTaps = 256
	cascadeMu       = 0.1
)

func newCascade(taps int) (*cascade, error) {
	f, err := aec.NewFreq(taps, Rate)
	if err != nil {
		return nil, err
	}
	t, err := aec.New(aec.Config{Taps: cascadeTailTaps, Mu: cascadeMu, NoHold: true})
	if err != nil {
		return nil, err
	}
	return &cascade{freq: f, tail: t}, nil
}

func (c *cascade) Process(mic, ref []int16) ([]int16, error) {
	e, err := c.freq.Process(mic, ref)
	if err != nil {
		return nil, err
	}
	out, err := c.tail.Process(e, ref)
	if err != nil {
		return nil, err
	}
	// A muted mic (all zeros) hands on silence, as the single canceller does: the frequency stage's
	// output is minus its echo estimate, which the tail stage cannot tell from a voice, so playback
	// would otherwise come out as if the microphone had heard it.
	if !slices.ContainsFunc(mic, func(v int16) bool { return v != 0 }) {
		clear(out)
	}
	for i := range mic {
		d, o := float64(mic[i]), float64(out[i])
		c.sumD = c.sumD*(1-1.0/aec.ERLETau) + d*d
		c.sumE = c.sumE*(1-1.0/aec.ERLETau) + o*o
	}
	return out, nil
}

func (c *cascade) ERLE() float64 {
	if c.sumD <= 0 || c.sumE <= 0 {
		return 0
	}
	return 10 * math.Log10(c.sumD/c.sumE)
}

func (c *cascade) SetAdapting(on bool) {
	c.freq.SetAdapting(on)
	c.tail.SetAdapting(on)
}

func (c *cascade) Adapting() bool { return c.freq.Adapting() }

func (c *cascade) Taps() int { return c.freq.Taps() }

func newCanceller() *canceller {
	f, err := newFilter(cancelTaps)
	if err != nil {
		// Only a bad Taps or Mu reaches this, and both are constants above.
		slog.Error("echo cancellation unavailable", "err", err)
		return nil
	}
	c := &canceller{engine: "builtin"}
	c.filter.Store(&filterSlot{f})
	c.adapting.Store(f.Adapting())
	return c
}

// newBoardCanceller is newCanceller with the board's near-voice levels (boardNear) at the analog gain
// the microphones are set to, which is what a device runs. newCanceller alone keeps the generic ones.
func newBoardCanceller() *canceller {
	c := newCanceller()
	c.atGain(config.Get().Microphone.Gain)
	return c
}

// atGain takes the board's near-voice levels for the microphones' analog gain, in dB (SetGain): where
// a board has levels of its own they were measured at one gain, and a voice, the room and the
// speaker's echo all read a dB higher for every dB added.
func (c *canceller) atGain(db int) {
	if c == nil {
		return
	}
	lv := boardNear(db)
	c.lv.Store(&lv)
}

// nearLevels are the levels the near-voice check (NearOverEcho) measures a voice in the room against.
// They are in the canceller's own units, mean square per sample at int16 scale of the one microphone
// path it runs on, so they belong to a board's microphones and gain: a voice that reads -46 dBFS on a
// Show reads -52 to -57 on an Echo Dot 2 (#948).
type nearLevels struct {
	// minMS is the least output that counts as a voice at all (nearMinMS), and the least the
	// microphone must carry for a frame to count toward the convergence latch or the leak.
	minMS float64
	// minFloorMS is the lowest the learned room floor may go (nearMinFloorMS). A voice has to stand
	// nearOverFloor over the floor.
	minFloorMS float64
	// overRef is how far over the reference the output must be to count as a voice while the filter
	// has not converged (nearOverRef): the board's speaker-to-microphone coupling plus a margin.
	overRef float64
	// echoOverRef is how far over the reference the output must be on a converged filter as well,
	// beside the learned leak: about the level of the speaker's echo with nothing taken off. Zero is
	// no such bar, which is the generic case, where no coupling is known to take one from. A board
	// that lowers the absolute levels above needs it: they are all that is left to hold out a
	// residual the leak let by (near_levels_dot.go).
	echoOverRef float64
	// ownSpeaker says the levels were measured on the board's own speaker with the card's own
	// reference, and hold only there: with the software reference, or the playback leaving by the
	// headphone jack to a speaker of any loudness, the generic levels apply (canceller.levels).
	ownSpeaker bool
}

// genericNear is the levels every board had before any had its own, and still has unless boardNear
// says otherwise.
var genericNear = nearLevels{minMS: nearMinMS, minFloorMS: nearMinFloorMS, overRef: nearOverRef}

// levels is the near-voice levels in force right now: the board's (atGain), or the generic ones when
// none were set, or when the board's hold on its own speaker only and the sound is going elsewhere. A
// coupling measured on the board's speaker says nothing of a speaker on the headphone jack, which may
// sit against the microphones at any volume, nor of the software reference, whose level is not the
// card's loopback's.
func (c *canceller) levels() nearLevels {
	lv := c.lv.Load()
	if lv == nil {
		return genericNear
	}
	if lv.ownSpeaker && (!boardReferenceFollows() || (LongEchoPath != nil && LongEchoPath())) {
		return genericNear
	}
	return *lv
}

// fitTaps rebuilds the filter at taps long when it is another length, keeping whether it learns. What
// it had learned goes: a new length comes with a new output, and the path it knew is not this one.
// Called only as a run starts, so no block is ever canceled by half a filter.
func (c *canceller) fitTaps(taps int) {
	old := c.filter.Load()
	if old.Taps() == taps {
		return
	}
	f, err := newFilter(taps)
	if err != nil {
		slog.Error("echo cancellation: keeping the filter as it is", "taps", taps, "err", err)
		return
	}
	f.SetAdapting(c.adapting.Load())
	c.filter.Store(&filterSlot{f})
	c.chime.forget()
	f.SetAdapting(c.adapting.Load()) // a SetAdapting between the two lines above reached the old filter
	slog.Info("echo cancellation filter length", "from", old.Taps(), "to", taps)
}

// resetStats clears per-run ERLE, convergence, sliding window, leakage, tail-envelope, and
// near-end state while preserving the learned local room noise floor.
func (c *canceller) resetStats() {
	c.erle.Store(0)
	c.best.Store(0)
	c.nearAt.Store(0)
	c.nearStreak = 0
	c.convAt = 0
	c.convStreak = 0
	c.convFail = 0
	c.band = aec.BandCheck{}
	c.tailMS = 0
	c.tailRefMS = 0
	clear(c.winOut[:])
	clear(c.winEst[:])
	clear(c.winIn[:])
	clear(c.winRef[:])
	c.winIdx = 0
	c.winCount = 0
	c.leak = 0
	c.leakSet = false
	c.louder = louder{}
	floor := max(c.roomFloor, c.levels().minFloorMS)
	c.diagMu.Lock()
	c.diag = nearDiag{roomFloor: floor, failed: "idle"}
	c.diagMu.Unlock()
}

// setEngine picks the canceller: "builtin" is the LMS filter above, "webrtc" the helper process.
// It reports what it settled on: webrtc falls back to builtin when the helper cannot start.
func (c *canceller) setEngine(name string) string {
	if c.ext != nil {
		c.ext.Close()
		c.ext = nil
	}
	c.engine = "builtin"
	c.resetStats()
	if name != "webrtc" {
		return c.engine
	}
	e, err := startExternal("--ns", "low")
	if err != nil {
		slog.Warn("webrtc echo cancellation unavailable, using the built-in filter", "err", err)
		return c.engine
	}
	c.ext, c.engine = e, "webrtc"
	return c.engine
}

// process runs one block through whichever engine is on. A helper that has died is dropped for
// the built-in filter, once, with a log line.
func (c *canceller) process(mic, ref []int16) ([]int16, float64, error) {
	if c.ext != nil {
		if c.ext.Healthy() {
			out, err := c.ext.Process(mic, ref)
			if err == nil {
				return out, c.ext.ERLE(), nil
			}
			slog.Warn("webrtc echo cancellation failed, using the built-in filter", "err", err)
		}
		c.ext.Close()
		c.ext = nil
		c.engine = "builtin"
		c.resetStats()
	}
	f := c.filter.Load()
	out, err := f.Process(mic, ref)
	if err != nil {
		return nil, 0, err
	}
	return out, f.ERLE(), nil
}

// apply returns mic, one fixed path (see cancelInput), with the echo removed, or nil when there is
// nothing playing and the caller should use the mix it already has.
func (c *canceller) apply(raw []byte, mic []int16) []int16 {
	n := len(mic)
	if cap(c.ref) < n {
		c.ref = make([]int16, n)
	}
	c.ref = c.ref[:n]
	referenceInto(raw, c.ref)

	switch {
	case playing(c.ref):
		c.hold = refHold
	case c.hold > 0:
		// Still inside the tail of what just played.
		c.hold -= n
	default:
		// Nothing to cancel. The filter keeps what it learned: the room has not changed just because
		// the reply ended, so the next one starts converged rather than from nothing. Track the idle
		// local room noise floor on the same fixed microphone path.
		c.updateFloor(meanSquare(mic))
		if c.active.Swap(false) {
			attrs := []any{"best_db", float64(c.best.Load()) / 1000, "last_db", float64(c.erle.Load()) / 1000}
			if c.louder.frames > 0 { // how long the microphone was handed on in the filter's place
				attrs = append(attrs, "passed_ms", c.louder.frames*FrameSamples*1000/Rate)
			}
			if c.who != "" {
				attrs = append(attrs, "for", c.who)
			}
			slog.Info("echo cancellation idle", attrs...)
			c.resetStats()
		}
		return nil
	}

	if !c.active.Swap(true) {
		c.fitTaps(tapsWanted())
		attrs := []any{"engine", c.engine, "ref_dbfs", blockDBFS(c.ref), "mic_dbfs", blockDBFS(mic)}
		if c.engine == "builtin" {
			attrs = append(attrs, "taps", c.filter.Load().Taps()) // WebRTC's canceller has its own
		}
		if c.who != "" {
			attrs = append(attrs, "for", c.who)
		}
		slog.Info("echo cancellation running", attrs...)
	}

	// Every frame, so a SetAdapting from elsewhere at the same moment is never lost for more than one.
	if f, on := c.filter.Load(), c.adapting.Load() || c.chime.now(monoNS(c.clock())); f.Adapting() != on {
		f.SetAdapting(on)
	}
	out, erleDB, err := c.process(mic, c.ref)
	if err != nil {
		slog.Error("echo cancellation failed", "err", err)
		return nil
	}
	erle := int64(erleDB * 1000)
	c.erle.Store(erle)
	if erle > c.best.Load() {
		c.best.Store(erle)
	}
	if c.who == "" { // only the main one is asked for a voice near the device (NearOverEcho)
		c.noteNear(mic, out, c.ref, erleDB)
	}

	// The engines hand back a buffer of their own that the next block overwrites, and the caller runs
	// the denoiser and the leveler over what this returns, so the block is moved somewhere they may
	// write on. This buffer is reused as well: what apply returns is only good until the next call,
	// and broadcast copies it before any listener keeps it.
	if cap(c.mono) < len(out) {
		c.mono = make([]int16, len(out))
	}
	c.mono = c.mono[:len(out)]
	copy(c.mono, out)
	if c.ext == nil {
		c.chime.note(monoNS(c.clock()), c.ref, erleDB)
		c.louder.fix(mic, c.mono)
	}
	return c.mono
}

// blockDBFS is the RMS of a block in dBFS, rounded, for the log.
func blockDBFS(s []int16) float64 {
	if len(s) == 0 {
		return -120
	}
	var sum float64
	for _, v := range s {
		sum += float64(v) * float64(v)
	}
	rms := math.Sqrt(sum / float64(len(s)))
	if rms < 1 {
		return -120
	}
	return math.Round(20*math.Log10(rms/32768)*10) / 10
}

// meanSquare returns the mean square per sample at int16 scale.
func meanSquare(s []int16) float64 {
	if len(s) == 0 {
		return 0
	}
	var sum float64
	for _, v := range s {
		sum += float64(v) * float64(v)
	}
	return sum / float64(len(s))
}

// playing reports whether the loopback carries anything.
func playing(ref []int16) bool {
	return len(ref) > 0 && meanSquare(ref) > refQuiet
}

// referenceInto decodes ch7, the left half of the playback loopback, into dst. ch8 is left alone: on
// music the two measure within 12-17 dB of each other, which caps cancellation far above anything the
// filter reaches, so a stereo reference would buy nothing.
func referenceInto(raw []byte, dst []int16) {
	frameBytes := Channels * Bits / 8

	frames := min(len(raw)/frameBytes, len(dst))
	for f := range frames {
		o := f*frameBytes + RefFirst*3
		dst[f] = int16(audio.DecodeS24LE3(raw[o:o+3]) >> 8)
	}
	for f := frames; f < len(dst); f++ {
		dst[f] = 0
	}
}

// Canceling reports whether the canceller is currently running, which it does only while the loopback
// is carrying audio.
func (s *Source) Canceling() bool {
	return s.cancel != nil && s.cancel.active.Load()
}

// ReferenceFollowsSpeaker reports whether a silent reference here means a silent speaker: the canceller
// is switched on, and the board's reference is the card's own copy of what it plays
// (boardReferenceFollows), so that while the canceller sits idle nothing is coming out of this device's
// speaker. A call's far-end gate reads it with Canceling: where it holds and the canceller is idle, the
// far end cannot be what said a word, however loud the call's audio is on the network (#948: a device
// at volume 0 dropped every wake word while the far end talked).
//
// It is false wherever an idle canceller says nothing about the speaker: the canceller switched off or
// missing (never running, whatever plays), and the boards boardReferenceFollows turns down. It knows
// nothing of where the playback goes: Bluetooth and the headphone jack are the caller's to rule out
// (speaker.Player.OwnSpeakerOnly).
func (s *Source) ReferenceFollowsSpeaker() bool {
	if s == nil || s.cancel == nil {
		return false
	}
	s.mu.Lock()
	on := s.canceling
	s.mu.Unlock()
	return on && boardReferenceFollows()
}

// ERLE is how much echo the canceller is removing, in dB, or zero when it is not running.
func (s *Source) ERLE() float64 {
	if s.cancel == nil {
		return 0
	}
	return float64(s.cancel.erle.Load()) / 1000
}

// msDBFS converts a mean-square power at int16 scale to dBFS rounded to 0.1 dB (-120 for < 1).
func msDBFS(ms float64) float64 {
	if ms < 1 {
		return -120
	}
	return math.Round(10*math.Log10(ms/(32768*32768))*10) / 10
}

// NearOverEcho reports whether the canceller is running and recently heard near-end energy clearly
// above its echo residual, so a call's far-end gate can let near-end wake and hang-up words through
// while the far end is playing (for example a television at the far end, #948).
func (s *Source) NearOverEcho() bool {
	if s == nil || s.cancel == nil || !s.cancel.active.Load() {
		return false
	}
	return s.cancel.nearOverEcho(s.cancel.clock())
}

// ResetNear makes the near-voice check start over: a call coming up calls it, so what the check learned
// while the device rang (its own ring tone, which a filter can cancel without learning the room)
// carries nothing into the call. The canceller's filter keeps what it learned.
func (s *Source) ResetNear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel.resetStats()
	}
}

// NearOverEchoInfo reports the current NearOverEcho decision together with the canceller's latest
// check inputs (in dBFS), sustained pure-echo ERLE, and which bar failed.
func (s *Source) NearOverEchoInfo() NearOverEchoInfo {
	if s == nil || s.cancel == nil {
		return NearOverEchoInfo{
			OutDBFS: -120, EstDBFS: -120, OutWinDBFS: -120, EstWinDBFS: -120,
			TailDBFS: -120, RefDBFS: -120, TailRefDBFS: -120,
			RoomFloorDBFS: msDBFS(nearMinFloorMS), Failed: "idle",
		}
	}
	c := s.cancel
	lv := c.levels()
	active := c.active.Load()
	near := active && c.nearOverEcho(c.clock())
	c.diagMu.Lock()
	d := c.diag
	c.diagMu.Unlock()
	if !active {
		floor := max(d.roomFloor, lv.minFloorMS)
		return NearOverEchoInfo{
			OutDBFS: -120, EstDBFS: -120, OutWinDBFS: -120, EstWinDBFS: -120,
			TailDBFS: -120, RefDBFS: -120, TailRefDBFS: -120,
			RoomFloorDBFS: msDBFS(floor), Failed: "idle",
		}
	}
	failed := d.failed
	if near {
		failed = "none"
	} else if failed == "" {
		failed = "none"
	}
	return NearOverEchoInfo{
		Active:          true,
		Near:            near,
		Converged:       d.converged,
		OutDBFS:         msDBFS(d.outMS),
		EstDBFS:         msDBFS(d.estMS),
		OutWinDBFS:      msDBFS(d.outWin),
		EstWinDBFS:      msDBFS(d.estWin),
		TailDBFS:        msDBFS(d.tailMS),
		RefDBFS:         msDBFS(d.refMS),
		TailRefDBFS:     msDBFS(d.tailRefMS),
		RoomFloorDBFS:   msDBFS(max(d.roomFloor, lv.minFloorMS)),
		SustainedERLEDB: math.Round(d.sustained*10) / 10,
		Failed:          failed,
	}
}

func (c *canceller) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *canceller) updateFloor(ms float64) {
	if ms <= 0 {
		return
	}
	minFloor := c.levels().minFloorMS
	ms = max(ms, minFloor)
	if !c.floorSet {
		c.roomFloor, c.floorSet = ms, true
	} else if ms < c.roomFloor {
		c.roomFloor = max(c.roomFloor+(ms-c.roomFloor)*nearFloorFall, minFloor)
	} else {
		c.roomFloor = min(ms, c.roomFloor*nearFloorRise+1)
	}
	c.diagMu.Lock()
	c.diag.roomFloor = c.roomFloor
	c.diagMu.Unlock()
}

func (c *canceller) noteNear(mic, out, ref []int16, erleDB float64) {
	if len(out) == 0 || len(mic) < len(out) || len(ref) < len(out) {
		c.nearStreak = 0
		return
	}
	inMS, outMS, estMS, refMS := framePowers(mic, out, ref)

	now := monoNS(c.clock())
	external := c.ext != nil
	lv := c.levels()

	// Push this frame into the 400 ms sliding window (drift-free sum over <= 20 frames).
	c.winOut[c.winIdx] = outMS
	c.winEst[c.winIdx] = estMS
	c.winIn[c.winIdx] = inMS
	c.winRef[c.winIdx] = refMS
	c.winIdx = (c.winIdx + 1) % nearWinFrames
	if c.winCount < nearWinFrames {
		c.winCount++
	}
	var sumOut, sumEst, sumIn, sumRef float64
	for i := range c.winCount {
		sumOut += c.winOut[i]
		sumEst += c.winEst[i]
		sumIn += c.winIn[i]
		sumRef += c.winRef[i]
	}
	invWin := 1.0 / float64(c.winCount)
	outWin := sumOut * invWin
	estWin := sumEst * invWin
	inWin := sumIn * invWin
	refWin := sumRef * invWin

	// Decay the recent echo and reference envelopes for unconverged tail rejection and
	// echo-free pause detection.
	c.tailMS *= nearTailDecay
	c.tailRefMS *= nearTailDecay
	if refMS > c.tailRefMS {
		c.tailRefMS = refMS
	}
	if !external {
		if estMS > c.tailMS {
			c.tailMS = estMS
		}
	} else if outMS < nearWebRTCRatio*inMS && inMS > c.tailMS {
		// On WebRTC, only echo-dominated frames feed the echo-tail envelope so near-end speech
		// does not raise the bar against itself.
		c.tailMS = inMS
	}

	// Only let roomFloor rise during genuine echo-free pauses (silent reference and decayed tail),
	// so steady residual echo during a loud call cannot lift the room floor and mask near speech.
	// On the built-in canceller, pulling an existing floor downward while active is always safe
	// since total output power is at least the local room noise floor.
	if refMS <= refQuiet && c.tailMS <= lv.minMS {
		c.updateFloor(outMS)
	} else if !external && c.floorSet && outMS > 0 && outMS < c.roomFloor {
		c.updateFloor(outMS)
	}

	// Update sustained-ERLE convergence while reference is active.
	minERLE := nearBuiltinConvDB
	if external {
		minERLE = nearWebRTCConvDB
	}
	// Only on broadband playback (speech, music): a filter cancels a chime's two tones within
	// milliseconds without having learned the room, and the far-end voice after it would then pass
	// for someone in the room. Only while the mic hears something: through a mute (all zeros) the
	// ERLE figure freezes and says nothing; "something" is the board's least voice (lv.minMS), since
	// an Echo Dot 2's echo is under the generic one at every volume but its loudest
	// (near_levels_dot.go). And a filter that makes the playback louder for a few
	// frames (the echo path changed) has stopped cancelling: its convergence is forgotten at once.
	broadband := c.band.Frame(ref)
	if refMS > refQuiet {
		switch {
		case erleDB >= minERLE && broadband && inMS > lv.minMS:
			c.convFail = 0
			if c.convStreak < nearConvFrames {
				c.convStreak++
			}
			if c.convStreak >= nearConvFrames {
				c.convAt = now
			}
		case erleDB < nearConvFailDB && inMS > lv.minMS:
			c.convStreak = 0
			if c.convFail++; c.convFail >= nearConvFailFrames {
				c.convAt = 0
			}
		case erleDB < minERLE:
			c.convStreak = 0
			c.convFail = 0
		}
	}

	converged := c.convAt != 0 && time.Duration(now-c.convAt) >= 0 && time.Duration(now-c.convAt) < nearConvHold

	denomWin := estWin
	estReport := estMS
	if external {
		denomWin = inWin
		estReport = inMS
	}

	// Evaluate against the learned pure-echo leakage baseline before updating it with this frame.
	evalLeak := nearDefaultLeak
	if c.leakSet {
		evalLeak = c.leak
	}
	ok, failed := nearEval(lv, outMS, outWin, denomWin, refMS, refWin, external, converged, c.roomFloor, c.tailRefMS, evalLeak)
	// A muted mic (all zeros) heard nobody: whatever an engine hands on there is at most its echo
	// estimate, which must not count as a voice in the room.
	if inMS == 0 && ok {
		ok, failed = false, "muted"
	}
	if ok {
		if c.nearStreak++; c.nearStreak >= nearFrames {
			c.nearAt.Store(now)
		} else {
			failed = "streak"
		}
	} else {
		c.nearStreak = 0
	}

	// Track the canceller's pure-echo residual ratio over the 400 ms window while reference is
	// active and ERLE is above the convergence bar: fast fall as cancellation improves, moderate
	// rise on gradual echo drift below the near-speech bar (outside nearHold), and slow rise
	// while near-end speech is active or held so a word does not chase its own threshold.
	// Broadband playback only, as for the convergence latch: a chime's residual is far below a voice's.
	if refMS > refQuiet && erleDB >= minERLE && broadband && denomWin > lv.minMS {
		r := min(max(outWin/denomWin, nearMinLeak), nearMaxLeak)
		recentNear := c.nearAt.Load() != 0 && time.Duration(now-c.nearAt.Load()) >= 0 && time.Duration(now-c.nearAt.Load()) < nearHold
		if !c.leakSet {
			c.leak, c.leakSet = r, true
		} else if r < c.leak {
			c.leak = max(c.leak+(r-c.leak)*nearLeakFall, nearMinLeak)
		} else if !recentNear && r <= nearOverLeak*c.leak {
			c.leak = min(r, c.leak*nearLeakRise)
		} else {
			c.leak = min(r, c.leak*nearLeakRiseSlow)
		}
	}

	var sustained float64
	if converged && c.leakSet {
		sustained = -10 * math.Log10(c.leak)
	}
	c.diagMu.Lock()
	c.diag = nearDiag{
		outMS:     outMS,
		estMS:     estReport,
		outWin:    outWin,
		estWin:    denomWin,
		tailMS:    c.tailMS,
		refMS:     refMS,
		tailRefMS: c.tailRefMS,
		roomFloor: max(c.roomFloor, lv.minFloorMS),
		sustained: sustained,
		converged: converged,
		failed:    failed,
	}
	c.diagMu.Unlock()
}

func (c *canceller) nearOverEcho(now time.Time) bool {
	at := c.nearAt.Load()
	if at == 0 {
		return false
	}
	// now can be read just before the processing goroutine stores a newer nearAt; a gap that
	// small and negative is near-end speech happening right now, so it counts as zero. A larger
	// negative gap is a bad timestamp and does not hold the flag.
	d := time.Duration(monoNS(now) - at)
	return d > -nearClockSlack && d < nearHold
}

// framePowers returns per-sample mean squares of mic, out, echo estimate (mic-out), and ref.
func framePowers(mic, out, ref []int16) (inMS, outMS, estMS, refMS float64) {
	var inSq, outSq, diffSq, refSq float64
	for i, e16 := range out {
		d := float64(mic[i])
		e := float64(e16)
		r := float64(ref[i])
		diff := d - e
		inSq += d * d
		outSq += e * e
		diffSq += diff * diff
		refSq += r * r
	}
	n := float64(len(out))
	return inSq / n, outSq / n, diffSq / n, refSq / n
}

// nearOverEchoFrame reports whether one canceled frame's output energy clearly exceeds both the
// local room noise floor and the echo estimate, indicating somebody in this room spoke over active
// far-end playback.
func nearOverEchoFrame(mic, out, ref []int16, external, converged bool, roomFloor, tailMS, tailRefMS float64) bool {
	if len(out) == 0 || len(mic) < len(out) || len(ref) < len(out) {
		return false
	}
	inMS, outMS, estMS, refMS := framePowers(mic, out, ref)
	denom := max(estMS, tailMS)
	if external {
		denom = max(inMS, tailMS)
	}
	ok, _ := nearEval(genericNear, outMS, outMS, denom, refMS, refMS, external, converged, roomFloor, tailRefMS, nearDefaultLeak)
	return ok
}

// nearEval is the near-voice decision for one frame, against the levels lv (canceller.levels).
func nearEval(lv nearLevels, outMS, outWin, denomWin, refMS, refWin float64, external, converged bool, roomFloor, tailRefMS, leak float64) (bool, string) {
	// Require active far-end playback in this frame or the 400 ms window so silent idle holds
	// cannot trigger.
	if refMS <= refQuiet && refWin <= refQuiet {
		return false, "ref_quiet"
	}
	floor := max(roomFloor, lv.minFloorMS)
	if outWin <= lv.minMS {
		return false, "min_out"
	}
	if outWin <= nearOverFloor*floor {
		return false, "room_floor"
	}
	if converged {
		ratio := nearOverLeak * min(max(leak, nearMinLeak), nearMaxLeak)
		if external {
			ratio = min(ratio, nearWebRTCRatio)
		}
		bar := ratio * denomWin
		if outWin <= bar {
			return false, "echo_bar"
		}
		if outMS <= lv.minMS {
			return false, "min_out"
		}
		if outMS <= nearOverFloor*floor {
			return false, "room_floor"
		}
		if outMS <= bar {
			return false, "echo_bar"
		}
		// Where the board says how loud its echo is with nothing taken off, a residual under that
		// is no voice either, whatever the leak says: the filter takes nothing off a sound it has
		// not learned (a louder word, the talk after a chime).
		if echoBar := lv.echoOverRef * max(refWin, tailRefMS); lv.echoOverRef > 0 && (outWin <= echoBar || outMS <= echoBar) {
			return false, "ref_bar"
		}
		return true, "none"
	}
	refBar := lv.overRef * max(refWin, tailRefMS)
	if outWin <= refBar {
		return false, "ref_bar"
	}
	if outMS <= lv.minMS {
		return false, "min_out"
	}
	if outMS <= nearOverFloor*floor {
		return false, "room_floor"
	}
	if outMS <= refBar {
		return false, "ref_bar"
	}
	return true, "none"
}

// SetCanceling turns echo cancellation on or off. Off is the same signal path the device had before it
// existed, which is what makes it worth having as a switch: it is the comparison.
func (s *Source) SetCanceling(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.canceling = on
	if !on && s.cancel != nil {
		s.cancel.active.Store(false)
		s.cancel.hold = 0
		s.cancel.resetStats()
	}
	if !on && s.command != nil {
		s.command.rest()
	}
}

// SetCancelEngine chooses which canceller runs — "builtin" or "webrtc" — and reports what it
// settled on. Serialized with the capture loop, since the engine is used from there.
func (s *Source) SetCancelEngine(name string) string {
	if s.cancel == nil {
		return "builtin"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancel.setEngine(name)
}

// CancelEngine is which canceller is running.
func (s *Source) CancelEngine() string {
	if s.cancel == nil {
		return "builtin"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancel.engine
}

// SetAdapting stops or resumes the canceller learning, while it goes on canceling with what it has.
//
// Turn it off while somebody is being listened to. The filter cannot tell a voice it was never given a
// reference for from an echo it predicted badly, so it treats the voice as its own error and fits itself
// to it — at exactly the moment canceling matters. What it already learned stays correct: the room did
// not change because somebody spoke.
func (s *Source) SetAdapting(on bool) {
	if s.cancel != nil {
		s.cancel.adapting.Store(on)
		s.cancel.filter.Load().SetAdapting(on)
	}
	if s.command != nil {
		s.command.cancel.adapting.Store(on)
		s.command.cancel.filter.Load().SetAdapting(on)
	}
}
