package speaker

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
	"github.com/HuskerMinion/techo5/echod/internal/lib/audio"
	"github.com/HuskerMinion/techo5/echod/internal/lib/beat"
	"github.com/HuskerMinion/techo5/echod/internal/lib/echoref"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/internal/lib/spectrum"
	"github.com/HuskerMinion/techo5/echod/internal/service"
)

// The playback codec accepts one format only: 48 kHz, S16_LE, stereo.
const (
	Rate     = 48000
	Channels = 2
	Bits     = 16

	// period and periods, the ring geometry, are the device's own: see paths_dot.go and
	// paths_cronos.go. On cronos the vendor driver panics the kernel past 12 KB.

	// full is int16 full scale, which is what the tuning's thresholds are in dB of.
	full = 32768

	// codecSettle is how long the codec sits powered and idle before the amplifier is enabled,
	// measured from the vendor HAL doing the same thing on a route change.
	codecSettle = 1100 * time.Millisecond

	// muteSettle is how long an amplifier with a mute of its own (MuteSwitch) sits switched on before
	// the mute is let go, so the switch's own step is behind the mute and not heard.
	muteSettle = 75 * time.Millisecond

	// unmuteAfter is how many periods the stream writes before an amplifier mute is let go: one more
	// than the ring holds, so the write that returns has had to wait for the card to take a period,
	// and the card is playing, not only filled.
	unmuteAfter = periods + 1

	// upsampleTaps is the length of each phase of the filter that takes a period up to the card's rate, where
	// the card runs faster than Rate: 96 taps at 96 kHz, flat to 21 kHz and about 74 dB down on the
	// images from 27 kHz. 1 ms of delay.
	upsampleTaps = 48
)

// VoiceRate is the rate Home Assistant's pipeline works at, and VoiceUpsample how many playback
// samples each of its samples becomes.
const (
	VoiceRate     = 16000
	VoiceUpsample = Rate / VoiceRate
)

// Card is the sound card, found by its id on a board that names one (layout.SoundCard), card 0
// otherwise; PlaybackDevice, the PCM on it, is the board's own (paths_*.go).
var Card = alsa.CardByID(layout.SoundCard())

// OutputMode selects automatic routing, the speaker, headphones when plugged in, or both at once.
type OutputMode int32

const (
	// OutputModeAuto follows the jack switch.
	OutputModeAuto OutputMode = iota
	// OutputModeSpeaker selects the internal speaker.
	OutputModeSpeaker
	// OutputModeHeadphone selects headphones when plugged in, otherwise the speaker.
	OutputModeHeadphone
	// OutputModeBoth plays the speaker and, when plugged in, the headphones too, where the board can
	// (HasBoth); elsewhere it is OutputModeAuto.
	OutputModeBoth
	// OutputModeLineIn is the speaker, with the jack an input (HasLineIn, linein.go).
	OutputModeLineIn
)

// Player owns the speaker: one playback stream held open for the life of the process, with the
// amplifier enabled while it runs.
type Player struct {
	// The hardware, taken by Start and let go by Close. Nil in between: the handle outlives the
	// device so that a restart can take it again without everything holding a Player being rebuilt.
	devMu sync.Mutex
	pb    playback
	mixer *alsa.Mixer
	// pbFormat is what pb was opened in (formatFor), which Run starts from: the output can change
	// between the open and the first period, and the format it had at the open is what the card holds.
	pbFormat cardFormat

	// hold is DRAMHold, kept open for as long as pb is: see paths_cronos.go.
	hold     *os.File
	mainline bool

	// noPlayback is set when the kernel has no playback device at all (ErrNoPlayback): Run then idles.
	noPlayback bool
	// cardless is set while there is no card to play to (Start): Run then plays without it (withoutCard).
	cardless bool

	// Jack changed: a headphone was physically plugged in or pulled out.
	OnJack hook.Hook[Output]

	// sink, when set, is where the audio goes instead of the codec: see sink.go.
	sink atomic.Pointer[sinkState]
	// OnSinkSound is sound beginning to go to the sink after it was quiet (SinkSounding). It is emitted
	// from the write loop, so a listener must not block.
	OnSinkSound hook.Hook[struct{}]
	// OnLate is LateBy having changed: the output or the tuning did. It is emitted from the write loop,
	// so a listener must not block.
	OnLate hook.Hook[struct{}]

	volume atomic.Uint32 // linear gain, derived from step and the current output's curve
	step   atomic.Int32

	// voiceOff and callOff are how far the queue lane's replies and a call's audio sit from the media
	// volume, in steps (SetLaneOffsets); ceiling is the most they are raised to through quiet hours,
	// 0 for no limit (SetLaneCeiling). role says what the queue lane carries now (SetRole). See lanes.
	voiceOff, callOff, ceiling atomic.Int32
	role                       atomic.Int32

	// voiceHush is how many steps a reply or announcement is turned down for now, 0 for none
	// (HushVoice): a stop word that nearly fired over it makes room for the second try (#901).
	voiceHush atomic.Int32

	// said is the last of what replies and announcements played (Said).
	said said

	// held is how many more periods a lane that sounds louder than the media volume still counts, so
	// the output level does not jump in the gaps of one reply (fill only).
	held [2]int
	// gainMu serializes amplifier writes and the saved gain reapplied when the stream starts.
	gainMu sync.Mutex
	gainDB int

	pathMu sync.Mutex
	out    Output
	// outNow is out for readers that must not wait on pathMu: the write loop and the volume. setOutput
	// holds pathMu across the codec writes, and on the 1st gen Show 5 those are slow enough that a write
	// loop waiting on them missed the ring once at every switch. Written under pathMu, with out.
	outNow atomic.Value
	// draining is a switch to the jack waiting for audio at the old gain to clear (setOutput).
	draining     bool
	jack         Output
	outputMode   OutputMode
	outputModeMu sync.Mutex
	// lineInMode is outputMode being OutputModeLineIn, for LineInWanted. lineIn is the path of the open
	// LineIn, guarded by pathMu, and lineInUp whether the jack is still its input (linein.go).
	lineInMode atomic.Bool
	lineInUp   atomic.Bool
	lineIn     *lineInPath
	// reforming is the write loop opening the stream again for another output (reformat).
	reforming atomic.Bool

	voiceMu    sync.Mutex
	voice      Resampler
	resampling config.Resampling
	splices    atomic.Uint64
	// bedSplices is splices for the track's lane (bed): received audio that ran out part way through a
	// buffer, heard as a gap in the music.
	bedSplices atomic.Uint64

	// Each internal speaker driver needs its own filter and limiter history. The vendor tuning
	// is shared and immutable; only the write loop touches either processing chain.
	// Mono uses the first lane; athena, which can play stereo, has a second lane and chain for its
	// other driver, so stereo turns on and off while playing (SetStereo).
	tuning *asp.Tuning
	// canStereo is a board with two internal drivers that can play stereo: athena. stereo is whether
	// it does, which starts mono unless speaker.stereo is saved.
	canStereo bool
	stereo    atomic.Bool
	// On athena the first playback PCM slot feeds the physical right speaker.
	// Reverse logical L/R on internal speakers, never on the headphone-only path.
	swapLR bool
	chains []*asp.Chain
	// linked is the tuning over L and R together where the vendor mixes a single driver only after
	// it (asp.Tuning.MixAfter, the Echo Dot 5th gen): in mono the lanes then carry L and R through it
	// and the driver gets their mix. Nil elsewhere.
	linked *asp.Linked
	lanes  [][]float32
	// slots is which driver each of the card's channels plays, where the board splits its source
	// between drivers (boardSplit, the Echo 4th gen): then split is the tuning that does it, plain the
	// crossover alone for playing untuned, drivers each driver's period, and driven whether this period's
	// came from split. All nil, and driven false, on every other board.
	slots   []int
	split   *asp.Split
	plain   *asp.Split
	drivers [][]float32
	driven  bool
	// plainIn is the untuned period's left and right, for plain; spread is the card's period.
	plainIn [][]float32
	// wasDriven is whether the last period spread went through the tuning.
	wasDriven bool
	spread    []byte
	// aecRef is the stereo echo reference built from spread (the DSP'd driver output).
	aecRef []byte
	// refSign is the sign each card channel is summed with into aecRef (refSigns).
	refSign []int32
	// heat is how hard the unit's thermal policy says to throttle the speaker, as the kernel's
	// audio_cooler state, 0 to 3 (heat_cannoli.go); the write loop hands it to the chains.
	heat atomic.Int32
	// usHz is presence detection's ultrasound tone, 0 for none (ultrasound.go).
	usHz atomic.Int32
	// first is the volume curve to apply in front of the tuning, where this tuning has one
	// (firstCurves); nil turns down what the tuning produced instead.
	first *[VolumeSteps + 1]float64
	// level is each step's level as a fraction of full volume, for the tuning to choose its filter by,
	// where the unit's own curves say (vendor_volume.go); nil takes the step's share of the dial.
	level *[VolumeSteps + 1]float64
	// lifted is first with Louder top volume's lift (louder_top.go), where this tuning has one, and
	// louderTop whether the switch is on.
	lifted    *[VolumeSteps + 1]float64
	louderTop atomic.Bool
	on        atomic.Bool
	stale     atomic.Bool

	// tone is the listener's own shelves, waiting to be picked up: the chain belongs to the write
	// loop, so a setting changed from anywhere else is left here and applied there. addonTone is an
	// add-on's peaking filters (sound.tone, #927), kept apart so user Bass/Treble changes never
	// clobber the add-on's filters and vice versa. applied is what the chain is carrying now, and is
	// the write loop's alone.
	tone      atomic.Value // asp.Tone
	addonTone atomic.Value // [asp.MaxTonePeaks]asp.Peak
	applied   asp.Tone

	// plainTone is Bass and Treble where there is no tuning (ToneWithoutTuning), nil elsewhere; plainLane
	// is its period and plainDry the same one with no tone. The write loop's alone.
	plainTone           *asp.PlainTone
	plainLane, plainDry []float32

	// speaking is how many claims for words are playing (Driver.ClaimSpeech), and clearer the Clearer
	// speech switch: with both, the write loop adds the speech shelf to the listener's own.
	speaking atomic.Int32
	clearer  atomic.Bool

	// fed is whether the last block had anything in it, and belongs to the write loop alone.
	fed bool

	// ramp is the levels the last period ended at, the write loop's alone.
	ramp rampLevels

	// topLim holds loud, steady speaker output under topLimitCeiling at steps 29 and 30 on radar
	// (top_limit.go), the write loop's alone.
	topLim topLimiter

	// tuneDelay is how late the tuning lets its input out; tuneLate is that while the tuning plays and
	// upLate the upsampler's, both in nanoseconds (LateBy).
	tuneDelay time.Duration
	tuneLate  atomic.Int64
	upLate    atomic.Int64
	// toldLate is the LateBy OnLate was last told of, the write loop's alone.
	toldLate time.Duration

	// playing is whether the card is taking the stream's periods (unmuteAfter), which is when an
	// amplifier mute (MuteSwitch) may be let go.
	playing atomic.Bool

	// gate is the amplifier switched off while idle (idleGate), nil on every board that keeps it as it
	// is; idle decides when, and claimed is a claim holding the speaker (Hold). See idle.go.
	gate    *ampGate
	idle    idleAmp
	claimed atomic.Bool
	// wakeFails is the gated amplifier's wakes that failed in a row (ampWake).
	wakeFails atomic.Int32
	// jackSleep is whether the headphone path comes down while idle, and jackIdle when (jack.go).
	jackSleep atomic.Bool
	jackIdle  idleAmp
	// jackWakeFails is the jack's wakes that failed in a row (jackUp).
	jackWakeFails atomic.Int32

	// jackDual is true while a secondary untuned jack PCM stream (jack_dual.go) is open in OutputBoth.
	// jackRaw, jackOut, jackDelay and jackFilled belong solely to the Run write loop.
	jackDual   atomic.Bool
	jackRaw    []byte
	jackOut    []byte
	jackDelay  jackDelayLine
	jackFilled bool

	// underruns is the card running out while we were away. Write blocks against the whole ring, so
	// each one means the loop was starved for as long as the ring is deep.
	underruns atomic.Uint64
	// dry says them in the log. The write loop's own.
	dry dryLog
	// storm watches them for a run that only opening the stream again may end. The write loop's own.
	storm storm
	// stormReset is whether such a run gets the stream opened again on this board (stormReset).
	stormReset bool

	// deaf counts what was thrown away for want of a device.
	deaf atomic.Uint64

	mu      sync.Mutex
	pending []int16 // interleaved stereo waiting to go out
	// overlay is how many samples at the front of pending carry a sound mixed in by Overlay (a chime, a
	// beep), so whatever else is queued there knows not to drain it away (Overlaying).
	overlay int

	// bed is a track's audio, queued apart from pending so an answer or an announcement can sound
	// over it rather than after it: the two are summed as they go out, as a Source is. Same stereo,
	// same media volume; a track ducks its own samples before they are queued.
	bed []int16

	// under is a call's far end played under whatever took the speaker from it (a turn's reply, an
	// announcement), a lane of its own beside bed: bed is a track's, which keeps what is left in it as the
	// track's own audio and resumes paused music into it. Summed as bed is, at the media volume.
	under []int16

	// bell is a ring's chime, queued apart from everything else because it goes out at a level of
	// its own: bellStep rather than the media volume. ringing holds that level for the whole of a
	// ring rather than only while a chime sounds, so the music under it does not change tuning
	// between one chime and the next. See fill.
	bell     []int16
	bellStep atomic.Int32
	ringing  atomic.Bool

	// written counts frames handed to the card, which is what a Source places audio against.
	written atomic.Uint64

	// ring is the card's last word on what it holds, published as one value with the write count it
	// belongs to, so a reader never pairs a count with a delay read at another write. Nil until the
	// card has said (no device yet, or a driver that will not answer): see Latency and Position.
	ring atomic.Pointer[ringReading]

	srcMu  sync.Mutex
	src    Source
	srcBuf []int16
	// srcWas is the Source of the last period, and srcJoint what joins it to another's audio, or to the
	// silence after it; the write loop's alone.
	srcWas   Source
	srcJoint Joint
	// srcQuiet counts the periods in a row the Source has placed nothing but silence, for Sounding: a
	// Source can stay attached with nothing to play, as Sendspin's does while Music Assistant has it
	// paused. Written only by the write loop, and put back to 0 by Attach.
	srcQuiet atomic.Int32

	// music follows the level and beat of the music for the ring (MusicTap). It only listens while a
	// ring effect wants it, and only to the lanes music comes through: a track's bed and an attached
	// Source, never the queue that replies, chimes and alarms use.
	music   beat.Analyzer
	musicOn atomic.Bool
}

// srcQuietAfter is how many silent periods before an attached Source is no longer Sounding: about two
// seconds, as for a sink (sinkQuietAfter), so the gap between two tracks is still the music playing.
const srcQuietAfter = 2 * Rate / period

// Source is asked for the frames the card is about to play, addressed by absolute output frame index.
// A room playing along with the house needs that: where audio lands has to follow from when the server
// said to play it, not from when it happened to arrive.
type Source interface {
	// Render fills out with the frames starting at output frame index at, silence where it has none.
	Render(at uint64, out []int16)
}

// Attach sets the Source, or clears it with nil. Only one at a time: two things placing audio by
// absolute frame would be two things deciding what the room plays.
func (p *Player) Attach(s Source) {
	p.srcMu.Lock()
	defer p.srcMu.Unlock()
	p.src = s
	p.srcQuiet.Store(0)
}

// Detach clears the Source only if it is still s. An output letting go must not take another's place
// with it: Snapcast's stream going quiet while Sendspin plays would otherwise leave Sendspin silent.
func (p *Player) Detach(s Source) {
	p.srcMu.Lock()
	defer p.srcMu.Unlock()
	if p.src != s {
		return
	}
	p.src = nil
	p.srcQuiet.Store(0)
}

// Source is the Source now attached, nil if none.
func (p *Player) Source() Source {
	p.srcMu.Lock()
	defer p.srcMu.Unlock()
	return p.src
}

// Written is the output frame index of the next frame to be handed to the card.
func (p *Player) Written() uint64 { return p.written.Load() }

// ringReading is one answer from the card: just after the write that brought the count to written,
// it still had frames to play, as of at.
type ringReading struct {
	written uint64
	frames  int64
	at      time.Time
}

// OutputExtra is what the card adds after the ring: the AFE's FIFO and the codec's DAC filters, about
// a millisecond. Estimated from the parts, not measured; a room that still sits a few milliseconds off
// another is where to look first. The tuning's own delay and the upsampler's come on top (LateBy).
const OutputExtra = time.Millisecond

// DefaultLatency is Latency when the card will not say: a full ring, which is what the write loop
// keeps it at, and the card after it; the tuning's and the upsampler's delay come on top.
const DefaultLatency = time.Duration(period*periods)*time.Second/Rate + OutputExtra

// LateBy is what the path adds after the ring now: OutputExtra and the board's own (boardOutputLate),
// the tuning's delay while it plays (its limiters' look-ahead, asp.Chain.Delay) and the upsampler's,
// where the card runs faster than Rate.
func (p *Player) LateBy() time.Duration {
	return OutputExtra + boardOutputLate + time.Duration(p.tuneLate.Load()+p.upLate.Load())
}

// Latency is how long a frame rendered now waits before it is heard: the frames the card still had
// in its ring after the last write, less what it has played since it said so, and the path after the
// ring (LateBy). This is the output latency a synchronized stream has to lead by. It is not HardwareTail,
// which is a margin for deciding the room has gone quiet and is deliberately generous.
//
// The reading is taken in the write loop and used from the network goroutine, up to a period later
// (16 ms on a Show 5 or a Spot, 21 on a Dot), so the time since it was taken comes off: without that,
// the anchor sat up to a period early.
//
// A full ring is 3072 frames (64 ms) on a Show 5 or a Spot and 4096 (about 85 ms) on a Dot, and just
// after a write the card holds close to all of it. Measured on a 1st gen Show 5 (2026-10-02, idle loop feeding
// silence), at arbitrary moments it held 2528 to 2880 frames, 53 to 60 ms.
//
// A sink (Bluetooth) is not counted: the codec keeps its pace on silence while the sink plays the
// audio with a delay of its own that nothing here knows.
func (p *Player) Latency() time.Duration {
	_, l := p.Position()
	return l
}

// Position is the index of the next frame to go to the card and how long, from now, until it is
// heard: both from the same reading, so the frame and its latency always belong together.
func (p *Player) Position() (written uint64, latency time.Duration) {
	r := p.ring.Load()
	if r == nil {
		return p.written.Load(), DefaultLatency + time.Duration(p.tuneLate.Load()+p.upLate.Load())
	}
	left := time.Duration(r.frames)*time.Second/Rate - time.Since(r.at)
	return r.written, max(left, 0) + p.LateBy()
}

// stereoInternalSpeakers permits stereo only on athena after explicit opt-in.
// Every board uses two-channel PCM, so channel count alone cannot decide.
func stereoInternalSpeakers(board string, enabled bool) bool {
	return board == "athena" && enabled
}

// New makes the speaker without taking the hardware, so callers can hold it before there is anything
// to play through. Audio queued before Start waits; Volume and the rest work throughout.
func New() *Player {
	detected := DetectOutput()
	p := &Player{
		out:       detected,
		jack:      detected,
		canStereo: stereoInternalSpeakers(layout.Board, true),
		swapLR:    layout.Board == "athena",
		gate:      idleGate,
	}
	p.stereo.Store(stereoInternalSpeakers(layout.Board, config.Get().Speaker.Stereo))
	if p.canStereo {
		slog.Info("speaker stereo", "on", p.stereo.Load())
	}
	p.outNow.Store(detected)
	if slots, plain := boardSplit(); slots != nil {
		p.slots, p.plain = slots, plain
		for range plain.Drivers() {
			p.drivers = append(p.drivers, make([]float32, period))
		}
		p.plainIn = [][]float32{make([]float32, period), make([]float32, period)}
		var plainDip, dip float64
		p.refSign, plainDip, dip = refSigns(plain, slots, period)
		slog.Info("echo reference driver signs", "signs", p.refSign,
			"plain_sum_dip_db", math.Round(plainDip*10)/10, "dip_db", math.Round(dip*10)/10)
	}
	p.voice, p.resampling = NewResampler(config.ResampleSinc)
	p.SetVolume(VolumeSteps)
	p.on.Store(config.DefaultASP)

	if ToneWithoutTuning {
		p.plainTone = newPlainTone()
	}
	if !DriverTuning {
		slog.Info("this board plays without the driver tuning for now", "board", layout.Board)
		return p
	}
	t, err := loadDriverTuning()
	if err != nil {
		slog.Error("the driver tuning is not available, playing untuned", "err", err)
		return p
	}
	if t.Dir() != asp.StoreVendorDir {
		slog.Info("the driver tuning loaded from fallback path", "dir", t.Dir(), "tuning", t.Name())
	} else {
		slog.Info("the driver tuning loaded from store", "dir", t.Dir(), "tuning", t.Name())
	}
	p.attachTuning(t)
	return p
}

// tuningDirs are where the unit's speaker tuning is looked for: the copy in the TECHO5 store first,
// falling back to the vendor partition path only when the store copy is missing.
var tuningDirs = []string{asp.StoreVendorDir, asp.VendorDir}

func loadDriverTuning() (*asp.Tuning, error) {
	return asp.LoadFirst(tuningDirs, tuningSet)
}

// NewBuffered makes a Player backed by a paced virtual playback stream whose queued audio drains in
// real time at Rate, for tests that exercise speaker buffering and latency without opening audio
// hardware. A positive latency sets the reported Player.Latency; zero uses DefaultLatency. Close
// stops the drain goroutine.
func NewBuffered(latency time.Duration) *Player {
	p := New()
	ringFrames := int64(-1)
	if latency > 0 {
		ringFrames = max(int64((latency-OutputExtra)*Rate/time.Second), 0)
	}
	pb := &pacedPlayback{
		done: make(chan struct{}),
		exit: make(chan struct{}),
	}
	p.devMu.Lock()
	p.pb = pb
	p.devMu.Unlock()
	if ringFrames >= 0 {
		p.ring.Store(&ringReading{written: 0, frames: ringFrames, at: time.Now()})
	}
	go func() {
		defer close(pb.exit)
		tick := time.NewTicker(time.Duration(period) * time.Second / Rate)
		defer tick.Stop()
		for {
			select {
			case <-pb.done:
				return
			case now := <-tick.C:
				p.mu.Lock()
				take := min(len(p.pending), period*Channels)
				if take > 0 {
					p.pending = p.pending[take:]
					if len(p.pending) == 0 {
						p.pending = nil
					}
					p.overlay = max(0, p.overlay-take)
				}
				p.mu.Unlock()
				w := p.written.Add(period)
				if ringFrames >= 0 {
					p.ring.Store(&ringReading{written: w, frames: ringFrames, at: now})
				}
			}
		}
	}()
	return p
}

type pacedPlayback struct {
	once sync.Once
	done chan struct{}
	exit chan struct{}
}

func (*pacedPlayback) Write(b []byte) (int, error) { return len(b), nil }
func (*pacedPlayback) Delay() (int, error)         { return 0, errors.New("virtual") }
func (p *pacedPlayback) Close() error {
	p.once.Do(func() { close(p.done) })
	<-p.exit
	return nil
}

// attachTuning builds what plays t: a chain per lane, or one over both where the set mixes its driver
// after the tuning, and the curves in front of it.
func (p *Player) attachTuning(t *asp.Tuning) {
	lanes := 1
	if p.canStereo {
		lanes = Channels
	}
	if t.DriverCount() > 0 {
		// A tuning that splits its source between drivers plays only where the board puts them in
		// slots of their own, and takes left and right whole.
		s, err := t.Split(period)
		switch {
		case err != nil:
			slog.Error("the driver tuning will not run, playing untuned", "err", err)
			return
		case p.slots == nil || s.Drivers() != len(p.drivers):
			slog.Error("the driver tuning's drivers are not this board's, playing untuned", "drivers", s.Drivers())
			return
		}
		p.split = s
		lanes = Channels
	} else if t.MixAfter() && !p.canStereo {
		if l, err := t.Linked(period, Channels); err != nil {
			slog.Warn("the tuning's channels will be mixed before it", "err", err)
		} else {
			p.linked = l
			lanes = Channels
		}
	}
	for range lanes {
		p.lanes = append(p.lanes, make([]float32, period))
		if p.linked != nil || p.split != nil {
			continue // the lanes go through linked or split alone
		}
		c, err := t.Chain(period)
		if err != nil {
			slog.Error("the driver tuning will not run, playing untuned", "err", err)
			p.chains, p.lanes = nil, nil
			return
		}
		p.chains = append(p.chains, c)
	}
	p.tuning = t
	if f := t.DriverFile(); f != "" {
		// Which vendor's driver EQ a unit took (lib/asp readSpeakerVendor) is otherwise nowhere to be read.
		slog.Info("the driver tuning", "driver_eq", f)
	}
	if p.split != nil {
		p.tuneDelay = time.Duration(p.split.Delay()) * time.Second / Rate
	} else if p.linked != nil {
		p.tuneDelay = time.Duration(p.linked.Delay()) * time.Second / Rate
	} else {
		p.tuneDelay = time.Duration(p.chains[0].Delay()) * time.Second / Rate
	}
	// Bass and Treble go through the vendor's own user EQ where the tuning has one (lib/asp usereq.go,
	// the Echo 2nd gen), through TECHO5's shelves otherwise; say which, and why not where it failed.
	if own, err := t.UserEQ(); own {
		slog.Info("speaker tone is the tuning's own user EQ", "tuning", t.Name())
	} else if err != nil {
		slog.Warn("speaker tone falls back to TECHO5's shelves", "tuning", t.Name(), "err", err)
	}
	curve, ok := firstCurves[t.Name()]
	if table := t.VolumeTable(); ownVolumeTable() && len(table) == VolumeSteps+1 {
		// The unit's own curve, where its AFE.cfg has one (the 2nd gen Shows): the one Fire OS turns
		// the music down by in front of the tuning, reaching 0 dB at the top step. firstCurves stop
		// near -20 dB there.
		copy(curve[:], table)
		ok = true
	}
	if own, level, found := vendorVolume(t.Name()); found {
		// The unit's own VolumeCurves.xml (the Echo 2nd gen): 0 dB at the top step, the filter
		// chosen by level.
		curve, ok = own, true
		p.level = &level
		slog.Info("speaker volume follows the unit's own curves", "tuning", t.Name(), "top_db", own[VolumeSteps])
	} else if level, found := builtinLevel(t.Name()); found {
		p.level = &level
		slog.Info("speaker volume has no curves of the unit's, the tuning follows the built-in levels",
			"tuning", t.Name())
	}
	if ok {
		p.first = &curve
		if db, ok := topLifts[t.Name()]; ok {
			l := liftTop(curve, db)
			p.lifted = &l
		}
	}
}

var (
	once   sync.Once
	shared *Player
)

func init() {
	// The audio devices are held for the life of the process: whatever is free, Android takes. Losing
	// one to Android is what a restart takes back, which is why the handle outlives the service.
	//
	// The speaker also feeds silence while idle, because the amplifier hisses when nothing drives the
	// DAC and toggling it pops. Where the amplifier can be put to sleep without a pop (idleGate, the
	// 1st gen Show 5), it is, and the silence goes on under it: see idle.go.
	component.Register(component.Hardware, Get(), component.Order(6),
		component.Supervise(service.Restart(time.Second, 30*time.Second)))

	// A speaker on the jack is across the room: its echo needs the canceller's longer filter, which mic
	// gives it on the Dot and Spot builds (longJack).
	mic.LongEchoPath = func() bool { return Get().Output() == OutputHeadphone }
}

// Get is the speaker. There is one, and everything audible goes through it.
func Get() *Player {
	once.Do(func() { shared = New() })
	return shared
}

func (p *Player) Name() string { return "speaker" }

// open takes the playback stream and the mixer. Mixer writes happen in Run: the first one enumerates
// the card, which takes over a second.
func (p *Player) open() error {
	c, err := p.openCard()
	if err != nil {
		return err
	}
	p.useCard(c)
	return nil
}

// heldCard is a card that has been opened: the stream, its format, the mixer and the DRAM hold.
type heldCard struct {
	pb       playback
	mixer    *alsa.Mixer
	hold     *os.File
	mainline bool
	format   cardFormat
}

// close lets go of a card nobody took.
func (c heldCard) close() {
	if c.pb != nil {
		_ = c.pb.Close()
	}
	if c.mixer != nil {
		_ = c.mixer.Close()
	}
	if c.hold != nil {
		_ = c.hold.Close()
	}
}

// openCard opens the card for the output as it is now, without making it the player's.
func (p *Player) openCard() (heldCard, error) {
	f := formatFor(p.Output())
	pb, m, hold, mainline, err := openDevice(f)
	if err != nil {
		return heldCard{}, err
	}
	return heldCard{pb: pb, mixer: m, hold: hold, mainline: mainline, format: f}, nil
}

// useCard makes c the card the player plays to.
func (p *Player) useCard(c heldCard) {
	p.devMu.Lock()
	defer p.devMu.Unlock()
	p.pb, p.mixer, p.hold, p.pbFormat = c.pb, c.mixer, c.hold, c.format
	p.stormReset = stormReset(c.hold != nil)
	p.mainline = c.mainline
	p.cardless = false
}

// onMainline is whether the card is the 2nd gen Show 5's mainline one (openDevice).
func (p *Player) onMainline() bool {
	p.devMu.Lock()
	defer p.devMu.Unlock()
	return p.mainline
}

// accepts is whether what is queued will be played: the card is held, or there is none and a sink
// (Bluetooth) takes the sound instead.
func (p *Player) accepts() bool {
	p.devMu.Lock()
	defer p.devMu.Unlock()
	return p.pb != nil || p.cardless && p.sink.Load() != nil
}

// device is the hardware, or nils when it is not held.
func (p *Player) device() (playback, *alsa.Mixer) {
	p.devMu.Lock()
	defer p.devMu.Unlock()
	return p.pb, p.mixer
}

// route applies the output's sequence. The amplifier stays off: it is enabled separately, after
// the codec has settled.
func (p *Player) route() {
	p.pathMu.Lock()
	defer p.pathMu.Unlock()
	// A switch to the jack waiting for the old-gain audio to clear opens the path itself after.
	if p.draining {
		return
	}
	// The codec keeps its registers across a restart of the daemon, so the jack a previous run opened
	// is still open: the speaker closes it, as setOutput does. In dual-PCM OutputBoth, keep the jack
	// muted until the secondary stream is open.
	if p.out == OutputSpeaker || p.jackWaiting() {
		p.jackOff()
	}
	p.apply(p.activePath(p.out))
	p.jackAwake()
}

// jackWaiting reports whether OutputBoth requires a secondary jack stream that is not open yet.
func (p *Player) jackWaiting() bool {
	return p.out == OutputBoth && jackFormatFor(p.out) != nil && !p.jackDual.Load()
}

// activePath returns headphoneOff while a dual-PCM OutputBoth waits for its secondary stream,
// otherwise out's normal path. Called with pathMu held.
func (p *Player) activePath(out Output) []kctl {
	if out == OutputBoth && jackFormatFor(out) != nil && !p.jackDual.Load() {
		return headphoneOff
	}
	return p.path(out)
}

// path is out's sequence, with the Speaker gain in it where the board writes that with the path
// (gainOnPath). Every place that writes a path takes it from here, so a gain chosen once holds through
// a start, a route change, the jack coming and going, and a path written again (Reopen). Called with
// pathMu held, which is what guards gainDB where gainOnPath is set (setPathGain).
func (p *Player) path(out Output) []kctl {
	if !gainOnPath {
		if out == OutputSpeaker {
			return p.lineInPathOr(pathSequence[out])
		}
		return pathSequence[out]
	}
	return withSpeakerGain(pathSequence[out], out, p.gainDB)
}

// amp switches the speaker amplifier, where the device has a switch that is safe to touch: see
// AmpSwitch in paths_dot.go and paths_cronos.go. Turning it on also lets go of the amplifier's mute
// (MuteSwitch) once the stream is playing; before then Run lets go of it itself.
//
// A board with an idle gate (idleGate) and no AmpSwitch or MuteSwitch of its own (the 1st gen Show 5)
// switches that instead, in its own pop-free order, and on any output: switching on there is also
// waking it from an idle sleep, which a path written again (a start, a change of output, Reopen) is
// the moment for. The Echo 2nd gen's gate is its MuteSwitch, so it is switched here as before, and
// switching it on counts as awake for the idle gate.
func (p *Player) amp(on bool) {
	if p.gate != nil && AmpSwitch == "" && MuteSwitch == "" {
		if on {
			if p.gate.rest && p.ampRest() {
				return
			}
			p.ampWake()
		} else {
			p.ampSleep()
		}
		return
	}
	if AmpSwitch == "" && MuteSwitch == "" {
		return
	}

	p.pathMu.Lock()
	defer p.pathMu.Unlock()
	if on && p.gate != nil {
		// The mute is let go below: the idle gate must not believe the amplifier still asleep, or it
		// would hiss until the next sound woke it and the gate's count began again.
		p.idle.settled(ampAwake)
	}

	if p.out != OutputSpeaker {
		return
	}
	if !on {
		p.apply(ampOff())
		return
	}
	on1, release := ampOn(p.playing.Load())
	p.apply(on1)
	if len(release) > 0 {
		time.Sleep(muteSettle)
		p.apply(release)
	}
}

// unmute lets go of the amplifier's mute once the stream has started, where the speaker is the output
// and its path is in place.
func (p *Player) unmute() {
	if MuteSwitch == "" {
		return
	}
	p.pathMu.Lock()
	defer p.pathMu.Unlock()
	if p.out != OutputSpeaker || p.draining {
		return
	}
	if p.gate != nil {
		// A stream started again after an idle sleep: the mute is let go, so the gate is awake.
		p.idle.settled(ampAwake)
	}
	p.apply([]kctl{{name: MuteSwitch, value: "Off"}})
}

// stopped holds the amplifier's mute again as the stream ends, for whatever reason it ends.
func (p *Player) stopped() {
	p.playing.Store(false)
	if MuteSwitch == "" {
		return
	}
	p.pathMu.Lock()
	defer p.pathMu.Unlock()
	p.apply([]kctl{{name: MuteSwitch, value: "On"}})
}

// ampOff silences the speaker's amplifier: its mute first, where the board has one, then its switch.
func ampOff() []kctl {
	var seq []kctl
	if MuteSwitch != "" {
		seq = append(seq, kctl{name: MuteSwitch, value: "On"})
	}
	if AmpSwitch != "" {
		seq = append(seq, kctl{name: AmpSwitch, value: "Off"})
	}
	return seq
}

// ampOn is ampOff the other way round: the switch first (on), and the mute let go last (unmute),
// muteSettle later, and only when release says the stream is running. Without a mute, unmute is
// empty and on is all of it.
func ampOn(release bool) (on, unmute []kctl) {
	if AmpSwitch != "" {
		on = append(on, kctl{name: AmpSwitch, value: "On"})
	}
	if MuteSwitch != "" && release {
		unmute = append(unmute, kctl{name: MuteSwitch, value: "Off"})
	}
	return on, unmute
}

// Output reports which output the player is driving. It never waits on a switch in progress.
func (p *Player) Output() Output {
	out, _ := p.outNow.Load().(Output)
	return out
}

// setOutput moves the codec between the speaker and the headphone jack. The gain is re-derived
// because each output has its own curve. On a switch to the jack pathMu is let go while the audio
// already queued at the speaker's gain drains, with the jack still closed; draining keeps route from
// opening it meanwhile. On the Dot and the Spot the speaker is off then too. On the Show it plays on
// through the drain, which costs nothing there: both outputs have the same curve.
func (p *Player) setOutput(out Output) {
	p.pathMu.Lock()
	if p.out == out {
		p.pathMu.Unlock()
		return
	}
	p.out = out
	p.outNow.Store(out)
	// The tuning's history is of what went out the old way: Headphone to Both starts it again, and
	// it should not start from audio it never processed.
	p.stale.Store(true)
	p.lineInOver()
	p.apply(ampOff())
	if out == OutputHeadphone && p.sink.Load() == nil {
		if _, mixer := p.device(); mixer != nil {
			// Keep the jack closed until old-gain samples have cleared the playback ring.
			p.apply(headphoneOff)
			p.draining = true
			p.pathMu.Unlock()
			p.SetVolume(int(p.step.Load()))
			time.Sleep(time.Duration(period*(periods+1)) * time.Second / Rate)
			p.pathMu.Lock()
			p.draining = false
		}
	}
	if out == OutputSpeaker || p.jackWaiting() {
		p.apply(headphoneOff)
	}
	p.apply(p.activePath(out))
	p.jackAwake()
	p.pathMu.Unlock()

	p.SetVolume(int(p.step.Load()))
	if _, mixer := p.device(); mixer != nil {
		time.Sleep(codecSettle)
		p.amp(true)
	}

	slog.Info("output changed", "output", out)
}

// hasJackDetect is whether the board has a hardware plug-detect switch for its 3.5 mm jack.
// Boards with a jack but no hardware detect (paths_lidar.go) clear this so manual selection of
// Headphones / AUX and Line In is not blocked by DetectOutput reporting the speaker.
var hasJackDetect = true

// HasJackDetect reports whether the board can tell that something is in its jack.
func HasJackDetect() bool { return hasJackDetect }

// desiredOutput resolves the selected mode to the output the codec should use.
func (p *Player) desiredOutput(detected Output) Output {
	switch p.outputMode {
	case OutputModeSpeaker, OutputModeLineIn:
		return OutputSpeaker
	case OutputModeHeadphone:
		if !hasJackDetect || detected == OutputHeadphone {
			return OutputHeadphone
		}
		return OutputSpeaker
	case OutputModeBoth:
		if HasBoth && detected == OutputHeadphone {
			return OutputBoth
		}
		return detected
	default:
		return detected
	}
}

// SetOutputMode selects automatic jack detection, the speaker, headphones when plugged in, or the speaker
// with the jack an input.
func (p *Player) SetOutputMode(mode OutputMode) {
	p.outputModeMu.Lock()
	defer p.outputModeMu.Unlock()

	p.outputMode = mode
	p.lineInMode.Store(mode == OutputModeLineIn)
	p.setOutput(p.desiredOutput(DetectOutput()))
}

// Reopen writes the speaker's whole path again, the way Run first opens it: the init sequence, the
// route, and the amplifier once the codec has settled. Choosing Speakers when the speaker is already
// the output changes nothing in setOutput, and a path something has knocked out of place (#142) would
// stay that way until a restart; asking for the speaker by hand is the moment to put it back.
func (p *Player) Reopen() {
	p.pathMu.Lock()
	if p.out != OutputSpeaker || p.draining {
		p.pathMu.Unlock()
		return
	}
	p.apply(initSequence)
	mainline := p.onMainline()
	if !mainline && boardAmpQuiet != nil {
		if mixer := heldAmpMixer(p); mixer != nil {
			if err := boardAmpQuiet(mixer); err != nil {
				slog.Error("speaker: putting the amplifier in safe mode failed", "err", err)
			}
		}
	}
	if !mainline && boardAmpSetup != nil {
		if mixer := heldAmpMixer(p); mixer != nil {
			if err := boardAmpSetup(mixer); err != nil {
				slog.Error("speaker: amplifier setup failed; leaving safe mode on", "err", err)
			}
		}
	}
	p.jackOff()
	p.apply(p.path(OutputSpeaker))
	p.jackAwake()
	p.pathMu.Unlock()

	p.SetVolume(int(p.step.Load()))
	if _, mixer := p.device(); mixer != nil {
		time.Sleep(codecSettle)
		p.amp(true)
	}
	slog.Info("speaker path written again")
}

// watchJack tracks the physical headphone jack and updates playback routing. Without a switch in the jack
// there is nothing to track, and SetOutputMode does all the routing.
func (p *Player) watchJack(ctx context.Context) {
	if !hasJackDetect {
		return
	}
	t := time.NewTicker(jackPoll)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case <-t.C:
			detected := DetectOutput()

			p.pathMu.Lock()
			changed := p.jack != detected
			p.jack = detected
			p.pathMu.Unlock()

			if changed {
				p.OnJack.Emit(detected)
			}

			p.outputModeMu.Lock()
			p.setOutput(p.desiredOutput(detected))
			p.outputModeMu.Unlock()
		}
	}
}

// boardAmpSetup and boardAmpQuiet are board-specific amplifier hooks set by build-tagged board
// files (for example amp_brownie.go for the Echo Dot 4th gen MAX98396 revision). Nil elsewhere.
var (
	boardAmpSetup func(ampMixer) error
	boardAmpQuiet func(ampMixer) error
)

// heldAmpMixer returns the held mixer for board amplifier setup/quiet hooks. A variable for tests.
var heldAmpMixer = func(p *Player) ampMixer {
	if _, m := p.device(); m != nil {
		return m
	}
	return nil
}

// heldKctlMixer returns the held mixer for applyAll. A variable for tests.
var heldKctlMixer = func(p *Player) kctlMixer {
	if _, m := p.device(); m != nil {
		return m
	}
	return nil
}

// apply writes a mixer sequence in order, logging failures and continuing.
func (p *Player) apply(seq []kctl) { _ = p.applyAll(seq) }

// applyAll is apply that says whether every write was made: false with no mixer held, or when one
// failed (each failure is logged as apply logs it).
func (p *Player) applyAll(seq []kctl) bool {
	mixer := heldKctlMixer(p)
	if mixer == nil {
		return false
	}
	return applyTo(mixer, seq)
}

type kctl struct {
	name  string
	value string
	level int32
	blob  []byte
	// ifPresent writes the control only on a unit that has it: a part that differs between units of
	// the same model, rather than one that should always be there.
	ifPresent bool
	// whenPresent, if non-empty, skips the control unless this companion control exists on the mixer.
	// Used where two codecs expose the same control name with different semantics.
	whenPresent string
}

type kctlMixer interface {
	Find(name string) (alsa.Control, error)
	SetEnum(name, item string) error
	SetBytes(name string, data []byte) error
	SetInt(name string, v uint32) error
}

// applyTo is apply on a mixer that is not held yet, reporting whether every write was made.
func applyTo(mixer kctlMixer, seq []kctl) bool {
	ok := true
	for _, c := range seq {
		if c.whenPresent != "" {
			if _, err := mixer.Find(c.whenPresent); err != nil {
				slog.Debug("mixer guard control not on this unit", "control", c.name, "guard", c.whenPresent)
				continue
			}
		}
		if c.ifPresent {
			if _, err := mixer.Find(c.name); err != nil {
				slog.Debug("mixer control not on this unit", "control", c.name)
				continue
			}
		}
		var err error
		switch {
		case c.value != "":
			err = mixer.SetEnum(c.name, c.value)
		case c.blob != nil:
			err = mixer.SetBytes(c.name, c.blob)
		default:
			err = mixer.SetInt(c.name, uint32(c.level))
		}
		if err != nil {
			slog.Error("mixer write failed", "control", c.name, "err", err)
			ok = false
		}
	}
	return ok
}

// cardPlaying, where a board sets it, runs beside the stream each time the card starts taking it: for an
// amplifier that can only be set up while its clock runs. ctx ends with the stream.
var cardPlaying func(ctx context.Context)

// Run feeds the stream until ctx is canceled, writing silence when nothing is queued.
func (p *Player) Run(ctx context.Context) error {
	p.devMu.Lock()
	cardless, none := p.cardless, p.noPlayback
	p.devMu.Unlock()
	if cardless || none {
		open := p.openCard
		if none {
			open = nil
		}
		if !p.withoutCard(ctx, open) {
			return nil
		}
	}
	pb, _ := p.device()
	if pb == nil {
		return errors.New("speaker: the playback device is not held")
	}
	buf := make([]byte, period*Channels*Bits/8)
	defer raiseWritePriority()()

	// The order the vendor HAL uses on a route change: route with the amplifier off, let the
	// codec sit idle, enable the amplifier, then feed. An amplifier mute (MuteSwitch) is held through
	// all of it and let go once the card is playing, on silence or whatever is queued: after
	// unmuteAfter periods, when the ring has filled and the card has taken from it.
	defer p.stopped()
	out := p.Output()
	p.initializeMixer()
	// ampFault carries a level the cronos amplifier watcher found changed under playback (cronosAmpWatch).
	var ampFault chan error
	var cronosMixer *alsa.Mixer
	if p.mainline && layout.CronosMainline() {
		_, cronosMixer = p.device()
		if cronosMixer == nil {
			return errors.New("speaker: the mixer is not held")
		}
		err := cronosAmpSet(cronosMixer, cronosAmpDigital)
		tas := false
		if errors.Is(err, errAmpUnsupported) {
			// No MAX98396: a TAS5805M board plays through the 6.18 tas5805m driver (techo5#1134).
			if err = cronosTASSet(cronosMixer); err == nil {
				tas = true
			}
		}
		if err != nil {
			// Nothing is fed: the amplifier's levels are not what they must be, or it is not one we set up.
			_ = cronosAmpQuietNow(cronosMixer)
			if errors.Is(err, errAmpUnsupported) {
				// A board with neither amplifier 6.18 drives: that will not change, so stay silent.
				slog.Error("speaker: amplifier not supported; staying silent", "err", err)
				<-ctx.Done()
				return nil
			}
			// Anything else may pass: the service restarts the player (with its backoff) and tries again.
			slog.Error("speaker: amplifier setup failed; silent until the player restarts", "err", err)
			return err
		}
		if tas {
			slog.Info("speaker: amplifier set", "amp", "TAS5805M", "control", gainControl, "value", gainUnity, "db", 0)
		} else {
			slog.Info("speaker: amplifier set", "digital_control", cronosAmpDigital, "db", -63.5+0.5*float64(cronosAmpDigital),
				"speaker_control", cronosAmpSpeaker, "safe_mode", false)
			ampFault = make(chan error, 1) // the MAX98396 levels are watched under playback; the TAS5805M's are the driver's
		}
	}
	if !p.mainline && boardAmpSetup != nil {
		if err := boardAmpSetup(heldAmpMixer(p)); err != nil {
			slog.Error("speaker: amplifier setup failed; silent until the player restarts", "err", err)
			return err
		}
	}
	_, runMixer := p.device()
	var aux *dualJack
	var auxFailed *jackStream
	openAux := func(want *jackStream) {
		if want == nil || aux != nil || want.same(auxFailed) {
			return
		}
		p.pathMu.Lock()
		stillWant := jackFormatFor(p.out)
		if !want.same(stillWant) {
			p.pathMu.Unlock()
			return
		}
		nj, err := startDualJack(runMixer, want)
		p.pathMu.Unlock()
		if err != nil {
			slog.Error("speaker: opening dual jack stream failed; keeping speaker active alone",
				"device", want.device, "rate", want.rate, "err", err)
			auxFailed = want
			return
		}
		aux = nj
		p.jackDelay.reset()
		p.jackDual.Store(true)
	}
	closeAux := func() {
		if aux == nil {
			return
		}
		spec := aux.spec
		p.jackDual.Store(false)
		aux.close(nil)
		aux = nil
		p.jackDelay.reset()
		p.pathMu.Lock()
		// Mute LineOut before disconnecting the crossbar so teardown stays pop-free.
		if p.out != OutputHeadphone {
			p.apply(headphoneOff)
		}
		p.apply(spec.close)
		p.pathMu.Unlock()
	}
	defer closeAux()
	openAux(jackFormatFor(out))
	p.route()
	// Written on every start, even at 0 dB: 110 (0 dB) is the TAS5805M driver's own default (probe
	// sets its vol to 110, and every unmute writes that cached vol to the chip), so at 0 dB this
	// writes what is already there. But the driver keeps the last level written across a restart of
	// this service, so the saved gain, 0 dB included (settings reset, say), is written over it. Where
	// the gain goes with the path (gainOnPath), route has just written it.
	if !gainOnPath && gainOn(p.heldMixer()) {
		if err := p.applySpeakerGain(); err != nil {
			slog.Error("restoring speaker gain failed, continuing playback", "err", err)
		}
	}

	select {
	case <-ctx.Done():
		return nil
	case <-time.After(codecSettle):
	}

	p.amp(true)
	slog.Info("playback path up", "output", out)
	safe.Go("jack watcher", func() { p.watchJack(ctx) })
	safe.Go("heat watcher", func() { p.watchHeat(ctx) })
	if ampFault != nil {
		wctx, stopWatch := context.WithCancel(ctx)
		watched := make(chan struct{})
		// Run returns only once the watcher has: Close closes the mixer it reads.
		defer func() { stopWatch(); <-watched }()
		safe.Go("amplifier watcher", func() {
			defer close(watched)
			cronosAmpWatch(wctx, cronosMixer, cronosAmpDigital, cronosAmpPoll, ampFault)
		})
	}

	silence := make([]byte, len(buf))
	muted := 0 // periods written while an amplifier mute is still held

	// A card that runs faster than Rate is sent each period upsampled, with the board's trim (paths_*.go),
	// and a card sent 32-bit containers each sample widened. Both follow the format the device is open in,
	// which on a board with two (formatFor) changes with the output.
	p.devMu.Lock()
	cur := p.pbFormat
	p.devMu.Unlock()
	var up *audio.Upsampler
	var hw, wide []byte
	upFor := func(f cardFormat) {
		up, hw = nil, nil
		p.upLate.Store(0)
		if f.rate != Rate || hwTrimDB != 0 {
			up = audio.NewUpsampler(f.rate/Rate, upsampleTaps, f.chans(), math.Pow(10, hwTrimDB/20))
			// Its filter is linear phase: half its length late, at the card's rate.
			p.upLate.Store(int64(float64(f.rate/Rate*upsampleTaps-1) / 2 / float64(f.rate) * float64(time.Second)))
			hw = make([]byte, 0, len(buf)*f.rate/Rate*f.chans()/Channels)
			slog.Info("playback at the card's own rate", "rate", f.rate, "trim_db", hwTrimDB)
		}
	}
	upFor(cur)
	var tone ultraTone

	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		select {
		case err := <-ampFault: // nil on every board but cronos on 6.18: never ready
			return err
		default:
		}

		// Keep any secondary dual-PCM jack stream aligned with the selected output before reformatting
		// the primary stream (on MT8512 4.9, DL3 must release O20/O21 before DL2 moves to 48 kHz).
		out := p.Output() // once: both streams go by the same output
		wantJack := jackFormatFor(out)
		if wantJack == nil {
			auxFailed = nil
		}
		if aux != nil && (aux.failed.Load() || !wantJack.same(aux.spec)) {
			if aux.failed.Load() {
				auxFailed = aux.spec
			}
			closeAux()
		}

		// The output moved to one the device is opened differently for: it is closed and opened
		// again in the new format, here, where nothing else is writing to it.
		if want := formatFor(out); !want.same(cur) {
			np, err := p.reformat(ctx, pb, want)
			if err != nil {
				return err
			}
			pb, cur = np, want
			upFor(cur)
		}
		if wantJack != nil && aux == nil && !wantJack.same(auxFailed) {
			openAux(wantJack)
			if aux != nil {
				p.route()
			}
		}

		// An amplifier waking from its idle sleep (idle.go) is not ready for what is queued: the queue
		// waits, and the card gets silence, until it is.
		// Nor is a headphone path coming back from its own idle sleep (jack.go).
		p.driven = false
		p.jackFilled = false
		hold := p.gate != nil && p.idleStep()
		if HasJack && p.jackStep() {
			hold = true
		}
		if hold {
			clear(buf)
		} else {
			p.fill(buf)
		}
		spectrum.Speaker.PushStereo(buf)
		to := buf
		sinking := false
		if s := p.sink.Load(); s != nil {
			// The sink gets the audio; the codec keeps its pace on silence.
			s.push(buf)
			to = silence
			sinking = true
		}
		if aux != nil {
			if p.jackFilled && !sinking && !hold {
				aux.push(p.jackOut)
			} else {
				// Clear any tail held in jackDelay so exiting hold or sink playback never replays stale audio.
				p.jackDelay.reset()
				aux.push(silence)
			}
		}
		sent := to
		if softEQ != nil && !sinking {
			softEQ(to)
		}
		if ch := cur.chans(); ch != Channels {
			// A card with a slot per driver: the sink, the spectrum and the echo reference keep the
			// stereo period, the card gets the drivers.
			p.spread = p.spreadDrivers(to, ch, p.driven && !sinking, p.spread[:0])
			to = p.spread
		}
		if up != nil {
			hw = up.S16LE(to, hw[:0])
			to = hw
			// Over the card's rate, above everything Rate can carry, and only into the copy the
			// upsampler made: the sink and the echo reference never hear it.
			tone.mix(hw, cur.chans(), cur.rate, p.Ultrasound(), p.ultraLevel())
		}
		if cur.bits == 32 {
			wide = widenS16(to, wide[:0])
			to = wide
		}
		err := p.send(ctx, pb, to)
		for errors.Is(err, errStorm) {
			slog.Warn("speaker: nothing but underruns, opening playback again", "times", p.underruns.Load())
			np, rerr := p.reopen(ctx, pb, cur, false)
			if rerr != nil {
				err = rerr
				break
			}
			pb = np
			err = p.send(ctx, pb, to)
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if !p.playing.Load() {
			if muted++; muted >= unmuteAfter {
				p.playing.Store(true)
				p.unmute()
				if cardPlaying != nil {
					actx, stop := context.WithCancel(ctx)
					defer stop()
					safe.Go("amplifier setup", func() { cardPlaying(actx) })
				}
			}
		}
		// What the card holds now is what the period rendered next waits behind, so it is read here,
		// between the write and the render, and published with the count it belongs to: in frames at
		// Rate, which is what everything placing audio counts in.
		d, err := pb.Delay()
		d = d * Rate / cur.rate
		at := time.Now()
		w := p.written.Add(period)
		if err == nil && d >= 0 {
			p.ring.Store(&ringReading{written: w, frames: int64(d), at: at})
			if aux != nil {
				aux.logSync(d, p.jackDelay.frames)
			}
			if softRef && echoref.InUse() {
				// The canceller subtracts what the room actually hears. On a split board that is the drivers
				// after the crossover, EQ and limiters (spreadDrivers), not the pre-split stereo: sum them
				// into the reference so it carries the DSP'd spectrum, with the split's own latency (already
				// in the driver samples) accounted for.
				ref := sent
				if cur.chans() != Channels {
					p.aecRef = downmixRef(p.spread, cur.chans(), p.refSign, p.aecRef[:0])
					ref = p.aecRef
				}
				echoref.Push(ref, Rate, at.Add(time.Duration(d)*time.Second/Rate+OutputExtra+boardOutputLate+
					time.Duration(p.upLate.Load())))
			}
		} else {
			p.ring.Store(nil)
		}
	}
}

// reformat closes pb and opens the stream again in want, on the card and mixer already held, and puts
// the new stream where the rest of the player finds it. What was still in the old ring is dropped: a
// change of output is a moment of quiet anyway (setOutput). A stream that will not open is tried again a
// few times; after that the error ends Run, and the service restarts the player, which opens the device
// in the format of the output it then has. The format's routes can change what the output's path set
// (the jack's mutes the amplifier), so the path is written again once the stream is open.
func (p *Player) reformat(ctx context.Context, pb playback, want cardFormat) (playback, error) {
	return p.reopen(ctx, pb, want, true)
}

// reopen is reformat, writing the output's path again only with route. A stream opened again as it was
// (errStorm) leaves the mixer alone: the path would let go of the mute in front of an amplifier the idle gate
// has put to sleep, behind the gate's back.
func (p *Player) reopen(ctx context.Context, pb playback, want cardFormat, route bool) (playback, error) {
	p.reforming.Store(true)
	defer p.reforming.Store(false) // once the path is written again too
	_, mixer := p.device()
	_ = pb.Close()
	// Nothing holds a stream until the new one opens, so a Close meanwhile (a shutdown during a wait
	// below) does not close this one a second time.
	p.devMu.Lock()
	p.pb = nil
	p.devMu.Unlock()
	p.ring.Store(nil)
	var err error
	for try := 0; try < reopenTries; try++ {
		var np playback
		if np, err = reopenPlayback(mixer, want); err == nil {
			p.devMu.Lock()
			p.pb, p.pbFormat = np, want
			p.devMu.Unlock()
			if route {
				p.route()
			}
			slog.Info("playback opened again for the output", "output", p.Output(), "rate", want.rate, "bits", want.bits)
			return np, nil
		}
		slog.Warn("speaker: opening playback again failed", "rate", want.rate, "bits", want.bits, "err", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(reopenWait):
		}
	}
	return nil, fmt.Errorf("speaker: opening playback again at %d Hz: %w", want.rate, err)
}

// softEQ, where a board sets it, shapes each period for the speaker, in place, as the last thing before the
// card (eq_iris.go): S16_LE stereo at Rate. A sink gets the audio without it.
var softEQ func(period []byte)

// reopenTries and reopenWait are how often, and how far apart, reformat tries a stream that will not open.
const (
	reopenTries = 3
	reopenWait  = 200 * time.Millisecond
)

// widenS16 appends in, S16_LE samples, to out as S24_LE ones: 24 bits in the low three bytes of a
// 32-bit container, the 16 at the top of the 24 and the fourth byte the sign, so full scale stays full
// scale. For a card that is sent 32-bit containers (cardFormat.bits). S24_LE rather than S32_LE because the Echo
// Dot 3's TAS2770 plays nothing at all of S32_LE, while S24_LE plays (unit 1, 2026-10-23).
func widenS16(in, out []byte) []byte {
	for i := 0; i+1 < len(in); i += 2 {
		sign := byte(0)
		if in[i+1]&0x80 != 0 {
			sign = 0xff
		}
		out = append(out, 0, in[i], in[i+1], sign)
	}
	return out
}

// send writes one period, putting the same buffer back after an underrun rather than refilling. fill
// has already taken these frames off the queue, so starting over would play the period after them and
// lose these.
//
// The driver may also take only part of it: a signal that lands mid-write, and the runtime sends one
// to preempt goroutines, ends the write with however many frames had gone in. The rest follow.
func (p *Player) send(ctx context.Context, to io.Writer, buf []byte) error {
	for {
		n, err := to.Write(buf)
		if err == nil {
			if n >= len(buf) {
				return nil
			}
			if n <= 0 {
				// Nothing taken and nothing wrong would loop here for good.
				return io.ErrShortWrite
			}
			buf = buf[n:]
			continue
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != alsa.ErrUnderrun {
			return err
		}
		times := p.underruns.Add(1)
		if since, longest, ok := p.dry.underrun(time.Now()); ok {
			slog.Warn("playback underrun", "times", times, "since_last_line", since,
				"longest_render_ms", longest.Milliseconds())
		}
		if p.stormReset && p.storm.underrun(time.Now()) {
			return errStorm
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

// fill takes what is queued and pads the rest with silence.
func (p *Player) fill(buf []byte) {
	p.mu.Lock()
	take := min(len(p.pending), period*Channels)
	chunk := p.pending[:take]
	p.pending = p.pending[take:]
	if len(p.pending) == 0 {
		p.pending = nil
	}
	p.overlay = max(0, p.overlay-take)
	bedTake := min(len(p.bed), period*Channels)
	bed := p.bed[:bedTake]
	p.bed = p.bed[bedTake:]
	if len(p.bed) == 0 {
		p.bed = nil
	}
	underTake := min(len(p.under), period*Channels)
	under := p.under[:underTake]
	p.under = p.under[underTake:]
	if len(p.under) == 0 {
		p.under = nil
	}
	rang := min(len(p.bell), period*Channels)
	bell := p.bell[:rang]
	p.bell = p.bell[rang:]
	if len(p.bell) == 0 {
		p.bell = nil
	}
	p.mu.Unlock()

	p.said.note(chunk, int(p.role.Load()) == RoleVoice)

	// The queue emptied part way through this buffer, so silence is spliced into whatever was
	// playing. At the end of a reply that is expected; repeatedly during one means audio is
	// arriving slower than it plays out.
	if take > 0 && take < period*Channels {
		p.splices.Add(1)
	}
	if bedTake > 0 && bedTake < period*Channels {
		p.bedSplices.Add(1)
	}

	// The queue and a Source place audio differently — one in order, one by frame index — so they are
	// summed rather than one replacing the other, and a reply still sounds over a room stream.
	rendered := p.render()

	if p.musicOn.Load() {
		p.music.Feed(bed, rendered, Rate, period)
	}

	// The internal speakers are mixed to mono unless athena has explicitly enabled
	// stereo, which preserves independent driver processing including EQ.
	// The line-out and an external sink always receive stereo and remain untuned.
	sinking := p.sink.Load() != nil
	out := p.Output()
	speaker := (out == OutputSpeaker || out == OutputBoth) && !sinking
	// A board with a slot per driver takes left and right whole: its tweeters are a side each.
	stereo := p.stereo.Load() || p.slots != nil
	mono := speaker && !stereo
	mixAfter := mono && p.linked != nil

	// The write loop runs whether or not anything is playing, since the amplifier hisses when nothing
	// drives the DAC, and tuning silence costs what tuning music costs. The block after the audio stops
	// still goes through: that is the filter's own length, and it holds the tail.
	fed := take > 0 || bedTake > 0 || underTake > 0 || len(rendered) > 0 || rang > 0
	drain := fed || p.fed
	p.fed = fed

	// The tuning is for the internal drivers, not a line-out or external sink. In Both mode with a
	// shared mixer, both outputs receive the same tuned signal; where a secondary jack PCM stream is
	// active (jackDual), the jack receives its own untuned stereo copy delayed to match tuneLate + upLate.
	// Publish tuneLate whenever the tuning is active on this output (even while idle) so Latency
	// and Position already include the chain's delay before the first frame of a stream arrives.
	willTune := speaker && p.hasTuning() && p.on.Load()
	if willTune {
		p.tuneLate.Store(int64(p.tuneDelay))
	} else {
		p.tuneLate.Store(0)
	}
	if late := p.LateBy(); late != p.toldLate {
		p.toldLate = late
		p.OnLate.Emit(struct{}{})
	}
	tuned := willTune && drain
	jackDual := out == OutputBoth && !sinking && p.jackDual.Load()
	p.jackFilled = jackDual
	if jackDual && len(p.jackRaw) < period*Channels*2 {
		p.jackRaw = make([]byte, period*Channels*2)
		p.jackOut = make([]byte, period*Channels*2)
	}

	// There is one gain after the tuning, so two levels are made from it: the output goes at the
	// louder of the two, and whichever lane is quieter is scaled down by the difference before the
	// mix. The music comes out at the media volume either way, and a muted one stays muted under
	// the alarm. On the tuned path the compressor narrows that difference a little, since it works
	// on the sum; the lane that sets the output level is exact.
	//
	// The two are compared at the level they come out at: tuned with a curve in front, that is the
	// curve's, which can rise where the usual one stands still (the Spot's and the Dot's vendor curves
	// repeat values near the top).
	// A panel plays at Android's volume, which a ring raises for as long as it sounds (paths_panel.go);
	// an Echo's volume is all here.
	//
	// The queue (replies, announcements, a call's far end) and the underlay (a call's, under a reply)
	// sit at their own steps when a voice or call volume is set (lanes), and join the same balance.
	// One that sounds louder than the media volume counts for as long as it has audio, and a second
	// after, so the level does not jump in the gaps of one reply.
	ringing := rang > 0 || p.ringing.Load()
	mainStep := int(p.step.Load())
	queueStep, underStep := p.laneSteps(mainStep)
	for i, on := range [2]bool{take > 0, underTake > 0} {
		if on {
			p.held[i] = Rate / period
		} else if p.held[i] > 0 {
			p.held[i]--
		}
	}
	queueOn := queueStep > mainStep && p.held[0] > 0
	underOn := underStep > mainStep && p.held[1] > 0
	need, needOn := int(p.bellStep.Load()), ringing
	if queueOn {
		need, needOn = max(need, queueStep), true
	}
	if underOn {
		need, needOn = max(need, underStep), true
	}
	p.followRing(needOn, need)
	p.sinkRing(needOn, need)
	gain, step := p.Volume(), mainStep
	mediaK, bellK, queueK, underK := float32(1), float32(0), float32(1), float32(1)
	// Read once, so a period goes out on one curve even when Louder top volume changes during it.
	curve := p.inFront()
	if ringing || queueStep != mainStep || underStep != mainStep {
		var first *[VolumeSteps + 1]float64
		if tuned {
			first = curve
		}
		bs := int(p.bellStep.Load())
		var k [nLanes]float32
		k, gain, step = laneBalance(first, out, [nLanes]laneIn{
			laneMedia: {true, step, gain},
			laneQueue: {queueOn, queueStep, p.gainFor(queueStep)},
			laneUnder: {underOn, underStep, p.gainFor(underStep)},
			laneBell:  {ringing, bs, p.gainFor(bs)},
		})
		mediaK, queueK, underK, bellK = k[laneMedia], k[laneQueue], k[laneUnder], k[laneBell]
	}

	// Where the tuning has a curve of its own the volume goes in front of it, as the vendor's chain
	// has it, scaled from the gain worked out above so a bell over the music keeps its balance.
	pre, post := float32(1), gain
	if tuned && curve != nil {
		pre, post = gain*firstRatio(curve, out, step), 1
	}
	// A change of level ramps across the period rather than stepping at its start, from where the
	// last period ended; a change between tuned and untuned, or in laneBalance's lane weights,
	// steps so the lane factor and output gain stay paired across the boundary.
	curK := [nLanes]float32{mediaK, queueK, underK, bellK}
	from, to := p.ramp, rampLevels{set: true, tuned: tuned, pre: pre, post: post, gain: gain, lanes: curK}
	if !from.set || from.tuned != tuned || from.lanes != curK {
		from = to
	}
	p.ramp = to

	// The vendor tunes by volume: each bucket has a filter of its own, and on the Show the quiet ones
	// carry more bass and treble rather than simply less of everything. Telling the chain where the
	// dial is picks the one it meant.
	if tuned {
		share := float64(step) / VolumeSteps
		if p.level != nil {
			share = p.level[max(0, min(step, VolumeSteps))]
		}
		heat := int(p.heat.Load())
		for _, chain := range p.chains {
			chain.Volume(share)
			chain.Throttle(heat)
		}
		if p.linked != nil {
			p.linked.Volume(share)
			p.linked.Throttle(heat)
		}
		if p.split != nil {
			p.split.Volume(share)
			p.split.Throttle(heat)
		}
		want, _ := p.tone.Load().(asp.Tone)
		want.Peaks, _ = p.addonTone.Load().([asp.MaxTonePeaks]asp.Peak)
		want = toneFor(want, p.tuning.FlatAlerts(), p.speaking.Load() > 0, ringing, p.clearer.Load())
		if want != p.applied {
			for _, chain := range p.chains {
				chain.SetTone(want)
			}
			if p.linked != nil {
				p.linked.SetTone(want)
			}
			if p.split != nil {
				p.split.SetTone(want)
			}
			p.applied = want
		}
	}

	// Without a tuning, Bass and Treble are a stage of their own over the same samples. Flat, it is not
	// there: the loop below writes the period, and nothing touches it afterwards.
	var plainWant asp.Tone
	shaped := false
	if p.plainTone != nil {
		plainWant = p.plainToneFor()
		if mono && !tuned && drain {
			shaped = p.plainTone.Active(plainWant)
		} else {
			p.plainTone.Settle(plainWant)
		}
	}
	if shaped && p.plainLane == nil {
		p.plainLane, p.plainDry = make([]float32, period), make([]float32, period)
	}

	minStep := topLimitStep()
	topLimit := speaker && minStep > 0 && step >= minStep
	if !speaker {
		p.topLim.reset()
	}

	for i, j := 0, 0; i < period*Channels; i, j = i+Channels, j+1 {
		var l, r int32
		if i < len(chunk) {
			l = int32(chunk[i])
		}
		if i+1 < len(chunk) {
			r = int32(chunk[i+1])
		}
		if i < len(bed) {
			l += int32(bed[i])
		}
		if i+1 < len(bed) {
			r += int32(bed[i+1])
		}
		if i < len(under) {
			l += int32(under[i])
		}
		if i+1 < len(under) {
			r += int32(under[i+1])
		}
		if i < len(rendered) {
			l += int32(rendered[i])
		}
		if i+1 < len(rendered) {
			r += int32(rendered[i+1])
		}
		if queueK != mediaK || underK != mediaK {
			// Lanes at levels of their own are scaled apart, from the samples rather than the sum.
			for c, to := range [2]*int32{&l, &r} {
				*to = int32((sampleAt(bed, i+c)+sampleAt(rendered, i+c))*mediaK +
					sampleAt(chunk, i+c)*queueK + sampleAt(under, i+c)*underK + sampleAt(bell, i+c)*bellK)
			}
		} else if mediaK != 1 || bellK != 0 {
			var bl, br float32
			if i < len(bell) {
				bl = float32(bell[i])
			}
			if i+1 < len(bell) {
				br = float32(bell[i+1])
			}
			l = int32(float32(l)*mediaK + bl*bellK)
			r = int32(float32(r)*mediaK + br*bellK)
		}
		if jackDual {
			jk := ramped(from.gain, gain, j)
			binary.LittleEndian.PutUint16(p.jackRaw[i*2:], uint16(limit(float32(l)*OutputBoost*jk)))
			binary.LittleEndian.PutUint16(p.jackRaw[(i+1)*2:], uint16(limit(float32(r)*OutputBoost*jk)))
		}
		// The real athena speaker wiring reverses the standard PCM L/R order.
		// Apply this before either DSP branch so the same physical mapping is
		// used with tuning enabled or disabled. The software reference taps
		// the post-DSP PCM that is actually sent to the ALSA playback device.
		if speaker && stereo && p.swapLR {
			l, r = r, l
		}
		// Where the vendor mixes after its tuning, the tuned lanes take L and R and mixAfter mixes them.
		if mono && !(tuned && mixAfter) {
			l = (l + r) / 2
			r = l
		}
		if tuned {
			k := ramped(from.pre, pre, j)
			p.lanes[0][j] = float32(clamp(l)) / full * k
			if stereo || mixAfter {
				p.lanes[1][j] = float32(clamp(r)) / full * k
			}
			continue
		}
		k := ramped(from.gain, gain, j)
		if shaped {
			v := float32(l) * OutputBoost * k
			p.plainLane[j], p.plainDry[j] = v/full, float32(limit(v))/full
			continue
		}
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(limit(float32(l)*OutputBoost*k)))
		binary.LittleEndian.PutUint16(buf[(i+1)*2:], uint16(limit(float32(r)*OutputBoost*k)))
	}
	if jackDual {
		dFrames := int(math.Round(float64(p.tuneLate.Load()+p.upLate.Load()) * Rate / float64(time.Second)))
		p.jackDelay.setDelay(dFrames)
		p.jackDelay.apply(p.jackRaw[:period*Channels*2], p.jackOut[:period*Channels*2])
	}
	if shaped {
		p.plainTone.Process(p.plainLane, p.plainDry, plainWant)
		for j, v := range p.plainLane {
			s := uint16(clamp16(v * full))
			binary.LittleEndian.PutUint16(buf[j*Channels*2:], s)
			binary.LittleEndian.PutUint16(buf[(j*Channels+1)*2:], s)
		}
	}
	if !tuned {
		if (topLimit && drain) || !p.topLim.idle() {
			p.topLim.processS16Stereo(buf, topLimit)
		}
		return
	}

	// Resetting belongs to whoever processes, so a toggle only says that the history is no longer
	// about what is playing.
	stale := p.stale.Swap(false)

	// Without a curve of its own, the volume attenuates what the tuning produced: the compressor
	// then works on full-scale music at every volume. Each driver has independent limiter state;
	// in mono the second chain, where there is one, waits, and is reset when stereo comes back.
	if p.split != nil {
		if stale {
			p.split.Reset()
		}
		// The lanes keep the content stage's left and right, for the sink, the spectrum and the
		// echo reference; the drivers go to the card (spreadDrivers).
		_ = p.split.Process(p.lanes[:Channels], p.drivers)
		p.driven = true
		if from.post != 1 || post != 1 {
			for _, d := range p.drivers {
				for j := range d {
					d[j] *= ramped(from.post, post, j)
				}
			}
		}
	} else if mixAfter {
		if stale {
			p.linked.Reset()
		}
		p.linked.Process(p.lanes[:Channels])
		// The vendor's ChannelMapper for one driver: half of each.
		l, r := p.lanes[0][:period], p.lanes[1][:period]
		for j := range l {
			l[j] = float32(0.5*l[j]) + float32(0.5*r[j])
		}
	} else {
		for i, chain := range p.chains {
			if stale {
				chain.Reset()
			}
			if i == 0 || stereo {
				chain.Process(p.lanes[i])
			}
		}
	}
	// On radar at steps 29 and 30, hold loud sustained output under topLimitCeiling after the EQ,
	// the vendor MBCL limiter, and the +3 dB output trim, and before the samples go out to the DAC
	// and the software echo reference (top_limit.go).
	if topLimit || !p.topLim.idle() {
		// The post gain is folded into every lane that goes out, so a stereo output's right lane
		// never loses it. The limiter itself holds lane 0 only: it runs on radar, which is mono.
		if from.post != 1 || post != 1 {
			for i := range p.lanes {
				if i > 0 && !stereo {
					break
				}
				for j := range p.lanes[i] {
					p.lanes[i][j] *= ramped(from.post, post, j)
				}
			}
			from.post, post = 1, 1
		}
		p.topLim.processFloat(p.lanes[0], topLimit)
	}
	right := p.lanes[0]
	if stereo {
		right = p.lanes[1]
	}
	for i, j := 0, 0; i < period*Channels; i, j = i+Channels, j+1 {
		k := ramped(from.post, post, j)
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(clamp16(p.lanes[0][j]*full*k)))
		binary.LittleEndian.PutUint16(buf[(i+1)*2:], uint16(clamp16(right[j]*full*k)))
	}
}

// rampLevels are the gains a period went out at (fill).
type rampLevels struct {
	set, tuned      bool
	pre, post, gain float32
	lanes           [nLanes]float32
}

// ramped is the gain at sample j of a period that goes from a to b: b at its last sample, and b all
// along where they are the same.
func ramped(a, b float32, j int) float32 {
	if a == b {
		return b
	}
	return a + (b-a)*float32(j+1)/period
}

// toneFor is the tone the tuning plays: the listener's shelves and any add-on peaking filters
// (sound.tone, #927), all flat while words or a ring play where the tuning has it so
// (asp.Tuning.FlatAlerts), with Clearer speech's cut under words.
func toneFor(t asp.Tone, flatAlerts, words, ringing, clearer bool) asp.Tone {
	if flatAlerts && (words || ringing) {
		t.Bass, t.Treble = 0, 0
		t.Peaks = [asp.MaxTonePeaks]asp.Peak{}
	}
	if clearer && words {
		t.Speech = asp.SpeechCut
	}
	return t
}

// render asks the Source for this period. Called only from the write loop, so the buffer is reused.
func (p *Player) render() []int16 {
	p.srcMu.Lock()
	src := p.src
	p.srcMu.Unlock()

	if src != p.srcWas {
		p.srcWas = src
		p.srcJoint.Cut()
	}
	if src == nil && p.srcJoint.Idle() {
		return nil
	}
	if cap(p.srcBuf) < period*Channels {
		p.srcBuf = make([]int16, period*Channels)
	}
	p.srcBuf = p.srcBuf[:period*Channels]
	clear(p.srcBuf)
	if src == nil {
		p.srcJoint.Run(p.srcBuf)
		return p.srcBuf
	}

	began := time.Now()
	src.Render(p.written.Load(), p.srcBuf)
	done := time.Now()
	p.dry.rendered(done, done.Sub(began))
	p.srcJoint.Run(p.srcBuf)
	if slices.ContainsFunc(p.srcBuf, func(s int16) bool { return s != 0 }) {
		p.srcQuiet.Store(0)
	} else if q := p.srcQuiet.Load(); q < srcQuietAfter {
		// A swap, not a store: an Attach in between has put the count back for a new Source.
		p.srcQuiet.CompareAndSwap(q, q+1)
	}
	return p.srcBuf
}

// Play queues interleaved stereo samples.
//
// Audio offered while nothing will play it (accepts) is dropped rather than queued. Nothing is draining the
// queue then, so it would grow for as long as the speaker stayed away — and a device that cannot play
// should say so in the log rather than in memory.
func (p *Player) Play(samples []int16) {
	if !p.accepts() {
		if n := p.deaf.Add(1); n == 1 || n%100 == 0 {
			slog.Warn("audio dropped, no playback device", "times", n)
		}
		return
	}

	p.mu.Lock()
	p.pending = append(p.pending, samples...)
	p.mu.Unlock()
}

// Take empties the queue and hands back what had not been played, so a sound that yields to another
// can carry on from where it was rather than skipping whatever it had queued.
func (p *Player) Take() []int16 {
	p.mu.Lock()
	defer p.mu.Unlock()

	pending := p.pending
	p.pending = nil
	p.overlay = 0
	return pending
}

// Adjust rewrites the queue in place. Taking it out and putting it back would leave it empty in
// between, and fill pads an empty queue with silence.
func (p *Player) Adjust(rewrite func([]int16)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	rewrite(p.pending)
}

// PlayVoice queues 16 kHz mono audio, which is what Home Assistant's pipeline sends. The codec
// only accepts 48 kHz stereo, so it is interpolated up and duplicated across both channels. The
// resampler carries state between calls, so a reply delivered in chunks is one continuous signal.
func (p *Player) PlayVoice(mono []int16) {
	p.voiceMu.Lock()
	out := p.voice.Run(mono, make([]int16, 0, len(mono)*VoiceUpsample*Channels))
	p.voiceMu.Unlock()

	p.Play(out)
}

// PlayVoiceAt queues mono speech at rate. Speech at VoiceRate goes through the voice resampler as
// PlayVoice does. Speech at Rate, the rate everything up to the card is mixed at on every board, is
// only spread across both channels: a reply Home Assistant made at the card's rate keeps the whole band
// its engine made, where bringing it to VoiceRate first cut everything above 8 kHz (#858). It is scaled
// by the same headroom the voice filter carries (voiceHeadroom), so a reply is as loud at one rate as at
// the other and the lanes stay balanced. Any other rate is brought to Rate first, with no history kept
// between calls: what Home Assistant converts arrives at one of the two.
func (p *Player) PlayVoiceAt(mono []int16, rate int) {
	switch rate {
	case VoiceRate:
		p.PlayVoice(mono)
		return
	case Rate:
	default:
		c := audio.NewConverter(rate, Rate, 1)
		if c == nil {
			slog.Warn("speech dropped, no way to its rate", "rate", rate)
			return
		}
		// In int64: len*Rate passes a 32-bit int after about a second of speech on the 32-bit boards.
		mono = c.Run(mono, make([]int16, 0, int(int64(len(mono))*Rate/int64(max(rate, 1)))+1))
	}
	p.Play(FullRateVoice(mono, make([]int16, 0, len(mono)*Channels)))
}

// FullRateVoice appends mono speech at Rate to out as the interleaved stereo the mix takes, with the
// voice filter's headroom so it plays at the level the same speech at VoiceRate would.
func FullRateVoice(mono, out []int16) []int16 {
	for _, s := range mono {
		v := int16(float32(s) * voiceHeadroom)
		out = append(out, v, v)
	}
	return out
}

// Drain discards anything queued but not yet played, for a barge-in. The resampler's history goes
// with it: whatever comes next is a different utterance.
func (p *Player) Drain() {
	p.mu.Lock()
	p.pending = nil
	p.overlay = 0
	p.mu.Unlock()

	p.voiceMu.Lock()
	p.voice.Reset()
	p.voiceMu.Unlock()
}

// SetResampling picks how voice is stretched to the playback rate and reports what it settled on,
// which is the filter for anything this build does not have. It takes effect on the next reply.
func (p *Player) SetResampling(r config.Resampling) config.Resampling {
	p.voiceMu.Lock()
	defer p.voiceMu.Unlock()

	p.voice, p.resampling = NewResampler(r)
	return p.resampling
}

// CanStereo is whether this board's internal speakers can play stereo: athena's two drivers.
func (p *Player) CanStereo() bool { return p.canStereo }

// SetStereo plays the internal speakers in stereo or mono from the next block on, and reports what it
// settled on, which is mono on a board without two drivers. A change starts the tuning's history
// again, as turning the tuning on does.
func (p *Player) SetStereo(on bool) bool {
	on = on && p.canStereo
	if p.stereo.Swap(on) != on {
		p.stale.Store(true)
	}
	return on
}

// hasTuning is whether the tuning loaded: per lane, or linked over both.
func (p *Player) hasTuning() bool { return len(p.chains) > 0 || p.linked != nil || p.split != nil }

// SetASP turns the driver tuning on or off and reports what it settled on, which is off on a device
// whose tuning never loaded.
func (p *Player) SetASP(on bool) bool {
	on = on && p.hasTuning()
	if on && !p.on.Load() {
		p.stale.Store(true)
	}
	p.on.Store(on)
	return on
}

// SetTone hands the write loop the listener's own shelves. They are the tuning's own stage, or one by
// itself on a board without a tuning that has one (ToneWithoutTuning); a device that is neither plays on
// as it was.
func (p *Player) SetTone(t asp.Tone) { p.tone.Store(t) }

// SetAddonTone hands the write loop an add-on's peaking filters (sound.tone, #927), applied in the
// tuning right after Bass and Treble. Kept separate from SetTone so changing Bass or Treble never
// clears the add-on's filters and vice versa. Passing nil or an empty slice clears them.
func (p *Player) SetAddonTone(peaks []asp.Peak) {
	var arr [asp.MaxTonePeaks]asp.Peak
	n := min(len(peaks), asp.MaxTonePeaks)
	copy(arr[:n], peaks[:n])
	p.addonTone.Store(arr)
}

// AddonTone is the add-on peaking filters currently handed to the write loop, up to the last non-zero
// slot (nil when flat).
func (p *Player) AddonTone() []asp.Peak {
	arr, _ := p.addonTone.Load().([asp.MaxTonePeaks]asp.Peak)
	n := 0
	for i, pk := range arr {
		if pk != (asp.Peak{}) {
			n = i + 1
		}
	}
	if n == 0 {
		return nil
	}
	out := make([]asp.Peak, n)
	copy(out, arr[:n])
	return out
}

// SetClearerSpeech turns Clearer speech on or off: while words play, the tuning's low band comes down
// (asp.SpeechCut). It is the tuning's own stage, so it does nothing where the tuning is off.
func (p *Player) SetClearerSpeech(on bool) { p.clearer.Store(on) }

// Tone is what the shelves are set to.
func (p *Player) Tone() asp.Tone {
	t, _ := p.tone.Load().(asp.Tone)
	return t
}

// ASP reports whether the driver tuning is being applied.
func (p *Player) ASP() bool { return p.on.Load() }

// Resampling is the one in use.
func (p *Player) Resampling() config.Resampling {
	p.voiceMu.Lock()
	defer p.voiceMu.Unlock()
	return p.resampling
}

// Splices counts how many times the queue has run dry part way through a buffer.
func (p *Player) Splices() uint64 { return p.splices.Load() }

func (p *Player) Underruns() uint64 { return p.underruns.Load() }

// Clipped counts voice samples that came out of the resampler past full scale.
func (p *Player) Clipped() uint64 {
	p.voiceMu.Lock()
	defer p.voiceMu.Unlock()
	return p.voice.Clipped()
}

// Queued reports how many frames are waiting, so a caller can tell when playback has finished.
func (p *Player) Queued() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.pending) / Channels
}

// Sounding is whether anything is on its way out of the speaker: a sound queued, the music's bed, an
// underlay, a bell, or a source placing audio by frame (Attach) that has placed some in the last two
// seconds. The silence fill pads in when nothing is queued is not, and nor is a source with nothing to
// place, such as a stream paused at the server. For whoever needs to know whether the room is hearing
// the device now (feature/takes), which Backgrounds' top cannot say: a paused track keeps its place there.
func (p *Player) Sounding() bool {
	p.mu.Lock()
	queued := len(p.pending)+len(p.bed)+len(p.under)+len(p.bell) > 0
	p.mu.Unlock()
	if queued {
		return true
	}
	p.srcMu.Lock()
	defer p.srcMu.Unlock()
	return p.src != nil && p.srcQuiet.Load() < srcQuietAfter
}

// Note is one tone in a chime. A zero frequency is a rest.
type Note struct {
	Freq float64
	Ms   int

	// Clip is a recorded sound played in the note's place (clips.go); Ms is then its length.
	Clip *Clip
}

// Beep queues a tone.
func (p *Player) Beep(freq float64, ms int, level float64) {
	p.Chime(level, Note{Freq: freq, Ms: ms})
}

// Chime sounds notes back to back, each shaped by the same short envelope so the joins do not click.
//
// A tone is feedback, so it mixes into whatever is queued rather than waiting behind it: queued audio
// is a reply's cushion or, when the reply came as a file, all of it, and a beep that waits is a beep
// that arrives after the answer.
func (p *Player) Chime(level float64, notes ...Note) {
	var out []int16
	peakCap := p.toneCapAt(0)
	for _, n := range notes {
		out = append(out, toneCapped(n, level, peakCap)...)
	}
	p.Overlay(out)
}

// Overlay mixes samples into what is already queued, extending the queue if they outlast it. Sums are
// clamped: two things at once are louder than either, and wrapping would turn that into a crack.
func (p *Player) Overlay(samples []int16) {
	if !p.accepts() {
		p.Play(samples)
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.pending = mix(p.pending, samples)
	p.overlaid(len(samples))
}

// overlaid notes that the first n samples of the queue now carry an overlay. Called with mu held.
func (p *Player) overlaid(n int) { p.overlay = max(p.overlay, n) }

// Overlaying reports whether a sound mixed in by Overlay is still queued. Something that keeps the queue
// short by draining it (a call that has fallen behind) drops its own audio instead while this is so, or
// the chime or the beep would go with it.
func (p *Player) Overlaying() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.overlay > 0
}

// mix sums add into the front of into, extending it if add outlasts it.
func mix(into, add []int16) []int16 {
	for i, s := range add {
		if i >= len(into) {
			return append(into, add[i:]...)
		}
		into[i] = clamp(int32(into[i]) + int32(s))
	}
	return into
}

// limit is a soft clipper for the boosted output: linear to kneeAt, then the remaining headroom is
// approached asymptotically, so a loud passage compresses rather than cracks. Below the knee it is
// exactly what clamp would have produced.
func limit(v float32) int16 {
	const (
		kneeAt   = 24576 // 0.75 of full scale
		headroom = full - kneeAt
	)
	a := v
	if a < 0 {
		a = -a
	}
	if a <= kneeAt {
		return int16(v)
	}
	over := a - kneeAt
	a = kneeAt + headroom*over/(over+headroom)
	if v < 0 {
		return int16(-a)
	}
	return int16(a)
}

func clamp(v int32) int16 {
	switch {
	case v > math.MaxInt16:
		return math.MaxInt16
	case v < math.MinInt16:
		return math.MinInt16
	}
	return int16(v)
}

// toneCapAt is the peak a tone or ring sounding now may have, as a share of full scale, so that it
// goes out no louder than the board's tone ceiling: a feedback tone's level (toneLevel) at the
// board's ceiling step (toneCeilingStep; #951, the Echo 2nd gen's supply browns out above it). That
// is toneLevel times the ceiling step's gain over the gain of the step the sound can go out at, the
// highest of the media, reply, call and ringing bell steps (step included): under the ceiling step it
// is above toneLevel, so a feedback tone is untouched there and only a louder sound is held, and from
// the ceiling step up every tone comes out at the ceiling. The output level therefore never falls as
// the volume rises. Only on the internal speaker (not a line-out or Bluetooth); 0 means uncapped.
func (p *Player) toneCapAt(step int) float64 {
	ceiling := toneCeilingStep()
	if ceiling <= 0 || p.sink.Load() != nil {
		return 0
	}
	if out := p.Output(); out != OutputSpeaker && out != OutputBoth {
		return 0
	}
	media := int(p.step.Load())
	queue, under := p.laneSteps(media)
	// The bell's step counts only while it rings: it is kept after a ring ends, and a chime long after
	// an alarm at step 30 must not stay held to it. Bell passes its own step in.
	bell := 0
	if p.ringing.Load() {
		bell = int(p.bellStep.Load())
	}
	at, top := p.frontGain(max(step, media, queue, under, bell)), p.frontGain(ceiling)
	if at <= 0 || top <= 0 {
		return 0 // silent at this step, or a curve with nothing at the ceiling step to hold to
	}
	return toneLevel * top / at
}

// frontGain is the linear gain a step plays at on the internal speaker now: the curve in front of the
// tuning while the tuning is on and has one (the unit's own VolumeCurves.xml on the Echo 2nd gen),
// the board's usual curve otherwise, as the write loop has it.
func (p *Player) frontGain(step int) float64 {
	step = max(0, min(step, VolumeSteps))
	if p.hasTuning() && p.on.Load() {
		if curve := p.inFront(); curve != nil {
			if curve[step] <= mute {
				return 0
			}
			return math.Pow(10, curve[step]/20)
		}
	}
	return float64(gainForStep(p.Output(), step))
}

// CapRing returns pcm held to the tone ceiling where the board has one (toneCapAt), scaled as a whole
// so the ring keeps its shape, or pcm itself when there is none or it is already under it. Rings go out by
// PlayVoice or Play, outside the tones' path, and are looked at again each cycle.
func (p *Player) CapRing(pcm []int16) []int16 {
	peak := p.toneCapAt(0)
	if peak <= 0 {
		return pcm
	}
	most := 0
	for _, v := range pcm {
		most = max(most, abs(int(v)))
	}
	limit := peak * math.MaxInt16
	if float64(most) <= limit {
		return pcm
	}
	k := limit / float64(most)
	out := make([]int16, len(pcm))
	for i, v := range pcm {
		out[i] = int16(float64(v) * k)
	}
	return out
}

// toneCapped renders a note at level, held to peakCap of full scale when peakCap is positive.
func toneCapped(n Note, level, peakCap float64) []int16 {
	if n.Clip != nil {
		return n.Clip.renderCapped(level, peakCap)
	}
	if peakCap > 0 && level > peakCap {
		level = peakCap
	}
	frames := Rate * n.Ms / 1000
	out := make([]int16, frames*Channels)

	for i := range frames {
		if n.Freq == 0 {
			continue
		}
		env := math.Min(1, math.Min(float64(i), float64(frames-i))/float64(Rate/200))
		s := int16(level * env * math.MaxInt16 * math.Sin(2*math.Pi*n.Freq*float64(i)/Rate))
		out[i*Channels] = s
		out[i*Channels+1] = s
	}
	return out
}

// SetVolume sets the playback level as a step on the vendor's curve for the current output.
func (p *Player) SetVolume(step int) {
	step = max(0, min(step, VolumeSteps))
	p.step.Store(int32(step))
	volumeChanged(step)
	if st := p.sink.Load(); st != nil {
		// A sink with its own volume is told the step first, so the gain here is worked out against it.
		if l := st.level.Load(); l != nil {
			l.follow(step)
		}
		p.volume.Store(math.Float32bits(st.gain(step)))
		return
	}
	p.volume.Store(math.Float32bits(gainForStep(p.Output(), step)))
}

// firstRatio is what turns a step's gain on the usual curve into its gain in front of the tuning.
func firstRatio(first *[VolumeSteps + 1]float64, out Output, step int) float32 {
	step = max(0, min(step, VolumeSteps))
	usual := gainForStep(out, step)
	if usual == 0 || first[step] <= mute {
		return 0
	}
	return float32(math.Pow(10, first[step]/20)) / usual
}

// ringBalance is how a ring and the media share the one gain after the tuning: the gain and step the
// output goes at, the louder of the two, and what each lane is scaled by in front of it. They are
// compared at the level they come out at, which with a curve in front of the tuning (first, nil when
// untuned) is the curve's.
func ringBalance(first *[VolumeSteps + 1]float64, out Output, gain float32, step int, bg float32, bs int) (mediaK, bellK, g float32, s int) {
	k, g, s := laneBalance(first, out, [nLanes]laneIn{laneMedia: {true, step, gain}, laneBell: {true, bs, bg}})
	return k[laneMedia], k[laneBell], g, s
}

// The lanes that go out at a level of their own: the media (a track's and a Source's audio), the queue
// (replies, announcements, a call's far end), the underlay and the bell.
const (
	laneMedia = iota
	laneQueue
	laneUnder
	laneBell
	nLanes
)

// laneIn is one lane: whether it counts toward the output's level, the step it plays at and that step's
// linear gain.
type laneIn struct {
	on   bool
	step int
	gain float32
}

// laneBalance shares the one gain after the tuning between the lanes: the output goes at the loudest
// lane that counts (the media on a tie), and each lane is scaled by how far below that it sits. A lane
// that does not count is scaled the same way but never raises the output; the bell, off, is scaled to 0.
// Compared at the level they come out at (see ringBalance).
func laneBalance(first *[VolumeSteps + 1]float64, out Output, in [nLanes]laneIn) (k [nLanes]float32, g float32, s int) {
	level := func(l laneIn) float32 {
		if first != nil {
			return l.gain * firstRatio(first, out, l.step)
		}
		return l.gain
	}
	best, top := laneMedia, level(in[laneMedia])
	for i := laneQueue; i < nLanes; i++ {
		if lv := level(in[i]); in[i].on && lv > top {
			best, top = i, lv
		}
	}
	g, s = in[best].gain, in[best].step
	if top <= 0 {
		k[laneMedia] = 1
		return k, g, s
	}
	for i := range in {
		switch {
		case i == best:
			k[i] = 1
		case i == laneBell && !in[i].on:
			k[i] = 0
		default:
			k[i] = min(level(in[i])/top, 1)
		}
	}
	return k, g, s
}

// sampleAt is s[i] as a float, 0 past the end.
func sampleAt(s []int16, i int) float32 {
	if i < len(s) {
		return float32(s[i])
	}
	return 0
}

// What the queue lane carries, for the volume it plays at (SetRole): the device's own sounds follow the
// media volume, a reply or an announcement the voice volume, a call the call volume.
const (
	RoleMedia = iota
	RoleVoice
	RoleCall
)

// SetRole says what the queue lane carries from here on. The driver sets it as a claim takes the
// speaker (roleOf).
func (p *Player) SetRole(role int) { p.role.Store(int32(role)) }

// SetLaneOffsets sets how far replies and announcements (voice) and a call's audio (call) sit from the
// media volume, in steps either way. Zero is the media volume itself, which is how a device plays that
// never set them.
func (p *Player) SetLaneOffsets(voice, call int) {
	p.voiceOff.Store(int32(max(-VolumeSteps, min(voice, VolumeSteps))))
	p.callOff.Store(int32(max(-VolumeSteps, min(call, VolumeSteps))))
}

// SetLaneCeiling is the most voice and call are raised above the media volume to, through quiet hours
// (the night volume), 0 for no limit. The media volume itself is above it only if somebody put it there,
// and then they follow it.
func (p *Player) SetLaneCeiling(step int) { p.ceiling.Store(int32(max(0, min(step, VolumeSteps)))) }

// LaneStep is the step a lane plays at for a media step and an offset: the media volume muted or at
// zero keeps everything silent, and the night ceiling holds a raise.
func LaneStep(media, off, ceiling int) int {
	if media <= 0 {
		return 0
	}
	step := max(0, min(media+off, VolumeSteps))
	if ceiling > 0 && step > media {
		step = min(step, max(media, ceiling))
	}
	return step
}

// laneSteps are the steps the queue lane and the underlay play at, for the media step now.
func (p *Player) laneSteps(media int) (queue, under int) {
	ceil := int(p.ceiling.Load())
	voice, call := LaneStep(media, int(p.voiceOff.Load()), ceil), LaneStep(media, int(p.callOff.Load()), ceil)
	switch int(p.role.Load()) {
	case RoleVoice:
		return hushedStep(voice, int(p.voiceHush.Load())), call
	case RoleCall:
		return call, call
	}
	return media, call
}

// voiceHushLeast is the lowest step a hush takes a reply to: down, still heard.
const voiceHushLeast = 2

// hushedStep is a reply's step turned down by hush steps, never under voiceHushLeast unless it was
// already lower, and never up.
func hushedStep(step, hush int) int {
	if hush <= 0 {
		return step
	}
	return max(min(step, voiceHushLeast), step-hush)
}

// HushVoice turns replies and announcements down by steps from the next block out, and 0 brings them
// back. It acts on the queue lane's level as the audio goes out, so what is already queued is quieter
// too, within the output's own buffer. The detector's near miss uses it (#901): a "stop" the device
// all but heard over its own reply is said again, and the reply gets out of the way for that.
func (p *Player) HushVoice(steps int) { p.voiceHush.Store(int32(max(0, min(steps, VolumeSteps)))) }

// VoiceSounding is whether a reply or an announcement is what the speaker is playing now.
func (p *Player) VoiceSounding() bool { return int(p.role.Load()) == RoleVoice && p.Sounding() }

// gainFor is the linear gain for a step on whatever the audio is going to now.
func (p *Player) gainFor(step int) float32 {
	step = max(0, min(step, VolumeSteps))
	if st := p.sink.Load(); st != nil {
		return st.gain(step)
	}
	return gainForStep(p.Output(), step)
}

// Bell mixes a ring's chime into the bell's own queue, to go out at step rather than at the media
// volume. Dropped with no device, as Play drops.
func (p *Player) Bell(step int, level float64, notes ...Note) {
	if !p.accepts() {
		return
	}
	var out []int16
	peakCap := p.toneCapAt(step)
	for _, n := range notes {
		out = append(out, toneCapped(n, level, peakCap)...)
	}
	p.bellStep.Store(int32(max(0, min(step, VolumeSteps))))
	p.mu.Lock()
	p.bell = mix(p.bell, out)
	p.mu.Unlock()
}

// DropBell drops the chime still queued without ending the ring: a hush (feature/ring) wants its gap
// now, where skipping the next round alone left the round playing sound on, three seconds of it for a
// recorded timer sound, over the word said into it (#852).
func (p *Player) DropBell() {
	p.mu.Lock()
	p.bell = nil
	p.mu.Unlock()
}

// Ringing holds the bell's level for as long as a ring lasts, and ending it drops any chime still
// queued, so a ring stopped mid-chime goes quiet at once.
func (p *Player) Ringing(on bool, step int) {
	p.bellStep.Store(int32(max(0, min(step, VolumeSteps))))
	p.ringing.Store(on)
	if !on {
		p.mu.Lock()
		p.bell = nil
		p.mu.Unlock()
	}
}

// Step is the current volume step.
func (p *Player) Step() int { return int(p.step.Load()) }

// Volume is the current linear gain.
func (p *Player) Volume() float32 { return math.Float32frombits(p.volume.Load()) }

// Close puts the mixer back as it starts (initializeMixer: on Amazon's kernel that mutes the codec and
// turns the amplifier off; on the mainline card it sets the volume to unity) and lets the device go.
// The Player stays usable:
// Start can take it again, which is how a restart works.
func (p *Player) Close() error {
	p.initializeMixer()
	// The jack's input is muted and its power taken off while there is a mixer to do it with.
	p.pathMu.Lock()
	p.lineInOver()
	p.pathMu.Unlock()

	p.devMu.Lock()
	pb, mixer, hold := p.pb, p.mixer, p.hold
	p.pb, p.mixer, p.hold = nil, nil, nil
	p.cardless = false
	p.devMu.Unlock()
	p.ring.Store(nil) // the next device says afresh

	if mixer != nil {
		_ = mixer.Close()
	}
	if pb == nil {
		if hold != nil {
			_ = hold.Close()
		}
		return nil
	}
	err := pb.Close()
	// After the playback device: the driver reads the AFE state at open, not at close, but there is
	// no reason to let go of it first.
	if hold != nil {
		_ = hold.Close()
	}
	return err
}

// Bed is the Player's queue for a track, apart from the one replies and announcements use, so the two
// sound together. It has the queue's own methods, and a track is written as if it had the speaker to
// itself: Queued counts only the track, and draining one leaves the other alone.
type Bed struct{ p *Player }

// Bed is the track's queue.
func (p *Player) Bed() *Bed { return &Bed{p: p} }

// Play queues interleaved stereo samples, dropped as Player.Play drops them with no device.
func (b *Bed) Play(samples []int16) {
	p := b.p
	if !p.accepts() {
		if n := p.deaf.Add(1); n == 1 || n%100 == 0 {
			slog.Warn("audio dropped, no playback device", "times", n)
		}
		return
	}
	p.mu.Lock()
	p.bed = append(p.bed, samples...)
	p.mu.Unlock()
}

// Take empties the track's queue and hands back what had not been played.
func (b *Bed) Take() []int16 {
	b.p.mu.Lock()
	defer b.p.mu.Unlock()
	bed := b.p.bed
	b.p.bed = nil
	return bed
}

// Adjust rewrites the track's queue in place.
func (b *Bed) Adjust(rewrite func([]int16)) {
	b.p.mu.Lock()
	defer b.p.mu.Unlock()
	rewrite(b.p.bed)
}

// Queued is how many frames of the track are waiting.
func (b *Bed) Queued() int {
	b.p.mu.Lock()
	defer b.p.mu.Unlock()
	return len(b.p.bed) / Channels
}

// Splices counts how many times the track's queue has run dry part way through a buffer: the end of
// every track, and a gap heard in the music whenever audio arrived later than it played out.
func (b *Bed) Splices() uint64 { return b.p.bedSplices.Load() }

// Drain discards the track's queue.
func (b *Bed) Drain() {
	b.p.mu.Lock()
	b.p.bed = nil
	b.p.mu.Unlock()
}

// Underlay queues interleaved stereo for the underlay lane (under), dropped as Player.Play drops audio
// with no device.
func (p *Player) Underlay(samples []int16) {
	if !p.accepts() {
		if n := p.deaf.Add(1); n == 1 || n%100 == 0 {
			slog.Warn("audio dropped, no playback device", "times", n)
		}
		return
	}
	p.mu.Lock()
	p.under = append(p.under, samples...)
	p.mu.Unlock()
}

// UnderQueued is how many frames of the underlay are waiting.
func (p *Player) UnderQueued() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.under) / Channels
}

// DrainUnder discards the underlay: the call has the speaker back, and plays its far end as itself.
func (p *Player) DrainUnder() {
	p.mu.Lock()
	p.under = nil
	p.mu.Unlock()
}

// initializeMixer keeps vendor amplifier controls off the mainline card.
func (p *Player) initializeMixer() {
	if p.mainline && layout.CronosMainline() {
		// The 6.18 cronos card's MAX98396 goes to its minimum (amp_cronos618.go); Run sets the
		// operating level, read back, before anything is fed.
		if _, mixer := p.device(); mixer != nil {
			if err := cronosAmpQuietNow(mixer); err != nil && !errors.Is(err, errAmpUnsupported) {
				slog.Error("speaker: putting the amplifier at its minimum failed", "err", err)
			}
		}
		return
	}
	if p.mainline {
		// TAS5805M index 110 is unity; the existing software volume curve controls loudness.
		p.apply([]kctl{{name: "Master Playback Volume", level: 110}})
		return
	}
	p.apply(initSequence)
	if boardAmpQuiet != nil {
		if mixer := heldAmpMixer(p); mixer != nil {
			if err := boardAmpQuiet(mixer); err != nil {
				slog.Error("speaker: putting the amplifier in safe mode failed", "err", err)
			}
		}
	}
}

// downmixRef builds the two-channel echo reference from a slot-per-driver period. In the room the
// drivers sum to what the microphones hear, so the reference the canceller needs is their sum (mono,
// duplicated to both channels), not the pre-split stereo the rest of the chain keeps. Each slot goes in
// with its sign from refSigns (nil: all +1), so drivers in opposite polarity do not cancel each other
// out of it. The average keeps it inside S16; the canceller adapts the reference gain.
func downmixRef(spread []byte, ch int, signs []int32, out []byte) []byte {
	frames := len(spread) / (ch * 2)
	for i := 0; i < frames; i++ {
		base := i * ch
		var sum int32
		for c := 0; c < ch; c++ {
			v := int32(int16(binary.LittleEndian.Uint16(spread[(base+c)*2:])))
			if c < len(signs) && signs[c] < 0 {
				v = -v
			}
			sum += v
		}
		v := uint16(int16(sum / int32(ch)))
		out = binary.LittleEndian.AppendUint16(out, v)
		out = binary.LittleEndian.AppendUint16(out, v)
	}
	return out
}

// spreadDrivers appends the card's period for a board with a slot per driver (slots) to out: each slot
// its driver, from the tuning where this period went through it (driven), and otherwise from stereo,
// the period as it would go to a two-channel card, through the crossover alone, so the tweeters never
// get the whole band. A slot without a driver is silent.
func (p *Player) spreadDrivers(stereo []byte, channels int, driven bool, out []byte) []byte {
	if !driven {
		if p.wasDriven {
			p.plain.Reset() // what its filters held is from before the tuning took over
		}
		l, r := p.plainIn[0], p.plainIn[1]
		for j := range period {
			l[j] = float32(int16(binary.LittleEndian.Uint16(stereo[j*4:]))) / full
			r[j] = float32(int16(binary.LittleEndian.Uint16(stereo[j*4+2:]))) / full
		}
		_ = p.plain.Process(p.plainIn, p.drivers)
	}
	p.wasDriven = driven
	for j := range period {
		for c := range channels {
			var v int16
			if c < len(p.slots) && p.slots[c] >= 0 {
				v = clamp16(p.drivers[p.slots[c]][j] * full)
			}
			out = binary.LittleEndian.AppendUint16(out, uint16(v))
		}
	}
	return out
}
