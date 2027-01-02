// Package sendspin plays a room's part of a synchronized stream.
//
// Wire format and clock filter come from sendspin-go's protocol and sync packages. Everything past the
// socket is echod's: the listener a server dials in to, the decoders, and the speaker.
package sendspin

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"sync/atomic"
	"time"

	ssync "github.com/Sendspin/sendspin-go/pkg/sync"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// holdMax bounds what is held ahead. The server keeps within the buffer capacity we advertised, so
// reaching this means a timestamp we cannot believe rather than a server sending too much.
const holdMax = 60 * speaker.Rate

// Drift correction. The anchor maps server time to output frames at the nominal rate, but the speaker's
// clock is not the server's: measured on device, one Dot ran about 200 ppm fast and pulled ahead of
// another by 12 ms a minute. So every render period the frame being heard is compared with the frame
// the server clock says should be, the error is smoothed, and one frame is dropped or repeated per
// period while the smoothed error is outside the band. A frame is 21 us; the spec's own suggestion,
// and inaudible at the handful per second a real drift needs.
//
// driftGain is the smoothing: at 47 periods a second, a time constant of about a second, enough to
// take the scheduling jitter out of when a period happens to be rendered. driftBand is 2 ms either
// side, which is what that jitter leaves: off carries several milliseconds of it, and a second of
// smoothing brings the residual down to the order of one. A band inside that residual corrects
// against the noise instead of the drift, and spends most of its corrections undoing the last ones.
//
// An error past snapBand is not drift but a misplaced anchor, most often a period's worth of phase
// between the write counter and the card at the moment the stream started, or an underrun that moved
// the counter on without playing anything. That is put right in one step of silence or one skip, which
// the spec allows on a start, and the fine correction takes it from there.
//
// tailFrames is the output latency in frames when there is no card to ask (a test's out has no
// Player): the write counter is that far ahead of what is heard, and the anchor was laid in terms of
// what is heard. A running room asks the card instead (tail).
const (
	driftGain  = 0.02
	driftBand  = speaker.Rate / 500
	snapBand   = speaker.Rate / 100
	tailFrames = int64(speaker.DefaultLatency * speaker.Rate / time.Second)

	// maxSnap is the largest correction that can be one, above which the anchor predates a change of
	// clock rather than having drifted.
	maxSnap = 2 * speaker.Rate
)

// out places this room's audio by output frame index. Arrival order cannot line two rooms up: a burst
// of jitter on one of them shifts it against the other for good, because nothing says where the audio
// was meant to go. The server's timestamps say, so they decide.
type out struct {
	p     *speaker.Player
	clock *Clock
	// fed says when clock last had a round, for a session that keeps it (Sendspin's); nil for one that
	// does not (Snapcast's, whose rounds are a second apart and keep Quality honest).
	fed *fed

	mu    sync.Mutex
	ready bool
	held  bool
	// gain is what frames are multiplied by now and target what a duck has asked for: gain moves toward
	// it over duckRamp, as media's stream does, since a jump of 15 dB either way is heard as a step (#509).
	gain, target float32
	// duckDB and lowerDB are what target is made of: a duck, and the level an alarm's music is held at
	// as it comes up (Lower), in dB under full.
	duckDB, lowerDB int
	// level is the stream's own volume on top of gain, for a protocol whose server sets a client's
	// volume without it being the device's (Snapcast); 1 for Sendspin, which moves the device's.
	level float32

	// pcm holds frames from base onward. played is where the card has got to, which is what decides
	// whether a chunk is late — base only says what we happen to be holding. Nothing here moves what is
	// queued: with seconds of it that is megabytes, under mu, which the audio thread waits for (#801, #1362).
	base   uint64
	played uint64
	pcm    queue

	// The frame that carries server time at. Fixed once per stream: recomputing it per chunk would
	// feed the sampling jitter of "what is playing now" straight back into where audio lands. Drift
	// correction nudges frame by whole frames instead, in step with the audio it moves.
	anchored bool
	frame    uint64
	at       int64

	// delay is the room's static playback delay in frames: audio is placed that much later than the
	// server's timestamp asks for, to match a slower player. It is on the placement only. frame and
	// the drift loop stay in terms of what the server clock says is heard now, which is the card's
	// position, so the delay never reads as an error to correct.
	delay int64

	// drift is the smoothed error between the frame being heard and the frame the server clock wants,
	// in frames, positive when the room is playing early. corrected counts frames repeated (positive)
	// or dropped (negative) to hold it.
	drift     float64
	corrected int64

	// joint takes the edge off each place the audio is cut: nil in a test of where audio lands. next is the
	// frame that follows the last one rendered, and again where audio goes on after silence put in front
	// of it (0 for none).
	joint *speaker.Joint
	next  uint64
	again uint64

	// nextReport is the frame the next correction line is due at, one a second. told is whether this
	// anchor has had its line at info.
	nextReport uint64
	told       bool

	// now stands in for the clock, so a test can hold the server's time still.
	now func() int64

	late    atomic.Int64
	dropped atomic.Int64
}

var (
	_ speaker.Producer = (*out)(nil)
	_ speaker.Lowerer  = (*out)(nil)
	_ speaker.Source   = (*out)(nil)
)

func newOut(p *speaker.Player) *out {
	o := &out{p: p, gain: 1, target: 1, level: 1}
	if p != nil {
		o.joint = new(speaker.Joint)
	}
	return o
}

// duckFrames is how many frames a full move between silence and full level takes: 60 ms, as media's
// stream ramps a duck.
const duckFrames = speaker.Rate * 60 / 1000

// use points the renderer at this session's clock, and fed at when its rounds went in (nil if the
// session does not keep that). One server at a time, so it changes only between sessions.
func (o *out) use(clock *Clock, fed *fed) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clock, o.fed = clock, fed
}

// staleAfter is how long after its newest round the clock stops being corrected against: three rounds
// missed. It stands until then on its offset and drift, which is what it does between rounds anyway.
const staleAfter = 3 * syncEvery

// fed is when a clock filter last had a round, as Unix nanoseconds, 0 before the first.
type fed struct{ at atomic.Int64 }

// fedBase is what a round's time is measured from: time.Now's monotonic reading, so a step of the
// wall clock (NTP setting it back) never makes an old round look new.
var fedBase = time.Now()

func (f *fed) mark(now time.Time) { f.at.Store(int64(now.Sub(fedBase)) + 1) } // +1: never 0

// ever is whether the filter has had a round at all.
func (f *fed) ever() bool { return f.at.Load() != 0 }

// age is how long before now the newest round went in, rounded to the second, or 0 before the first.
func (f *fed) age(now time.Time) time.Duration {
	at := f.at.Load()
	if at == 0 {
		return 0
	}
	return (now.Sub(fedBase) - time.Duration(at-1)).Round(time.Second)
}

// fresh is whether it has had one within staleAfter of now.
func (f *fed) fresh(now time.Time) bool {
	at := f.at.Load()
	if at == 0 {
		return false
	}
	d := now.Sub(fedBase) - time.Duration(at-1)
	return d >= 0 && d <= staleAfter
}

// synced is whether the clock can be corrected against: it has had a round, and not so long ago it
// has gone stale. Without a fed record (Snapcast), Quality says, its rounds being a second apart.
// Wants mu.
func (o *out) synced() bool {
	if o.fed != nil {
		return o.fed.fresh(time.Now())
	}
	return o.clock.Quality() != ssync.QualityLost
}

// open refuses anything the speaker cannot play, rather than playing it at the wrong speed.
func (o *out) open(sampleRate, channels, bitDepth int) error {
	if sampleRate != speaker.Rate || channels != speaker.Channels || bitDepth != speaker.Bits {
		return fmt.Errorf("sendspin: cannot play %d Hz/%dch/%d-bit, the speaker is %d/%d/%d",
			sampleRate, channels, bitDepth, speaker.Rate, speaker.Channels, speaker.Bits)
	}

	o.mu.Lock()
	o.ready = true
	held := o.held
	o.mu.Unlock()

	// Not while stood down: a new stream/start without an end, during a cast, would take the speaker's
	// one slot and leave the cast silent. Resume takes it back when the hold ends.
	if !held {
		o.p.Attach(o)
	}
	return nil
}

func (o *out) close() {
	// Only this output: another (Snapcast's, Sendspin's) may have taken the speaker since.
	o.p.Detach(o)

	o.mu.Lock()
	defer o.mu.Unlock()
	o.ready = false
	// Closing leaves the speaker's backgrounds, and a hold is not released to one that has left: kept,
	// the next stream would join already held, silent for as long as it played.
	o.held = false
	o.reset()
	o.pcm.free()
}

// write places a decoded chunk at the frame its timestamp asks for.
func (o *out) write(at int64, samples []int16) {
	// The memory for it is made before the lock that places it is taken: Render waits for that one.
	o.mu.Lock()
	wants := 0
	if o.ready {
		wants = o.pcm.wants(len(samples))
	}
	o.mu.Unlock()
	made := make([][]int16, wants)
	for i := range made {
		made[i] = make([]int16, blockLen)
	}

	o.mu.Lock()
	defer o.mu.Unlock()

	if !o.ready {
		o.dropped.Add(1)
		return
	}
	o.pcm.give(made)
	defer o.pcm.trim()

	frame := o.frameFor(at) + uint64(o.delay)
	if frame > o.played && frame-o.played > holdMax {
		o.dropped.Add(1)
		return
	}

	// A chunk that reaches us after its frames have played is late: whatever is left of it still
	// belongs where it was meant to go, and the rest is gone. Playing it anyway is what leaves a room
	// behind for good.
	span := uint64(len(samples) / speaker.Channels)
	if frame+span <= o.played {
		o.late.Add(1)
		return
	}
	if frame < o.played {
		samples = samples[(o.played-frame)*speaker.Channels:]
		frame = o.played
	}

	if o.pcm.len() == 0 {
		o.base = frame
	}
	if frame < o.base {
		o.pcm.silence(int(o.base-frame) * speaker.Channels)
		o.base = frame
	}
	o.pcm.write(int(frame-o.base)*speaker.Channels, samples)
}

// frameFor converts a server timestamp to an output frame. Wants mu.
func (o *out) frameFor(at int64) uint64 {
	if o.anchored {
		return uint64(int64(o.frame) + (at-o.at)*speaker.Rate/1e6)
	}

	// Frame Written() is going to the card next and is heard the card's latency later, so this is
	// where the server's intended moment falls. It has to be the real latency rather than a margin: a
	// Show next to an ESPHome speaker that measures its own (or anything else that follows the spec)
	// is only in step if both mean the same moment by "play at". HardwareTail here put every Show
	// early by the difference, 150 ms against at most a 64 ms ring. The frame and its latency come
	// from one reading of the card (position), so they always belong together.
	written, latency := o.position()
	ahead := o.clock.Until(at) - latency
	o.frame = written + uint64(max(0, ahead.Seconds()*speaker.Rate))
	o.at = at
	o.anchored = true
	o.told = false
	o.played = o.frame

	// Both conversions of the same timestamp: ahead_ms goes through local time, lead_ms stays in the
	// server's frame, and correct() holds the room to the second. They should agree.
	slog.Info("sendspin anchored", "frame", o.frame, "ahead_ms", ahead.Milliseconds(),
		"latency_ms", latency.Milliseconds(),
		"lead_ms", (at-o.clock.Server())/1000, "written", written,
		"quality", o.clock.Quality())
	return o.frame
}

// Render is the speaker asking what this room plays next.
func (o *out) Render(from uint64, buf []int16) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if from != o.next {
		o.cut()
	}
	n := o.render(from, buf)
	o.join(from, buf, n)
	o.next = from + uint64(len(buf)/speaker.Channels)
}

// cut says that what is rendered next does not follow on what was. Wants mu.
func (o *out) cut() {
	if o.joint != nil {
		o.joint.Cut()
	}
}

// moved keeps again on the audio it marks: what is queued now plays n frames later, or earlier for a
// negative n, from frame from on. Audio that is then at from is a cut there, and one before it marks
// nothing. Wants mu.
func (o *out) moved(from uint64, n int64) {
	if o.again == 0 {
		return
	}
	at := int64(o.again) + n
	if at > int64(from) {
		o.again = uint64(at)
		return
	}
	if at == int64(from) {
		o.cut()
	}
	o.again = 0
}

// join smooths a period's cuts: n samples of audio from frame from, and silence after them. Wants mu.
func (o *out) join(from uint64, buf []int16, n int) {
	if o.joint == nil {
		return
	}
	done := 0
	if o.again != 0 && o.again >= from && o.again-from < uint64(n/speaker.Channels) {
		done = int(o.again-from) * speaker.Channels
		o.joint.Run(buf[:done])
		o.joint.Cut()
	}
	if o.again < from+uint64(len(buf)/speaker.Channels) {
		o.again = 0
	}
	o.joint.Run(buf[done:n])
	if n < len(buf) { // no more audio in time, or none: what follows it is a cut too
		o.joint.Cut()
		o.joint.Run(buf[n:])
		o.joint.Cut()
	}
}

// render fills buf from frame from, and answers how many samples of it are audio. Wants mu.
func (o *out) render(from uint64, buf []int16) int {
	if from > o.played {
		o.played = from
	}

	// The card has passed these, and an underrun can ask for the same frames twice, so dropping has to
	// be idempotent rather than a consume.
	if from > o.base {
		o.pcm.drop(int(min(from-o.base, uint64(o.pcm.len()))) * speaker.Channels)
		o.base = from
	}

	if o.held || !o.ready || from < o.base {
		return 0
	}
	if o.again <= from {
		o.moved(from, 0) // reached: before a correction moves it
	}
	o.correct(from)
	n := min(len(buf), o.pcm.len())
	n -= n % speaker.Channels
	i := 0
	o.pcm.span(0, n, func(b []int16) { i += copy(buf[i:], b) })
	buf = buf[:n]
	if o.gain == o.target {
		if gain := o.gain * o.level; gain != 1 {
			for i, v := range buf {
				buf[i] = scale(v, gain)
			}
		}
		return n
	}
	// A duck or its release under way: a step toward the target each frame, both channels alike.
	const step = 1.0 / duckFrames
	for f := 0; f < n; f += speaker.Channels {
		if o.gain < o.target {
			o.gain = min(o.gain+step, o.target)
		} else {
			o.gain = max(o.gain-step, o.target)
		}
		gain := o.gain * o.level
		for c := range speaker.Channels {
			buf[f+c] = scale(buf[f+c], gain)
		}
	}
	return n
}

// correct holds the room to the server clock. Wants mu, and pcm's head at from.
func (o *out) correct(from uint64) {
	if !o.anchored || o.pcm.len() < 2*speaker.Channels {
		return
	}
	now := o.now
	if now == nil {
		if o.clock == nil {
			return
		}
		// Without a sync the clock reads the server's timestamps as local ones, decades out, and every
		// period would re-anchor against an answer it does not have. Hold what is queued: the anchor is
		// wrong until a sync lands, and the first correction after one puts it right in a single step.
		// Not Quality for Sendspin: it reads lost 5 s after every round, with rounds 10 s apart,
		// so the room went uncorrected half the time, and all the time over a slow link (#943).
		if !o.synced() {
			return
		}
		now = o.clock.Server
	}

	// The frame the server clock says should be heard now, against the one that is: the frame being
	// rendered less the ring it has yet to travel, which the card reported just before this render.
	want := int64(o.frame) + (now()-o.at)*speaker.Rate/1e6
	tail := o.tail()

	// The loop has the hardware tail in it: frames already handed to the card still play at the old
	// alignment, so a correction at full gain overshoots and the next one swings back. driftGain is
	// what damps that, and a snap is bounded by it for the same reason.
	off := float64(int64(from) - tail - want)
	o.drift += (off - o.drift) * driftGain

	// What the correction is actually looking at, once a second: off should sit near zero and stay
	// there. Where it does not, these say whether the room, the anchor or the server clock is moving.
	// At info once for each anchor and while off is past snapBand; the rest, most of a playing
	// device's log, at debug.
	if from >= o.nextReport {
		o.nextReport = from + speaker.Rate
		level := slog.LevelDebug
		if !o.told || off > snapBand || off < -snapBand {
			level = slog.LevelInfo
		}
		o.told = true
		slog.Log(context.Background(), level, "sendspin correction", "off_ms", int64(off)*1000/speaker.Rate,
			"drift_ms", int64(o.drift)*1000/speaker.Rate, "from", from, "want", want,
			"anchor_frame", o.frame, "corrected", o.corrected, "tail_ms", tail*1000/speaker.Rate,
			"queued_ms", o.pcm.len()/speaker.Channels*1000/speaker.Rate)
	}

	// Re-anchor rather than snap: the next chunk lays one against the clock the server is using now.
	if off > maxSnap || off < -maxSnap {
		slog.Warn("sendspin re-anchoring", "off_s", int64(off)/speaker.Rate)
		o.anchored = false
		o.drift = 0
		return
	}

	switch {
	case o.drift > snapBand:
		n := int(o.drift)
		o.pcm.silence(n * speaker.Channels)
		o.cut()
		o.moved(from, int64(n))
		if o.again == 0 {
			o.again = from + uint64(n)
		}
		o.frame += uint64(n)
		o.corrected += int64(n)
		o.drift = 0
		slog.Info("sendspin snapped later", "ms", n*1000/speaker.Rate)
	case o.drift < -snapBand:
		n := min(int(-o.drift), o.pcm.len()/speaker.Channels-1)
		o.pcm.drop(n * speaker.Channels)
		o.cut()
		o.moved(from, -int64(n))
		o.frame -= uint64(n)
		o.corrected -= int64(n)
		o.drift = 0
		slog.Info("sendspin snapped earlier", "ms", n*1000/speaker.Rate)
	case o.drift > driftBand:
		// Early: say the first frame twice, and move the anchor with it so what arrives next lands in
		// step with what is already queued.
		o.pcm.repeat()
		o.moved(from, 1)
		o.frame++
		o.drift--
		o.corrected++
	case o.drift < -driftBand:
		// Late: skip the first frame.
		o.pcm.drop(speaker.Channels)
		o.moved(from, -1)
		o.frame--
		o.drift++
		o.corrected--
	}
}

// setDelay holds the room back by ms against the server's schedule, now: what is queued moves with it.
// A longer delay puts silence in front of what is queued, a shorter one takes the front off it, which
// is a skip forward of the difference, and what arrives next is placed at the new delay either way.
func (o *out) setDelay(ms int) {
	n := int64(config.SendspinDelay(ms)) * speaker.Rate / 1000

	o.mu.Lock()
	defer o.mu.Unlock()
	d := n - o.delay
	o.delay = n
	if d == 0 || o.pcm.len() == 0 {
		return
	}
	o.cut()
	if d > 0 {
		o.moved(o.base, d)
		if o.again == 0 {
			o.again = o.base + uint64(d)
		}
		o.pcm.silence(int(d) * speaker.Channels)
		return
	}
	o.moved(o.base, d)
	o.pcm.drop(int(-d) * speaker.Channels)
}

// position is the next frame to go to the card and how long until it is heard: the card's word for
// both, or the full ring when there is no card to ask.
func (o *out) position() (uint64, time.Duration) {
	if o.p == nil {
		return 0, time.Duration(tailFrames) * time.Second / speaker.Rate
	}
	return o.p.Position()
}

// tail is latency in frames.
func (o *out) tail() int64 {
	if o.p == nil {
		return tailFrames
	}
	return int64(o.p.Latency() * speaker.Rate / time.Second)
}

// drifting reports the smoothed error in frames and the frames corrected so far, for the log.
func (o *out) drifting() (drift float64, corrected int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.drift, o.corrected
}

// flush drops what has not been heard yet, and the anchor with it: what comes next is a new timeline.
func (o *out) flush() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.reset()
}

// reset wants mu.
func (o *out) reset() {
	o.pcm.clear()
	o.cut()
	o.again = 0
	o.base = 0
	o.anchored = false
	o.drift = 0
}

func (o *out) misses() (late, dropped int64) { return o.late.Load(), o.dropped.Load() }

func (o *out) queuedMs() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.pcm.len() / speaker.Channels * 1000 / speaker.Rate
}

// setVolume and setMuted go through the device's own player rather than the speaker underneath it: it
// owns the level, shows it in Home Assistant and remembers it across a restart. In quiet hours a raise
// stops at the night volume, as Spotify's does, and the level reported back moves the slider to it.
func (o *out) setVolume(volume int) {
	p := media.Get()
	p.Set(p.CapRaise(percentToStep(volume)))
}

// percentToStep and stepToPercent turn the wire's 0-100 into the device's steps and back, both rounded: a
// server that puts back the level it was told (Music Assistant after an announcement) then lands on the
// same step. Truncating both ways sent step 5 as 16 and took 16 back as step 4 (#1121).
func percentToStep(volume int) int {
	v := max(0, min(volume, 100))
	return (v*speaker.VolumeSteps + 50) / 100
}

func stepToPercent(step int) int {
	s := max(0, min(step, speaker.VolumeSteps))
	return (s*100 + speaker.VolumeSteps/2) / speaker.VolumeSteps
}

func (o *out) setMuted(muted bool) { media.Get().Mute(muted) }

// Suspend and Resume do not keep a place: the rest of the house carried on, so this rejoins where they
// are now, which is what the frame index already says.
func (o *out) Suspend() {
	o.mu.Lock()
	o.held = true
	o.mu.Unlock()
	slog.Info("sendspin suspend", "queued_ms", o.queuedMs())
}

func (o *out) Resume() {
	o.mu.Lock()
	o.held = false
	ready := o.ready
	o.mu.Unlock()
	// A cast (or anything else that attached while this was stood down) took the speaker's one source
	// slot and cleared it when it ended: take it back, or the music carries on in silence.
	if ready {
		o.p.Attach(o)
	}
	slog.Info("sendspin resume", "queued_ms", o.queuedMs())
}

// Duck always quietens, never pauses, whatever config.Media.OnTurn says: a hole in one room of a
// whole-house stream is worse, and the canceller keeps a live reference.
func (o *out) Duck(db int) {
	o.mu.Lock()
	o.duckDB = min(db, 0)
	o.target = dbGain(o.duckDB + o.lowerDB)
	o.mu.Unlock()
}

// Lower implements speaker.Lowerer: the room is held db under full, apart from any duck (#651).
func (o *out) Lower(db int) {
	o.mu.Lock()
	o.lowerDB = min(db, 0)
	o.target = dbGain(o.duckDB + o.lowerDB)
	o.mu.Unlock()
}

// dbGain is db under full as a gain, 1 for none.
func dbGain(db int) float32 {
	if db >= 0 {
		return 1
	}
	return float32(math.Pow(10, float64(db)/20))
}

// Requeue has nothing to do: the level is applied as frames are rendered, so none are waiting at the
// one they were decoded at.
func (o *out) Requeue() {}

func scale(s int16, gain float32) int16 {
	if gain == 1 {
		return s
	}
	return int16(max(math.MinInt16, min(float64(s)*float64(gain), math.MaxInt16)))
}
