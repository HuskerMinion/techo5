package sendspin

import (
	"bytes"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	ssync "github.com/Sendspin/sendspin-go/pkg/sync"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// anchored fixes the frame/time origin directly, so the tests are about placement rather than about
// what the clock filter happened to converge to.
func anchored(t *testing.T) *out {
	t.Helper()

	o := newOut(nil)
	o.ready = true
	o.anchored = true
	o.frame = 1000
	o.at = 0
	o.played = 1000
	return o
}

func frames(n int) []int16 { return make([]int16, n*speaker.Channels) }

func tone(n int, v int16) []int16 {
	s := frames(n)
	for i := range s {
		s[i] = v
	}
	return s
}

// microsFor is the server timestamp that lands audio n frames after the anchor.
func microsFor(n int64) int64 { return n * 1e6 / speaker.Rate }

func rendered(o *out, from uint64, n int) []int16 {
	buf := frames(n)
	o.Render(from, buf)
	return buf
}

// The whole point: the same timestamp lands on the same frame no matter when it arrived.
func TestAChunkLandsOnTheFrameItsTimestampAsksFor(t *testing.T) {
	o := anchored(t)
	o.write(microsFor(480), tone(10, 500))

	if got := rendered(o, 1000, 10)[0]; got != 0 {
		t.Errorf("at the anchor = %d, want silence, the audio is 480 frames later", got)
	}
	if got := rendered(o, 1480, 10)[0]; got != 500 {
		t.Errorf("at the placed frame = %d, want 500", got)
	}
}

// Arriving out of order must not matter, which is what makes a jitter burst recoverable.
func TestOrderOfArrivalDoesNotMoveAudio(t *testing.T) {
	o := anchored(t)
	o.write(microsFor(480), tone(10, 700))
	o.write(microsFor(0), tone(10, 300))

	if got := rendered(o, 1000, 10)[0]; got != 300 {
		t.Errorf("first chunk = %d, want 300", got)
	}
	if got := rendered(o, 1480, 10)[0]; got != 700 {
		t.Errorf("second chunk = %d, want 700", got)
	}
}

// A gap between chunks is silence at the frames nobody filled, not audio pulled earlier.
func TestAGapPlaysAsSilenceRatherThanShiftingWhatFollows(t *testing.T) {
	o := anchored(t)
	o.write(microsFor(0), tone(10, 400))
	o.write(microsFor(2000), tone(10, 900))

	if got := rendered(o, 1010, 10)[0]; got != 0 {
		t.Errorf("in the gap = %d, want silence", got)
	}
	if got := rendered(o, 3000, 10)[0]; got != 900 {
		t.Errorf("after the gap = %d, want 900", got)
	}
}

// Audio whose frame has already gone is dropped, not played late. Playing it is what leaves a room
// permanently behind the others.
func TestAudioThatArrivesAfterItsFrameIsDropped(t *testing.T) {
	o := anchored(t)
	rendered(o, 5000, 10)

	o.write(microsFor(0), tone(10, 600))

	if o.late.Load() != 1 {
		t.Errorf("late = %d, want 1", o.late.Load())
	}
	if got := rendered(o, 5010, 10)[0]; got != 0 {
		t.Errorf("played = %d, want silence", got)
	}
}

// Only the part of a chunk that is still due gets played.
func TestAPartlyLateChunkKeepsTheFramesStillToCome(t *testing.T) {
	o := anchored(t)
	rendered(o, 1005, 1)

	o.write(microsFor(0), tone(10, 800))

	if got := rendered(o, 1005, 5)[0]; got != 800 {
		t.Errorf("remainder = %d, want 800", got)
	}
}

// An underrun re-asks for the same frames, so dropping what has passed cannot be a consume.
func TestRenderingTheSameFrameTwiceGivesTheSameAudio(t *testing.T) {
	o := anchored(t)
	o.write(microsFor(0), tone(10, 250))

	first := rendered(o, 1000, 10)[0]
	second := rendered(o, 1000, 10)[0]

	if first != 250 || second != 250 {
		t.Errorf("got %d then %d, want 250 both times", first, second)
	}
}

// A timestamp we cannot believe must not turn into an allocation.
func TestAbsurdlyDistantAudioIsRefused(t *testing.T) {
	o := anchored(t)
	o.write(microsFor(holdMax+speaker.Rate), tone(10, 100))

	if o.dropped.Load() != 1 {
		t.Errorf("dropped = %d, want 1", o.dropped.Load())
	}
	if o.pcm.len() != 0 {
		t.Errorf("held %d samples, want none", o.pcm.len())
	}
}

func TestDuckingAppliesAsFramesAreRendered(t *testing.T) {
	o := anchored(t)
	o.write(microsFor(0), tone(10, 1000))
	o.gain, o.target = 0.5, 0.5

	if got := rendered(o, 1000, 10)[0]; got != 500 {
		t.Errorf("ducked = %d, want 500", got)
	}
}

// A duck, and coming back up from one, move over duckFrames rather than in one step (#509): the first
// frame after either is barely changed, every frame is a little nearer the target than the one before,
// and the level arrives there and stays.
func TestADuckAndItsReleaseRamp(t *testing.T) {
	o := anchored(t)
	const n = 3 * duckFrames
	o.write(microsFor(0), tone(n, 10000))
	want := scale(10000, float32(math.Pow(10, -15.0/20)))

	check := func(name string, from uint64, down bool, end int16) {
		t.Helper()
		buf := rendered(o, from, duckFrames+100)
		first, prev := buf[0], buf[0]
		start := want // where the level was before this move
		if down {
			start = 10000
		}
		if d := int(first) - int(start); d > 10 || d < -10 {
			t.Errorf("%s: the first frame is %d, a step rather than the start of a ramp", name, first)
		}
		for f := speaker.Channels; f < len(buf); f += speaker.Channels {
			if buf[f] != buf[f+1] {
				t.Fatalf("%s: frame %d's channels differ: %d, %d", name, f/2, buf[f], buf[f+1])
			}
			if (down && buf[f] > prev) || (!down && buf[f] < prev) {
				t.Fatalf("%s: frame %d went the wrong way: %d after %d", name, f/2, buf[f], prev)
			}
			prev = buf[f]
		}
		if last := buf[len(buf)-1]; last < end-1 || last > end+1 {
			t.Errorf("%s: ended at %d, want %d", name, last, end)
		}
	}
	o.Duck(-15)
	check("duck", 1000, true, want)
	o.Duck(0)
	check("release", 1000+duckFrames+100, false, 10000)
}

func TestSuspendedPlaysNothing(t *testing.T) {
	o := anchored(t)
	o.write(microsFor(0), tone(10, 1000))
	o.held = true

	if got := rendered(o, 1000, 10)[0]; got != 0 {
		t.Errorf("suspended = %d, want silence", got)
	}
}

// A flush ends the timeline: what comes next anchors again rather than against the old stream.
func TestFlushDropsTheAnchor(t *testing.T) {
	o := anchored(t)
	o.write(microsFor(0), tone(10, 100))
	o.flush()

	if o.anchored {
		t.Error("still anchored after a flush")
	}
	if o.pcm.len() != 0 {
		t.Errorf("held %d samples, want none", o.pcm.len())
	}
}

// ramp is audio whose frames can be told apart, so a repeated or skipped one shows.
func ramp(n int) []int16 {
	s := frames(n)
	for i := range s {
		s[i] = int16(i / speaker.Channels)
	}
	return s
}

// heard is the write position at which the anchor frame is the one being heard: the tail further on.
const heard = 1000 + uint64(tailFrames)

// listening anchors a room and queues a ramp from the anchor to well past the write position, as a
// running stream has, then puts the card where the anchor frame is being heard, so that only the
// server clock decides what the correction sees.
func listening(t *testing.T) *out {
	t.Helper()
	o := anchored(t)
	o.write(microsFor(0), ramp(int(tailFrames)+4800))
	o.played = heard
	return o
}

// A room whose speaker runs fast finds itself rendering frames the server clock has not reached yet.
// The renderer should repeat frames until the two agree, moving the anchor with them.
func TestDriftCorrectionRepeatsFramesWhenEarly(t *testing.T) {
	o := listening(t)

	// The server clock says a frame well outside the deadband is due where the card is hearing 1000.
	// Sized against the band rather than fixed, so that the band can be retuned without rewriting what
	// this is asking: correct until the two are inside it, and no further.
	early := int64(4 * driftBand)
	o.now = func() int64 { return microsFor(-early) }
	for range 8 * driftBand {
		o.Render(heard, frames(1))
	}

	if o.corrected < early-2*driftBand || o.corrected > early {
		t.Fatalf("corrected %d frames, want most of %d", o.corrected, early)
	}
	if int64(o.frame) != 1000+o.corrected {
		t.Fatalf("anchor frame %d did not move with the %d frames repeated", o.frame, o.corrected)
	}
	if got := o.pcm.len() / speaker.Channels; got != 4800+int(o.corrected) {
		t.Fatalf("queue holds %d frames, want %d", got, 4800+int(o.corrected))
	}
	// Everything repeated is the frame at the head; the original run follows intact.
	at := heard // a variable: a ring as long as the Iris's is past what a constant int16 may hold
	first := int16(at - 1000)
	for i := range int(o.corrected) + 1 {
		if *o.pcm.at(i * speaker.Channels) != first {
			t.Fatalf("frame %d is %d, want a repeat of frame %d", i, *o.pcm.at(i * speaker.Channels), first)
		}
	}
	if *o.pcm.at((int(o.corrected) + 1) * speaker.Channels) != first+1 {
		t.Fatal("the original next frame did not follow the repeats")
	}
}

func TestDriftCorrectionSkipsFramesWhenLate(t *testing.T) {
	o := listening(t)

	late := int64(4 * driftBand)
	o.now = func() int64 { return microsFor(late) }
	for range 8 * driftBand {
		o.Render(heard, frames(1))
	}

	if o.corrected > -(late-2*driftBand) || o.corrected < -late {
		t.Fatalf("corrected %d frames, want most of %d", o.corrected, -late)
	}
	if int64(o.frame) != 1000+o.corrected {
		t.Fatalf("anchor frame %d did not move with the %d frames skipped", o.frame, -o.corrected)
	}
	at := heard
	if want := int16(at-1000) + int16(-o.corrected); *o.pcm.at(0) != want {
		t.Fatalf("queue head is frame %d, want %d", *o.pcm.at(0), want)
	}
}

// A large error at the start of a stream is a misplaced anchor, and is put right in one step of
// silence rather than a frame at a time.
func TestDriftCorrectionSnapsLargeErrors(t *testing.T) {
	o := listening(t)
	o.now = func() int64 { return microsFor(-2400) }
	for range 800 {
		o.Render(heard, frames(1))
	}
	// The snap takes out the bulk of it and the fine correction walks the rest in, stopping once it is
	// inside the band, so what is left over is the band's width rather than nothing.
	if o.corrected < 2400-2*driftBand || o.corrected > 2400+driftBand {
		t.Fatalf("corrected %d frames, want about 2400", o.corrected)
	}
	if *o.pcm.at(0) != 0 || *o.pcm.at(100 * speaker.Channels) != 0 {
		t.Fatal("the snap did not insert silence at the head")
	}
	if int64(o.frame) != 1000+o.corrected {
		t.Fatalf("anchor frame %d did not move with the %d frames inserted", o.frame, o.corrected)
	}
}

// Inside the band nothing moves: correcting jitter would be worse than the jitter.
func TestDriftCorrectionLeavesSmallErrorsAlone(t *testing.T) {
	o := listening(t)
	o.now = func() int64 { return microsFor(-10) }
	for range 400 {
		o.Render(heard, frames(1))
	}
	if o.corrected != 0 || o.frame != 1000 {
		t.Fatalf("corrected %d, frame %d", o.corrected, o.frame)
	}
}

// The correction line comes once a second for as long as something plays: at info it is for the first
// one after an anchor and for a room that is off, and a room in step keeps it at debug.
func TestTheCorrectionLineIsAtInfoOnlyWhenItSaysSomething(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	o := listening(t)
	line := func(off int64) string {
		t.Helper()
		buf.Reset()
		o.nextReport = 0
		o.now = func() int64 { return microsFor(off) }
		o.Render(heard, frames(1))
		for _, l := range strings.Split(buf.String(), "\n") {
			if strings.Contains(l, `"sendspin correction"`) {
				return l
			}
		}
		t.Fatalf("no correction line in %q", buf.String())
		return ""
	}

	for _, c := range []struct {
		what, level string
		off         int64
	}{
		{"the first after an anchor", "INFO", 0},
		{"in step", "DEBUG", 0},
		{"off, inside snapBand", "DEBUG", snapBand / 2},
		{"late past snapBand", "INFO", 2 * snapBand},
		{"early past snapBand", "INFO", -2 * snapBand},
		{"in step again", "DEBUG", 0},
	} {
		if l := line(c.off); !strings.Contains(l, "level="+c.level) {
			t.Errorf("%s: want %s, got %s", c.what, c.level, l)
		}
	}

	// A new anchor has its first line at info again.
	o.anchored = false
	o.p, o.clock = speaker.New(), NewClock()
	o.frameFor(0)
	if o.told {
		t.Error("a new anchor kept the old one's told")
	}
}

// A stream that ends while a reply holds the speaker gives the speaker back held. The reply's end goes
// to the backgrounds there are, and this one has left, so it has to forget the hold itself: the next
// stream joined held and stayed silent for as long as it played.
func TestAStreamThatEndsHeldForgetsTheHold(t *testing.T) {
	o := newOut(speaker.New())
	o.Suspend()
	o.close()
	o.mu.Lock()
	held := o.held
	o.mu.Unlock()
	if held {
		t.Fatal("a closed stream kept the hold on it")
	}
}

// A delay places the same timestamp later by exactly that many frames, which is how a room is held
// back to match a slower player.
func TestADelayPlacesAudioLater(t *testing.T) {
	o := anchored(t)
	o.setDelay(10) // 480 frames
	o.write(microsFor(0), tone(10, 500))

	if got := rendered(o, 1000, 10)[0]; got != 0 {
		t.Errorf("at the undelayed frame = %d, want silence", got)
	}
	if got := rendered(o, 1480, 10)[0]; got != 500 {
		t.Errorf("at the delayed frame = %d, want 500", got)
	}
}

// Changing the delay in a stream that is playing moves what is already queued, and what arrives next
// lands against it with no seam.
func TestChangingTheDelayMovesWhatIsQueued(t *testing.T) {
	o := anchored(t)
	o.write(microsFor(0), tone(10, 500))
	o.setDelay(10)
	o.write(microsFor(10), tone(10, 600))

	if got := rendered(o, 1480, 10)[0]; got != 500 {
		t.Errorf("queued audio at the delayed frame = %d, want 500", got)
	}
	if got := rendered(o, 1490, 10)[0]; got != 600 {
		t.Errorf("the next chunk = %d, want 600, right after it", got)
	}

	// Rendering consumed what was queued, so take the delay off in a fresh stream.
	o = anchored(t)
	o.write(microsFor(0), tone(10, 500))
	o.setDelay(10)
	o.setDelay(0)
	if got := rendered(o, 1000, 10)[0]; got != 500 {
		t.Errorf("after the delay is taken off, queued audio at its own frame = %d, want 500", got)
	}
}

func TestADelayIsHeldToTheSettingsRange(t *testing.T) {
	o := anchored(t)
	o.setDelay(-5)
	if o.delay != 0 {
		t.Errorf("a negative delay = %d frames, want 0", o.delay)
	}
	o.setDelay(1 << 20)
	if want := int64(speaker.Rate); o.delay != want {
		t.Errorf("a huge delay = %d frames, want %d (one second)", o.delay, want)
	}
}

type otherSource struct{}

func (otherSource) Render(uint64, []int16) {}

// A cast attached while this output was stood down and cleared the speaker's one source slot when it
// ended: resuming takes it back, so the music does not carry on in silence.
func TestResumeTakesTheSourceSlotBack(t *testing.T) {
	p := speaker.New()
	o := newOut(p)
	o.ready = true
	p.Attach(otherSource{})
	o.Suspend()
	p.Attach(nil)
	o.Resume()
	if p.Source() != speaker.Source(o) {
		t.Fatal("the output was not attached after resuming")
	}
	o.ready = false
	p.Attach(nil)
	o.Resume()
	if p.Source() != nil {
		t.Fatal("an output that is not open took the slot")
	}
}

// A new stream/start with no end, during a cast, opens the output again while it is stood down: it must
// not take the speaker's one slot, which leaves the cast silent. Resume takes it back later.
func TestOpenWhileStoodDownLeavesTheSlotAlone(t *testing.T) {
	p := speaker.New()
	o := newOut(p)
	if err := o.open(speaker.Rate, speaker.Channels, speaker.Bits); err != nil {
		t.Fatal(err)
	}
	cast := otherSource{}
	p.Attach(cast) // the cast took the slot when it started
	o.Suspend()
	if err := o.open(speaker.Rate, speaker.Channels, speaker.Bits); err != nil {
		t.Fatal(err)
	}
	if p.Source() != speaker.Source(cast) {
		t.Fatal("a stream restarting during a cast took the slot from it")
	}
	o.Resume()
	if p.Source() != speaker.Source(o) {
		t.Fatal("the output did not take the slot back when it resumed")
	}
}

// The room is corrected against a Sendspin clock from its first round until three rounds are missed,
// whatever Quality says: it reads lost 5 s after every round, with rounds 10 s apart, and for good
// over a slow link (#943). A clock with no fed record (Snapcast's) still goes by Quality.
func TestCorrectionFollowsTheFedRounds(t *testing.T) {
	clock := NewClock()
	var f fed
	o := newOut(nil)
	o.use(clock, &f)

	if o.synced() {
		t.Error("corrected against a clock that has had no round")
	}
	f.mark(time.Now().Add(-syncEvery + time.Second)) // between two rounds: Quality reads lost
	if clock.Quality() != ssync.QualityLost {
		t.Fatal("an unfed clock should read lost, or this test proves nothing")
	}
	if !o.synced() {
		t.Error("not corrected between two rounds")
	}
	f.mark(time.Now().Add(-staleAfter - time.Second))
	if o.synced() {
		t.Error("corrected against a clock three rounds stale")
	}

	o.use(clock, nil)
	if o.synced() {
		t.Error("without a fed record, a clock reading lost was corrected against")
	}
}
