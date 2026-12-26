package voice

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/recording"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/endpoint"
)

// Longer listening (listen1, #1182): the answer an add-on gave the assistant may ask the device to listen
// on once it has been said, so that somebody cooking says "next" with no wake word. It is a follow-up
// turn with a longer window, on direct and realtime voice, and the device's own rules hold it:
//
//   - No longer than the add-on's owner allows, and never past longerTotal since the last thing said (the
//     wake word, or a request heard): then the wake word is needed again. Realtime voice's session has
//     an end of its own, realtimeTurn from the wake word, and it stops before that.
//   - Not in quiet hours, with Do not disturb on, in a call, while something rings, or muted, and it ends
//     when one of those begins.
//   - What the microphones hear is kept here, a few seconds of it, until somebody speaks: a quiet kitchen
//     sends nothing to the voice service. What was not speech after all goes on being listened after:
//     no words, or on direct voice words made up for a thud (madeUp).
//   - While the device itself makes a sound, an announcement above all, nobody is taken to have begun to
//     speak: it would hear its own words as a request. The listening goes on after it.
//   - "Stop" or "that's all" ends it at once, and the wake word takes it over: it opens a turn of its own.
//
// The screen says whose it is and how long is left (State.Longer, State.Until).

const (
	// longerTotal is the longest it may go on from the last thing said, whatever asks for more: somebody
	// cooking says "next" for as long as the recipe lasts, and nobody saying anything ends it.
	longerTotal = 5 * time.Minute
	// longerLeast is the shortest window worth opening.
	longerLeast = 3 * time.Second
	// longerAnswer is what realtime voice's session keeps back of its time for the answer.
	longerAnswer = 30 * time.Second
)

// Longer is an add-on's answer asking the device to listen on for a time once it has been said.
type Longer struct {
	Addon string // its name, for the sign on the screen
	For   time.Duration
}

type longerKey struct{}

// withLonger is a turn's ctx for its tools, ask being told of an answer that wants longer listening.
func withLonger(ctx context.Context, ask func(Longer)) context.Context {
	return context.WithValue(ctx, longerKey{}, ask)
}

// AskLonger is a tool, run with the ctx its turn gave it, asking for longer listening after the answer.
func AskLonger(ctx context.Context, l Longer) {
	if ask, ok := ctx.Value(longerKey{}).(func(Longer)); ok {
		ask(l)
	}
}

// longTurn is a follow-up turn that is longer listening.
type longTurn struct {
	addon string
	until time.Time
	spoke bool // somebody has begun to speak, so the window no longer ends it
	again bool // opened again after something that was not speech: no second sound for it
}

// longerBarred is why the device may not listen longer now, empty when it may; a variable for the tests.
var longerBarred = func() string {
	switch {
	case config.Quiet():
		return "quiet hours"
	case config.Get().Home.DoNotDisturb:
		return "do not disturb"
	case phone.Get().Busy():
		return "a call"
	case ring.IsSounding():
		return "a ring"
	}
	if muted, err := mute.Get().Muted(); err == nil && muted {
		return "muted"
	}
	if taken := screenTaken.Load(); taken != nil && (*taken)() {
		return "an add-on draws the whole screen"
	}
	return ""
}

// screenTaken is whether an add-on draws the whole screen itself (panel.take), where the sign has no
// place. The add-on host installs it (SetScreenTaken); nil on a device without a screen.
var screenTaken atomic.Pointer[func() bool]

// SetScreenTaken installs whether an add-on draws the whole screen itself.
func SetScreenTaken(fn func() bool) { screenTaken.Store(&fn) }

// longerNext is the longer listening the open turn's answer asked for, or nil: for none asked, one not
// allowed now, a goodbye heard, or too little time left since the wake word.
func (c *conversation) longerNext() *longTurn {
	l := c.askedLonger
	if l == nil || c.closingExact || (c.pending != nil && !c.pending.followUp) {
		return nil
	}
	now := c.now()
	left := longerTotal - now.Sub(c.saidAt)
	switch be := c.be.(type) {
	case *direct:
	case *rtBackend:
		left = min(left, be.remaining()-longerAnswer)
	default:
		return nil
	}
	if why := longerBarred(); why != "" {
		slog.Info("an add-on asked for longer listening; not now", "addon", l.Addon, "why", why)
		return nil
	}
	window := min(l.For, left)
	if window < longerLeast {
		slog.Info("an add-on asked for longer listening; the wake word is needed again", "addon", l.Addon)
		return nil
	}
	slog.Info("listening longer for an add-on", "addon", l.Addon, "for", window.Round(time.Second))
	return &longTurn{addon: l.Addon, until: now.Add(window)}
}

// longerAgain is the open longer listening gone on with, when what ended the turn was not speech and
// there is time left; or nil.
func (c *conversation) longerAgain() *longTurn {
	l := c.longer
	if l == nil || !l.spoke || c.shown.Heard != "" || c.phase != phaseThinking ||
		l.until.Sub(c.now()) < longerLeast || longerBarred() != "" {
		return nil
	}
	slog.Info("that was not speech; listening on", "addon", l.addon)
	return &longTurn{addon: l.addon, until: l.until, again: true}
}

// longerStarted is somebody beginning to speak in longer listening: they are given a turn's own time.
func (c *conversation) longerStarted(id string) {
	if c.longer == nil || c.phase != phaseListening || id != c.turn.ID() {
		return
	}
	c.longer.spoke = true
	c.shown.Until = time.Time{}
	c.arm(wakeword.MaxListen(c.slot))
	Changed.Emit(c.shown)
}

// longerCheck ends longer listening that something has come up to bar, once a second.
func (c *conversation) longerCheck() {
	if c.longer == nil || c.phase != phaseListening {
		return
	}
	if why := longerBarred(); why != "" {
		slog.Info("longer listening ended", "addon", c.longer.addon, "why", why)
		c.clearPending()
		c.idle("longer listening barred", activity.Canceled)
	}
}

// longerOver is whether text, heard in longer listening, only asks for it to end.
func longerOver(text string) bool {
	return closingExact(text) || (len(stopSplit(text)) == 1 && stopsRing(text))
}

const (
	// longerKept is how much is kept while nobody speaks, and how long at the start somebody already
	// speaking, whom there is no quiet to tell from, is listened for by how they stop.
	longerKept = 3 * mic.Rate
	// longerLead is what goes before the moment speech was noticed.
	longerLead = mic.Rate
	// longerLoud is how far over the room a window (endpoint.Window) is to be speech, and longerNear how
	// near the room it is back to being the room.
	longerLoud, longerNear = 2.5, 1.5
	// longerRoom is how many windows the room's level is taken from, longerQuiet how many at that level
	// end a request too short for the usual end of speech ("next").
	longerRoom, longerQuiet = 30, 10
	// longerTail is how long after a sound of the device's own the room may still ring with it.
	longerTail = 500 * time.Millisecond
	// longerFloor is a room's level at the least, in the microphone's units: digital silence is none.
	longerFloor = 20
)

// ownSound is whether the device makes a sound of its own now; a variable for the tests.
var ownSound = func() bool { return speaker.Sound().Busy() }

// speechWait notices somebody beginning to speak near the device: two of the last five windows well over
// the level the room has been at. Somebody speaking from the very start is noticed as they stop.
type speechWait struct {
	kept   []int16 // the newest of what was heard, at most longerKept
	seen   int     // the windows so far, counted to longerRoom
	win    []int16 // the window being filled
	levels []float64
	loud   []bool
	end    endpoint.Settings // how somebody already speaking is told to have stopped (spokeFirst)
}

func newSpeechWait() *speechWait { return &speechWait{end: endpointSettings()} }

// room is the level the room is at: most windows are nobody speaking.
func (w *speechWait) room() float64 {
	if len(w.levels) == 0 {
		return longerFloor
	}
	s := slices.Clone(w.levels)
	slices.Sort(s)
	return max(s[len(s)*2/5], longerFloor)
}

// deaf lets go of what was being heard, the device having begun to make a sound of its own. The room's
// level stays, for after it.
func (w *speechWait) deaf() { w.kept, w.win, w.loud = w.kept[:0], w.win[:0], w.loud[:0] }

// feed takes a frame, and answers what to send once somebody speaks: nil until then.
func (w *speechWait) feed(frame []int16) []int16 {
	w.kept = append(w.kept, frame...)
	if over := len(w.kept) - longerKept; over > 0 {
		w.kept = append(w.kept[:0], w.kept[over:]...)
	}
	w.win = append(w.win, frame...)
	for len(w.win) >= endpoint.Window {
		level := windowLevel(w.win[:endpoint.Window])
		w.win = append(w.win[:0], w.win[endpoint.Window:]...)
		loud := len(w.levels) >= 3 && level > longerLoud*w.room()
		if w.loud = append(w.loud, loud); len(w.loud) > 5 {
			w.loud = w.loud[1:]
		}
		if n := len(slices.DeleteFunc(slices.Clone(w.loud), func(b bool) bool { return !b })); n >= 2 {
			return w.kept[max(len(w.kept)-longerLead, 0):]
		}
		if w.levels = append(w.levels, level); len(w.levels) > longerRoom {
			w.levels = w.levels[1:]
		}
		if w.seen < longerRoom {
			if w.seen++; w.spokeFirst() {
				return w.kept
			}
		}
	}
	return nil
}

// spokeFirst is somebody having been speaking as the listening began, and having stopped: what was well
// over the quiet after it, and for as long as a word is. Measured against the loudest of it once it is
// over, as in a hushed room the quiet itself is as loud as anything heard until something falls.
func (w *speechWait) spokeFirst() bool {
	n := len(w.levels) - w.end.Quiet
	if n < 3 {
		return false
	}
	peak, after := slices.Max(w.levels[:n]), slices.Max(w.levels[n:])
	if after >= w.end.Off*peak || peak <= longerLoud*max(after, longerFloor) {
		return false
	}
	loud, near := 0, 0
	for _, l := range w.levels[:n] {
		if l >= w.end.On*peak {
			loud++
		}
		if l >= w.end.Off*peak {
			near++
		}
	}
	return loud >= 2 && near >= 3
}

func windowLevel(win []int16) float64 {
	var sum float64
	for _, s := range win {
		sum += float64(s) * float64(s)
	}
	return math.Sqrt(sum / float64(len(win)))
}

// speechEnd is the end of what is said in longer listening: the usual end of speech, or the room back at
// its level for a second, which a single short word needs.
type speechEnd struct {
	ep    *endpoint.Detector
	room  float64
	win   []int16
	quiet int
}

func (e *speechEnd) feed(frame []int16) bool {
	if e.ep.Feed(frame) {
		return true
	}
	e.win = append(e.win, frame...)
	for len(e.win) >= endpoint.Window {
		if windowLevel(e.win[:endpoint.Window]) < longerNear*e.room {
			e.quiet++
		} else {
			e.quiet = 0
		}
		e.win = append(e.win[:0], e.win[endpoint.Window:]...)
	}
	return e.quiet >= longerQuiet
}

// startLonger is startAudio for longer listening: nothing is sent until somebody speaks. hold is how long
// the reply's tail, or the turn's own sound, is still to be heard. begin has the backend take up a turn
// of speech, and goes before the first of it.
func (c *conversation) startLonger(slot int, hold time.Duration, begin func() error) {
	ctx, cancel := context.WithCancel(context.Background())
	c.stopAudio = cancel
	id, be := c.turn.ID(), c.be
	if d, ok := be.(*direct); ok {
		start := begin
		begin = func() error {
			err := start()
			d.doubtNoise()
			return err
		}
	}
	listened := phone.Get().TurnListening()
	streams.Add(1)
	go func() {
		defer streams.Done()
		defer listened()
		frames, _, unlisten := c.listenHistory("turn", 0)
		defer unlisten()
		c.pumpLonger(ctx, be, slot, id, hold, begin, frames)
	}()
}

func (c *conversation) pumpLonger(ctx context.Context, be backend, slot int, id string, hold time.Duration, begin func() error, frames <-chan []int16) {
	clear := clock().Add(hold)
	wait, buf := newSpeechWait(), []byte(nil)
	var end *speechEnd
	ended := false
	for {
		var frame []int16
		select {
		case <-ctx.Done():
			return
		case f, ok := <-frames:
			if !ok || ctx.Err() != nil {
				return
			}
			frame = f
		}
		// Asked at every frame, so the tail counts from the sound's end and not from when it was last looked for.
		if end == nil && ownSound() {
			wait.deaf()
			if tail := clock().Add(longerTail); tail.After(clear) {
				clear = tail
			}
			continue
		}
		if clock().Before(clear) {
			continue
		}
		if end == nil {
			said := wait.feed(frame)
			if said == nil {
				continue
			}
			slog.Info("somebody spoke in longer listening", "slot", slot+1, "room", math.Round(wait.room()))
			end = &speechEnd{ep: endpoint.New(endpointSettings()), room: wait.room()}
			c.post(event{kind: evLongerHeard, text: id})
			c.send("start of speech", begin)
			buf = encode(buf[:0], said)
			recording.Get().Frame(buf)
			if !c.sendHistory(ctx, be, buf, 0) {
				return
			}
			ended = end.feed(said)
		} else {
			buf = encode(buf[:0], frame)
			recording.Get().Frame(buf)
			c.sendAudio(be, buf)
			if ended {
				continue
			}
			ended = end.feed(frame)
		}
		if ended {
			c.post(event{kind: evSpokeEnd, text: id})
		}
	}
}
