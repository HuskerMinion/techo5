package voice

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// fakeLive is an add-on host with one add-on, and the turns it was given.
type fakeLive struct {
	refuses error

	mu    sync.Mutex
	turns []*fakeLiveTurn
}

type fakeLiveTurn struct {
	st   addonapi.TalkStart
	sink LiveSink

	mu    sync.Mutex
	heard []int16 // the first sample of each frame
	flags []uint16
	after int // frames heard after the end
	ended []string
}

func (h *fakeLive) Ready(addon string) (bool, string) { return addon == "chat", "" }

func (h *fakeLive) Open(addon string, st addonapi.TalkStart, sink LiveSink) (LiveTurn, error) {
	if h.refuses != nil {
		return nil, h.refuses
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	t := &fakeLiveTurn{st: st, sink: sink}
	h.turns = append(h.turns, t)
	return t, nil
}

func (t *fakeLiveTurn) Hear(s []int16, flags uint16) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.ended) > 0 {
		t.after++
	}
	t.heard, t.flags = append(t.heard, s[0]), append(t.flags, flags)
}

func (t *fakeLiveTurn) End(reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ended = append(t.ended, reason)
}

func (t *fakeLiveTurn) state() (heard, after int, ended []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.heard), t.after, append([]string(nil), t.ended...)
}

type liveRig struct {
	c    *conversation
	host *fakeLive
	mic  chan []int16
	pre  []int16

	muted, cut, call, rings atomic.Bool
}

// newLiveRig is an idle device whose first wake word an add-on answers, on a speaker that plays in real time.
func newLiveRig(t *testing.T) *liveRig {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).Talk("chat"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
		t.Fatal(err)
	}
	r := &liveRig{host: &fakeLive{}, mic: make(chan []int16)}
	wasHost := liveHost.Load()
	wasMuted, wasCut, wasCall, wasRing, wasNear := liveMuted, liveCut, liveCall, liveRing, liveNear
	liveMuted, liveCut, liveCall, liveRing = r.muted.Load, r.cut.Load, r.call.Load, r.rings.Load
	liveNear = func() mic.NearOverEchoInfo { return mic.NearOverEchoInfo{Active: true, Converged: true, Near: true} }
	SetLiveHost(r.host)

	p := speaker.NewBuffered(0)
	c := newConversation(&esphome.VoiceSatellite{ActiveWakeWords: []string{"hey_jarvis"}})
	c.speaker, c.sound = p, speaker.NewDriver(p)
	c.claim = c.leds.Claim(led.PriorityTurn)
	c.busy = func() bool { return false }
	c.ha.ready = func() bool { return true }
	c.ha.start = func(string) error { return nil }
	c.ha.stop = func() error { return nil }
	c.listen = func(string, time.Duration) (<-chan []int16, []int16, func()) { return r.mic, r.pre, func() {} }
	r.c = c
	t.Cleanup(func() {
		c.handle(event{kind: evCancel})
		streams.Wait()
		c.counting.Wait()
		c.claim.Release()
		_ = p.Close()
		liveHost.Store(wasHost)
		liveMuted, liveCut, liveCall, liveRing, liveNear = wasMuted, wasCut, wasCall, wasRing, wasNear
	})
	return r
}

// wake opens a turn with the wake word.
func (r *liveRig) wake(t *testing.T) *fakeLiveTurn {
	t.Helper()
	r.c.handle(event{kind: evStart, woke: true, at: time.Now()})
	return r.turn(t, 1)
}

func (r *liveRig) turn(t *testing.T, n int) *fakeLiveTurn {
	t.Helper()
	r.host.mu.Lock()
	defer r.host.mu.Unlock()
	if len(r.host.turns) != n {
		t.Fatalf("%d turns opened, want %d", len(r.host.turns), n)
	}
	if n == 0 {
		return nil
	}
	return r.host.turns[n-1]
}

func liveFrame(v int16) []int16 {
	f := make([]int16, addonapi.MicFrameSamples)
	f[0] = v
	return f
}

// say puts a frame in the microphone, and is whether anybody still listened to it.
func (r *liveRig) say(v int16) bool {
	select {
	case r.mic <- liveFrame(v):
		return true
	case <-time.After(100 * time.Millisecond):
		return false
	}
}

// until has the loop handle what is posted until ok.
func (r *liveRig) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	end := time.After(5 * time.Second)
	for !ok() {
		var grace <-chan time.Time
		if r.c.grace != nil {
			grace = r.c.grace.C
		}
		select {
		case <-grace:
			r.c.handle(event{kind: evPending})
		case e := <-r.c.events:
			r.c.handle(e)
		case fn := <-r.c.out:
			_ = fn()
		case <-time.After(5 * time.Millisecond):
		case <-end:
			t.Fatalf("not in time: %s (phase %v)", what, r.c.phase)
		}
	}
}

func (r *liveRig) in(p phase) func() bool { return func() bool { return r.c.phase == p } }

// over checks a turn ended once, for why, and heard nothing after it.
func (r *liveRig) over(t *testing.T, turn *fakeLiveTurn, why string) {
	t.Helper()
	r.until(t, "the turn's end", r.in(phaseIdle))
	r.say(99)
	streams.Wait()
	_, after, ended := turn.state()
	if len(ended) != 1 || ended[0] != why {
		t.Errorf("ended %q, want once %q", ended, why)
	}
	if after != 0 {
		t.Errorf("%d frames heard after the end", after)
	}
	if r.c.live != nil || r.c.inLive.Load() {
		t.Error("the turn is still there")
	}
}

func voiceOf(d time.Duration) []int16 { return make([]int16, int(d*24000/time.Second)) }

func TestALiveTurnHearsTheRoomAllTheWay(t *testing.T) {
	r := newLiveRig(t)
	r.pre = append(make([]int16, 7), append(liveFrame(1), liveFrame(2)...)...)
	turn := r.wake(t)
	if turn.st.Seconds != 300 || r.c.phase != phaseListening {
		t.Fatalf("opened with %+v, phase %v", turn.st, r.c.phase)
	}
	r.say(3)
	turn.sink.State(addonapi.TalkThinking)
	r.until(t, "thinking", r.in(phaseThinking))
	r.say(4)
	if err := turn.sink.Play(context.Background(), voiceOf(300*time.Millisecond), 24000, true); err != nil {
		t.Fatal(err)
	}
	turn.sink.State(addonapi.TalkSpeaking)
	r.until(t, "replying", r.in(phaseReplying))
	if !r.c.shown.Audio || r.c.replyingID.Load() == 0 {
		t.Error("the answer is not told as heard")
	}
	r.say(5)
	r.until(t, "listening again", r.in(phaseListening))
	r.say(6)
	r.until(t, "six frames", func() bool { n, _, _ := turn.state(); return n == 6 })
	for i, v := range turn.heard {
		if v != int16(i+1) {
			t.Fatalf("heard %v", turn.heard)
		}
	}
	const near = addonapi.TalkFlagNearKnown | addonapi.TalkFlagNearSpeech
	if turn.flags[0] != near || turn.flags[4] != near|addonapi.MicFlagSpeakerPlaying {
		t.Errorf("flags %v", turn.flags)
	}

	// Its end lets the voice be heard out, the last of it marked or not, and the room no more.
	if err := turn.sink.Play(context.Background(), voiceOf(300*time.Millisecond), 24000, false); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	turn.sink.Done(addonapi.TalkEndDone)
	r.say(7)
	r.over(t, turn, addonapi.TalkEndDone)
	if took := time.Since(began); took < 200*time.Millisecond {
		t.Errorf("the voice was cut after %v", took)
	}
	if n, _, _ := turn.state(); n != 6 {
		t.Errorf("%d frames heard, want none after the add-on was done", n)
	}
	r.c.counting.Wait()
	if used := config.Get().Realtime.UsedSeconds; used < 1 || used > 5 {
		t.Errorf("%d seconds counted", used)
	}
}

// Whatever takes the microphones or cuts them ends the turn, and the frame it is seen with is not heard.
func TestWhatEndsALiveTurnIsNotHeard(t *testing.T) {
	for name, tc := range map[string]struct {
		bar func(r *liveRig)
		why string
	}{
		"mute":         {func(r *liveRig) { r.muted.Store(true) }, addonapi.TalkEndMuted},
		"call":         {func(r *liveRig) { r.call.Store(true) }, addonapi.TalkEndTaken},
		"ring":         {func(r *liveRig) { r.rings.Store(true) }, addonapi.TalkEndTaken},
		"announcement": {func(r *liveRig) { r.c.announcing.Add(1) }, addonapi.TalkEndTaken},
	} {
		for _, frames := range []bool{true, false} { // seen by the feed, and with no frames by the tick
			t.Run(name, func(t *testing.T) {
				r := newLiveRig(t)
				turn := r.wake(t)
				r.say(1)
				r.until(t, "a frame", func() bool { n, _, _ := turn.state(); return n == 1 })
				tc.bar(r)
				if frames {
					r.say(2)
				} else {
					r.c.handle(event{kind: evWatch})
				}
				r.over(t, turn, tc.why)
				if n, _, _ := turn.state(); n != 1 {
					t.Errorf("%d frames heard, want 1", n)
				}
			})
		}
	}
}

// A hush passes by itself: the turn goes on, without what was said in it.
func TestAHushIsNotHeard(t *testing.T) {
	r := newLiveRig(t)
	turn := r.wake(t)
	r.cut.Store(true)
	r.say(1)
	r.say(2)
	r.say(3) // the second has been looked at once this is taken
	r.c.handle(event{kind: evWatch})
	if n, _, ended := turn.state(); n != 0 || len(ended) != 0 {
		t.Errorf("in a hush: %d frames heard, ended %q", n, ended)
	}
}

// The end of a call is not in what the turn after it is given.
func TestNothingOfACallBeforeIsHeard(t *testing.T) {
	r := newLiveRig(t)
	r.pre = liveFrame(1)
	r.c.setBusyAt(time.Now())
	turn := r.wake(t)
	r.say(2)
	r.say(3)
	if n, _, _ := turn.state(); n != 0 {
		t.Errorf("%d frames heard right after a call", n)
	}
}

func TestAWakeWordTakesALiveTurnOver(t *testing.T) {
	r := newLiveRig(t)
	first := r.wake(t)
	v := &Voice{turn: r.c}
	if v.Listening() || !v.Interruptible() || !v.Sounding() {
		t.Error("a live turn that listens does not give way to a wake word or the stop word")
	}
	r.c.handle(event{kind: evStart, woke: true, at: time.Now()})
	if _, _, ended := first.state(); len(ended) != 1 || ended[0] != addonapi.TalkEndStopped {
		t.Errorf("the first turn ended %q", ended)
	}
	r.until(t, "the second turn", r.in(phaseListening))
	if turn := r.turn(t, 2); turn == first {
		t.Error("no turn of its own")
	}
	r.c.counting.Wait()
	if used := config.Get().Realtime.UsedSeconds; used != 1 {
		t.Errorf("%d seconds counted for one turn over", used)
	}
}

func TestTheStopWordEndsALiveTurn(t *testing.T) {
	r := newLiveRig(t)
	turn := r.wake(t)
	(&Voice{turn: r.c}).Interrupt()
	r.over(t, turn, addonapi.TalkEndStopped)
}

func TestAnotherSoundCutsALiveTurnOff(t *testing.T) {
	r := newLiveRig(t)
	turn := r.wake(t)
	if err := turn.sink.Play(context.Background(), voiceOf(300*time.Millisecond), 24000, false); err != nil {
		t.Fatal(err)
	}
	r.until(t, "replying", r.in(phaseReplying))
	other := r.c.sound.Claim("alarm", func(ctx context.Context, _ *speaker.Player) error { <-ctx.Done(); return nil })
	defer r.c.sound.End(other)
	r.over(t, turn, addonapi.TalkEndTaken)
	if h := r.c.sound.Holder(); h != "alarm" {
		t.Errorf("the speaker is %q's", h)
	}
}

func TestAnAddonThatFailsIsToldOf(t *testing.T) {
	r := newLiveRig(t)
	shown := shownStates(t)
	turn := r.wake(t)
	turn.sink.Done(addonapi.TalkEndError)
	r.over(t, turn, addonapi.TalkEndError)
	if last := (*shown)[len(*shown)-1]; last.Failed != FailedError {
		t.Errorf("the screen shows %+v", last)
	}

	r.host.refuses = errors.New("busy")
	r.c.handle(event{kind: evStart, woke: true, at: time.Now()})
	if last := (*shown)[len(*shown)-1]; r.c.phase != phaseIdle || r.c.live != nil || last.Failed != FailedNoAssistant {
		t.Errorf("a turn that could not open: %v, %+v", r.c.phase, last)
	}
}

func TestALiveTurnHasItsTime(t *testing.T) {
	r := newLiveRig(t)
	day := time.Now()
	_ = config.Set().Realtime().Used(config.DefaultDailyMinutes*60-40, day)
	turn := r.wake(t)
	if turn.st.Seconds != 40 {
		t.Errorf("%d seconds, with 40 left of the day", turn.st.Seconds)
	}
	r.c.handle(event{kind: evTimeout})
	r.over(t, turn, addonapi.TalkEndTime)

	r.c.counting.Wait()
	_ = config.Set().Realtime().Used(60, day)
	r.c.handle(event{kind: evStart, woke: true, at: time.Now()})
	r.turn(t, 1)
	if (&Voice{turn: r.c}).CanAnswer(0) {
		t.Error("a slot can answer with the day's minutes used")
	}
}

// What is left of a Home Assistant run changes nothing in a live turn.
func TestALateRunLeavesALiveTurnAlone(t *testing.T) {
	r := newLiveRig(t)
	turn := r.wake(t)
	for _, k := range []eventKind{evHeard, evReplyText, evReplyURL, evStreamStart, evStreamAudio, evStreamEnd,
		evContinue, evRunEnd, evError, evPlayed, evCutOff, evSpokeEnd, evWakeRejected} {
		r.c.handle(event{kind: k, text: "stop", url: "http://ha.invalid/x"})
	}
	if _, _, ended := turn.state(); len(ended) != 0 || r.c.phase != phaseListening || r.c.pending != nil {
		t.Errorf("ended %q, phase %v, pending %v", ended, r.c.phase, r.c.pending)
	}
}

// Home Assistant opens no turn of an add-on's: its question is its own assistant's, and so is what follows.
func TestHomeAssistantOpensNoLiveTurn(t *testing.T) {
	for name, e := range map[string]event{"question": {asked: true}, "button": {remote: true}} {
		t.Run(name, func(t *testing.T) {
			r := newLiveRig(t)
			e.kind, e.at = evStart, time.Now()
			r.c.handle(e)
			r.turn(t, 0)
			if !r.c.onHA() || r.c.phase != phaseListening {
				t.Errorf("answered by %s, phase %v", r.c.be.Name(), r.c.phase)
			}
		})
	}
	r := newLiveRig(t)
	r.c.start(nextTurn{followUp: true, at: time.Now()})
	r.turn(t, 0)
	r.c.handle(event{kind: evCancel})

	r.c.handle(event{kind: evStart, at: time.Now()}) // the button on the device
	r.turn(t, 1)
}

// A settings file can bring a slot the word of the add-on that answers it: it opens no turn then.
func TestNoLiveTurnOnTheAddonsOwnWord(t *testing.T) {
	r := newLiveRig(t)
	if !r.c.backendFor(0).Ready() {
		t.Fatal("not ready with a word of the device's")
	}
	for addon, want := range map[string]bool{"chat": false, "other": true} {
		if err := config.Set().Wake(0).Choice("theirs", addon); err != nil {
			t.Fatal(err)
		}
		if addon == "chat" { // as a file would leave it
			l := r.c.liveBackendFor(0, "chat")
			if l.Ready() != want {
				t.Errorf("%s's word: ready %v", addon, !want)
			}
			if err := config.Set().Wake(0).Choice("hey_jarvis", ""); err != nil {
				t.Fatal(err)
			}
			if err := config.Set().Wake(0).Talk("chat"); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if r.c.backendFor(0).Ready() != want {
			t.Errorf("%s's word: ready %v", addon, !want)
		}
	}
}

// A person heard over the speaker is passed on before the canceller has converged, and nobody heard then is
// "not known".
func TestLiveNearBeforeTheCancellerConverges(t *testing.T) {
	r := newLiveRig(t)
	const known, person = addonapi.TalkFlagNearKnown, addonapi.TalkFlagNearSpeech
	for _, tc := range []struct {
		near mic.NearOverEchoInfo
		want uint16
	}{
		{mic.NearOverEchoInfo{}, 0},
		{mic.NearOverEchoInfo{Active: true}, 0},
		{mic.NearOverEchoInfo{Active: true, Near: true}, known | person},
		{mic.NearOverEchoInfo{Active: true, Converged: true}, known},
		{mic.NearOverEchoInfo{Active: true, Converged: true, Near: true}, known | person},
	} {
		liveNear = func() mic.NearOverEchoInfo { return tc.near }
		if got := r.c.liveFlags(); got != tc.want {
			t.Errorf("%+v: flags %#x, want %#x", tc.near, got, tc.want)
		}
	}
}
