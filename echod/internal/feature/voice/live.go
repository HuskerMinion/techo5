package voice

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/feedback"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Live voice (talk1, #1276): a slot chosen for an add-on (config.WakeWord.Talk) is answered by it. The add-on
// hears the room from the wake word until the turn ends, and speaks back while it hears, so the turn has a
// microphone feed and a voice of its own rather than the listening, thinking and replying of the others:
//
//   - Only somebody in the room opens one, with the wake word or a button on the device.
//   - Every frame is looked at before it goes (liveGate). A mute, a call, a ring, an announcement or
//     something else that has the microphones ends the turn, and none of it is heard.
//   - A wake word takes it over at any step, and the stop word and the action button end it.
//   - It lasts realtimeTurn at the most, and counts toward the day's minutes of realtime voice.
//   - Nothing of it is recorded.
//
// What the add-on does (LiveSink, off the loop) is kept in liveTurn, and the loop is told to look (evLive).
// It looks once a second as well (liveCheck), so an event lost to a full queue strands nothing.

// LiveSink is what the add-on's side of a turn does, as serve.TalkSink has it.
type LiveSink interface {
	Play(ctx context.Context, samples []int16, rate int, last bool) error
	Flush() (played, dropped time.Duration)
	Status() (played, buffered time.Duration)
	State(state string)
	Done(reason string)
}

// LiveTurn is a turn an add-on has, as serve.TalkTurn is one. Hear may not wait.
type LiveTurn interface {
	Hear(samples []int16, flags uint16)
	End(reason string)
}

// LiveHost is the add-ons that can take a turn. Open fills in what is not known here, the language.
type LiveHost interface {
	// Ready is whether the add-on can take a turn now, and if not why, in its words.
	Ready(addon string) (ok bool, why string)
	Open(addon string, st addonapi.TalkStart, sink LiveSink) (LiveTurn, error)
}

var liveHost atomic.Pointer[LiveHost]

// SetLiveHost installs the add-on host, which imports this package.
func SetLiveHost(h LiveHost) { liveHost.Store(&h) }

var errNoLiveHost = errors.New("no add-ons run here")

// liveCallTail is how long after a call, or anything else that had the microphones, frames are held back:
// the last of it may still be on its way.
const liveCallTail = time.Second

// What bars a live turn; variables for the tests.
var (
	// liveMuted fails closed: microphones whose mute can't be read are taken as muted.
	liveMuted = func() bool { on, err := mute.Get().Muted(); return on || err != nil }
	liveCut   = privacy.SoftwareCut
	liveCall  = func() bool { return phone.Get().Busy() }
	liveRing  = ring.IsSounding
	liveNear  = func() mic.NearOverEchoInfo { return mic.Get().NearOverEchoInfo() }
)

// talkAddon is the add-on that answers a slot, empty for none.
func talkAddon(slot int) string {
	if w := config.Get().Wake.Words; slot >= 0 && slot < len(w) {
		return w[slot].Talk
	}
	return ""
}

// liveBackend is the backend of a turn an add-on answers. Nothing goes through the send queue: the turn has
// its own feed (startLive), and is ended by endLive.
type liveBackend struct {
	c     *conversation
	addon string
	heard bool // the slot's word is one an add-on listens for (wake1)
}

// liveBackendFor is the backend of a slot addon answers.
func (c *conversation) liveBackendFor(slot int, addon string) *liveBackend {
	return &liveBackend{c: c, addon: addon, heard: config.Get().Wake.Slot(slot).Addon != ""}
}

func (*liveBackend) Start(string) error { return nil }
func (*liveBackend) Audio([]byte) error { return nil }
func (*liveBackend) End() error         { return nil }
func (*liveBackend) Stop() error        { return nil }
func (*liveBackend) Name() string       { return "live voice" }

// Ready is whether the add-on can take a turn, the day has minutes left, and nothing bars it.
func (l *liveBackend) Ready() bool {
	h := liveHost.Load()
	if l.heard { // the config refuses it too, but a settings file can bring the word: add-ons could open turns
		slog.Warn("an add-on can't answer a wake word that an add-on listens for", "addon", l.addon)
		return false
	}
	if h == nil || config.Get().Realtime.SecondsLeft(l.c.now()) <= 0 {
		return false
	}
	if send, why := l.c.liveGate(); !send || why != "" {
		return false
	}
	ok, why := (*h).Ready(l.addon)
	if !ok {
		slog.Info("the add-on can't take a turn", "addon", l.addon, "why", why)
	}
	return ok
}

// liveGate is whether what the microphones hear now may go to an add-on, and why the turn ends if not: empty
// for a cut that passes by itself (privacy.Hush). Read for every frame.
func (c *conversation) liveGate() (send bool, why string) {
	switch {
	case liveMuted():
		return false, addonapi.TalkEndMuted
	case liveCall(), micTaken(), liveRing(), c.announcing.Load() > 0:
		return false, addonapi.TalkEndTaken
	}
	return !liveCut(), ""
}

// liveTurn is the open turn an add-on answers.
type liveTurn struct {
	addon string
	voice *talkVoice
	look  func() // has the loop look
	at    time.Time

	turn   LiveTurn // set as it opens
	spoke  bool     // the loop's: some of an answer was heard
	posted atomic.Bool

	mu     sync.Mutex
	said   string // what the add-on said it does last
	ending bool   // it is done, once its voice has been heard
	why    string // why the turn is over, one of addonapi's TalkEnd reasons: the first there is
	closed bool   // nothing goes to the add-on any more
}

// over notes why the turn is to end, unless something ended it before.
func (t *liveTurn) over(why string) {
	t.mu.Lock()
	if t.why == "" {
		t.why = why
	}
	t.mu.Unlock()
	t.look()
}

func (t *liveTurn) hear(frame []int16, flags uint16) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed && t.why == "" && !t.ending {
		t.turn.Hear(frame, flags)
	}
}

func (t *liveTurn) Play(ctx context.Context, samples []int16, rate int, last bool) error {
	err := t.voice.Play(ctx, samples, rate, last)
	if errors.Is(err, errTalkCut) { // not the add-on's failure, which it would be taken for
		if t.voice.taken() {
			t.over(addonapi.TalkEndTaken)
		} else {
			t.over(addonapi.TalkEndStopped)
		}
		return nil // what ends the turn is noted: an error here would tell the add-on that it failed
	}
	return err
}

func (t *liveTurn) Flush() (played, dropped time.Duration) {
	played, dropped = t.voice.Flush()
	t.look()
	return played, dropped
}

func (t *liveTurn) Status() (played, buffered time.Duration) { return t.voice.Status() }

func (t *liveTurn) State(state string) {
	t.mu.Lock()
	t.said = state
	t.mu.Unlock()
	t.look()
}

func (t *liveTurn) Done(reason string) {
	if reason != addonapi.TalkEndDone {
		t.over(addonapi.TalkEndError)
		return
	}
	t.voice.finish()
	t.mu.Lock()
	t.ending = true
	t.mu.Unlock()
	t.look()
}

// startLive opens a turn with the slot's add-on, and has it hear the room from the wake word on.
func (c *conversation) startLive(l *liveBackend, slot int, history time.Duration, chimed time.Time, pre *preOpenedAudio) error {
	if pre == nil {
		pre = &preOpenedAudio{}
		pre.frames, pre.pre, pre.unlisten = c.listenHistory("turn", history)
	}
	h := liveHost.Load()
	if h == nil {
		pre.unlisten()
		return errNoLiveHost
	}
	now := c.now()
	limit := min(realtimeTurn, time.Duration(config.Get().Realtime.SecondsLeft(now))*time.Second)
	t := &liveTurn{addon: l.addon, at: now}
	t.look = func() { c.askLive(t) }
	t.voice = &talkVoice{sound: c.sound, p: c.speaker, audible: t.look, over: func(cut bool) {
		if cut {
			t.over(addonapi.TalkEndTaken)
		}
		t.look()
	}}
	turn, err := (*h).Open(l.addon, addonapi.TalkStart{Seconds: int(limit / time.Second), NearSpeech: config.Get().Microphone.Cancel}, t)
	if err != nil {
		pre.unlisten()
		t.voice.stop()
		return err
	}
	t.turn = turn
	c.live = t
	c.inLive.Store(true)
	c.arm(limit)

	ctx, cancel := context.WithCancel(context.Background())
	c.stopAudio = cancel
	// What the device sounded with, or somebody else had the microphones for, is not the add-on's to hear.
	from := later(time.Time{}, c.busyAt)
	if !from.IsZero() {
		from = from.Add(liveCallTail)
	}
	said, wait := liveHeard(slot, pre.pre, chimed)
	if c.now().Add(-durationOf(len(said))).Before(from) {
		said = nil
	}
	from = later(from, c.now().Add(wait))
	streams.Add(1)
	safe.Go("live voice", func() {
		defer streams.Done()
		defer pre.unlisten()
		c.hearLive(ctx, t, said, pre.frames, from)
	})
	slog.Info("live voice: turn open", "slot", slot+1, "addon", l.addon, "limit", limit, "history_ms", len(said)*1000/mic.Rate)
	return nil
}

// liveHeard is what of a turn's history goes to the add-on, and how long the frames after it wait for the wake
// sound to be over: none of it with the echo canceller, which takes the sound out (pumpAudioChime).
func liveHeard(slot int, pre []int16, chimed time.Time) (said []int16, wait time.Duration) {
	if !holdsForTone(slot, false) {
		return pre, 0
	}
	if chimed.IsZero() {
		return nil, toneEnds(slot, false)
	}
	ago := chimedAgo(time.Since(chimed), speaker.Get().Latency())
	over := len(pre) - samplesIn(ago) + samplesIn(toneEnds(slot, false))
	return pre[min(max(over, 0), len(pre)):], durationOf(max(over-len(pre), 0))
}

// hearLive is the turn's feed: what was said as it opened, then the room from from on, until ctx ends or
// something bars it.
func (c *conversation) hearLive(ctx context.Context, t *liveTurn, said []int16, frames <-chan []int16, from time.Time) {
	hear := func(frame []int16) bool {
		send, why := c.liveGate()
		if why != "" {
			t.over(why)
			return false
		}
		if send && ctx.Err() == nil {
			t.hear(frame, c.liveFlags())
		}
		return true
	}
	const size = addonapi.MicFrameSamples
	for said = said[len(said)%size:]; len(said) > 0; said = said[size:] {
		if !hear(said[:size]) {
			return
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case frame, ok := <-frames:
			if !ok {
				return
			}
			if c.now().Before(from) {
				frame = nil
			}
			for ; len(frame) >= size; frame = frame[size:] {
				if !hear(frame[:size]) {
					return
				}
			}
		}
	}
}

func (c *conversation) liveFlags() uint16 {
	var flags uint16
	if c.speaker.Sounding() || c.sound.Busy() {
		flags |= addonapi.MicFlagSpeakerPlaying
	}
	// A person heard counts before the canceller has converged too, as it does on a call: behind a quiet
	// answer it may never converge.
	if near := liveNear(); near.Active && (near.Converged || near.Near) {
		flags |= addonapi.TalkFlagNearKnown
		if near.Near {
			flags |= addonapi.TalkFlagNearSpeech
		}
	}
	return flags
}

// askLive has the loop look at t, with one event on its way at a time.
func (c *conversation) askLive(t *liveTurn) {
	if t.posted.Swap(true) {
		return
	}
	select {
	case c.events <- event{kind: evLive}:
	default:
		t.posted.Store(false) // liveCheck looks
	}
}

// givesWay is whether a wake word takes the open turn over while it listens.
func (c *conversation) givesWay() bool { return c.inLonger.Load() || c.inLive.Load() }

// liveEvent handles an event of an open live turn, and drops one of a run of another backend's that is still
// closing. It leaves the rest to turnEvent.
func (c *conversation) liveEvent(e event) bool {
	switch e.kind {
	case evScored, evStart, evCancel, evEffect, evAnnouncing, evAnnounceAudio, evAnnounced:
		return false
	case evLive:
		c.live.posted.Store(false)
		c.liveLook()
	case evTimeout:
		c.live.over(addonapi.TalkEndTime)
		c.liveLook()
	default:
		e.dropped()
		slog.Debug("an event of another run in a live turn, dropped", "kind", e.kind)
	}
	return true
}

// liveCheck ends a live turn that something bars, also when no frame comes to tell, and looks for what an
// event lost to a full queue had to say. Once a second, and as the mute or a call changes.
func (c *conversation) liveCheck() {
	if c.live == nil {
		return
	}
	if _, why := c.liveGate(); why != "" {
		c.live.over(why)
	}
	c.liveLook()
}

// liveLook brings the turn to where the add-on has it: over, or in the phase that shows what it does.
func (c *conversation) liveLook() {
	t := c.live
	if t == nil {
		return
	}
	saying, waits := t.voice.saying()
	t.spoke = t.spoke || saying
	t.mu.Lock()
	why, said, ending := t.why, t.said, t.ending
	t.mu.Unlock()
	if why == "" && ending && !waits {
		why = addonapi.TalkEndDone
	}
	if why != "" {
		c.liveOver(why)
		return
	}
	p := phaseListening
	switch {
	case saying:
		p = phaseReplying
	case said == addonapi.TalkThinking:
		p = phaseThinking
	}
	if p != c.phase {
		c.enterLive(p)
	}
}

// enterLive moves an open live turn to another phase. Each has no limit of its own: the turn has one.
func (c *conversation) enterLive(p phase) {
	if p == phaseReplying {
		c.turn.Replying("")
		c.replies++
		c.replyingID.Store(c.replies)
		c.reply = reply{began: c.now()}
		c.shown.Audio = true
		Replying.Emit(Reply{Began: c.reply.began})
	} else if c.phase == phaseReplying {
		c.replyOver()
		Replying.Emit(Reply{Began: c.reply.began, Ended: c.now(), Why: "spoken"})
		c.reply = reply{}
	}
	c.player.Sounding(p == phaseReplying)
	c.enter(p)
	c.restyle()
}

// liveOver ends the turn for why, one of addonapi's TalkEnd reasons.
func (c *conversation) liveOver(why string) {
	how := activity.NoSpeech
	if c.live.spoke {
		how = activity.Answered
	}
	c.live.over(why)
	c.clearPending()
	switch why {
	case addonapi.TalkEndDone:
		c.idle("done", how)
	case addonapi.TalkEndTime:
		c.idle("out of time", how)
		feedback.Canceled()
	case addonapi.TalkEndTaken:
		c.turn.Cancels(activity.CutOff)
		c.idle("cut off", activity.Canceled)
	case addonapi.TalkEndError:
		c.fails(FailedError)
		c.turn.Fails("talk")
		c.idle("failed", activity.Failed)
		c.trouble()
	default:
		c.turn.Cancels(activity.Stopped)
		c.idle(why, activity.Canceled)
	}
}

// endLive ends the add-on's side of the turn being closed, if it has one: what the room says is not heard
// from here on, and what the add-on says not played. For a turn ended from outside, how says what it was.
func (c *conversation) endLive(how activity.Ending) {
	t := c.live
	if t == nil {
		return
	}
	c.live = nil
	c.inLive.Store(false)
	t.mu.Lock()
	t.closed = true
	why := t.why
	t.mu.Unlock()
	if why == "" {
		if _, why = c.liveGate(); why == "" { // a talk through a camera cancels the turn as it takes over
			why = addonapi.TalkEndStopped
			if how == activity.Failed {
				why = addonapi.TalkEndError
			}
		}
	}
	t.turn.End(why)
	t.voice.stop()

	now := c.now()
	secs := max(int(now.Sub(t.at).Round(time.Second)/time.Second), 1)
	// Off the loop, as realtime voice's are (closeLocked): the file is written and synced.
	c.counting.Add(1)
	safe.Go("live voice minutes", func() {
		defer c.counting.Done()
		if err := config.Set().Realtime().Used(secs, now); err != nil {
			slog.Warn("live voice: the day's minutes could not be counted", "err", err)
		}
	})
	slog.Info("live voice: turn over", "addon", t.addon, "why", why, "seconds", secs)
}
