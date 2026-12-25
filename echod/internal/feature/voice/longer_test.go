package voice

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/endpoint"
	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
)

// room is d of noise at an RMS level; toneFor the same of a 300 Hz tone over it.
func room(d time.Duration, rms float64) []int16 {
	r := rand.New(rand.NewSource(1))
	out := make([]int16, samplesIn(d))
	for i := range out {
		out[i] = int16(r.NormFloat64() * rms)
	}
	return out
}

func toneFor(d time.Duration, rms float64) []int16 {
	out := make([]int16, samplesIn(d))
	for i := range out {
		out[i] = int16(rms * math.Sqrt2 * math.Sin(2*math.Pi*300*float64(i)/mic.Rate))
	}
	return out
}

func frames(parts ...[]int16) (out [][]int16) {
	for _, p := range parts {
		for len(p) >= 320 {
			out, p = append(out, p[:320]), p[320:]
		}
	}
	return out
}

// noticedAt feeds w and answers when speech was noticed, and how much was handed over; -1 for never.
func noticedAt(w *speechWait, in [][]int16) (at time.Duration, said int) {
	n := 0
	for _, f := range in {
		n += len(f)
		if s := w.feed(f); s != nil {
			return time.Duration(n) * time.Second / mic.Rate, len(s)
		}
	}
	return -1, 0
}

// A quiet room, a loud steady one and a single click are nobody speaking; a word is, soon, and what goes
// before it is kept; somebody already speaking is noticed as they stop.
func TestSpeechIsNoticed(t *testing.T) {
	for _, level := range []float64{2, 60, 600} {
		if at, _ := noticedAt(newSpeechWait(), frames(room(60*time.Second, level))); at >= 0 {
			t.Errorf("a room at %v: noticed at %v", level, at)
		}
		at, said := noticedAt(newSpeechWait(), frames(room(20*time.Second, level), toneFor(400*time.Millisecond, max(6*level, 300)), room(time.Second, level)))
		if at < 20*time.Second || at > 20*time.Second+400*time.Millisecond {
			t.Errorf("a word in a room at %v: noticed at %v", level, at)
		}
		if said != longerLead {
			t.Errorf("a room at %v: %d samples handed over", level, said)
		}
	}
	if at, _ := noticedAt(newSpeechWait(), frames(room(5*time.Second, 60), toneFor(60*time.Millisecond, 3000), room(5*time.Second, 60))); at >= 0 {
		t.Errorf("a click: noticed at %v", at)
	}
	at, said := noticedAt(newSpeechWait(), frames(toneFor(time.Second, 1500), room(3*time.Second, 60)))
	if at < time.Second || at > 3*time.Second || said < samplesIn(time.Second) {
		t.Errorf("speaking from the start: noticed at %v, %d samples handed over", at, said)
	}
}

// levels is sound at these RMS levels, a tenth of a second each.
func levels(rms ...float64) (out []int16) {
	for _, l := range rms {
		out = append(out, toneFor(100*time.Millisecond, l)...)
	}
	return out
}

// In the first seconds a hushed room's own sounds are nobody having spoken: what was measured on a Show
// 8 that answered them (2026-12-24), a bump too faint to be anybody, and a click over two windows.
func TestAHushedRoomIsNotSpeech(t *testing.T) {
	hush := []float64{3, 2, 2, 2, 3, 3, 2, 3, 3, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2}
	for name, bump := range map[string][]float64{"measured": {20, 51}, "faint": {30, 45, 45, 40}, "click": {900, 900}} {
		at, _ := noticedAt(newSpeechWait(), frames(levels(append(append(append([]float64{}, hush...), bump...), hush...)...)))
		if name != "click" && at >= 0 {
			t.Errorf("%s: noticed at %v", name, at)
		}
		at, _ = noticedAt(newSpeechWait(), frames(levels(append(append([]float64{}, bump...), hush...)...)))
		if at >= 0 {
			t.Errorf("%s at the start: noticed at %v", name, at)
		}
	}
	at, _ := noticedAt(newSpeechWait(), frames(levels(append([]float64{60, 158, 98, 53}, hush...)...)))
	if at < 0 || at > 2*time.Second {
		t.Errorf("a word at the start: noticed at %v", at)
	}
}

// One short word ends once the room is itself again, and a pause between words does not end a request.
func TestOneWordEnds(t *testing.T) {
	run := func(parts ...[]int16) time.Duration {
		e, n := &speechEnd{ep: endpoint.New(endpoint.Default), room: 60}, 0
		for _, f := range frames(parts...) {
			n += len(f)
			if e.feed(f) {
				return time.Duration(n) * time.Second / mic.Rate
			}
		}
		return -1
	}
	if at := run(toneFor(150*time.Millisecond, 900), room(4*time.Second, 60)); at < 0 || at > 2*time.Second {
		t.Errorf("one word ended at %v", at)
	}
	if at := run(toneFor(800*time.Millisecond, 900), room(300*time.Millisecond, 60), toneFor(800*time.Millisecond, 900)); at >= 0 {
		t.Errorf("a pause ended it at %v", at)
	}
}

// longRig is a direct conversation whose microphone, clock, speech-to-text and model are the test's.
type longRig struct {
	c      *conversation
	mic    chan []int16
	mu     sync.Mutex
	opened int
	now    time.Time
	got    []int    // the bytes each utterance had
	says   []string // what each is heard as
	asked  []string // what the model was asked
	longer time.Duration
}

func (g *longRig) advance(d time.Duration) { g.mu.Lock(); g.now = g.now.Add(d); g.mu.Unlock() }

func (g *longRig) state() (opened, utterances, asked int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.opened, len(g.got), len(g.asked)
}

func newLongRig(t *testing.T) *longRig {
	t.Helper()
	g := &longRig{mic: make(chan []int16), now: time.Now(), longer: 60 * time.Second}
	c := thinkingTurn(t)
	g.c = c
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go g.hear(conn)
		}
	}()
	if err := config.Set().Brain().Set(config.Brain{Mode: config.BrainDirect, STT: l.Addr().String(), TTS: "tts.invalid:1", LLM: "http://llm.invalid"}); err != nil {
		t.Fatal(err)
	}
	// The sound for a follow-up is real time to wait out, and this microphone is faster than real.
	if err := config.Set().Wake(0).FollowUpTone(config.ToneNone); err != nil {
		t.Fatal(err)
	}
	wasThink, wasBarred, wasChime := Think, longerBarred, wakeChime
	t.Cleanup(func() { Think, longerBarred, wakeChime = wasThink, wasBarred, wasChime })
	longerBarred = func() string { return "" }
	wakeChime = func(int, bool) {}
	Think = func(ctx context.Context, heard string) (string, error) {
		g.mu.Lock()
		g.asked = append(g.asked, heard)
		d := g.longer
		g.mu.Unlock()
		if d > 0 {
			AskLonger(ctx, Longer{Addon: "Meals", For: d})
		}
		return "", nil
	}
	c.now = func() time.Time { g.mu.Lock(); defer g.mu.Unlock(); return g.now }
	c.listen = func(string, time.Duration) (<-chan []int16, []int16, func()) {
		g.mu.Lock()
		g.opened++
		g.mu.Unlock()
		return g.mic, nil, func() {}
	}
	d := c.direct // the one every turn of its goes to (backendFor)
	c.be, c.saidAt = d, g.now
	t.Cleanup(func() {
		c.handle(event{kind: evCancel})
		streams.Wait()
		_ = d.Stop()
		d.answering.Wait() // it reads what the next test sets
	})
	return g
}

// hear is a speech-to-text server for one utterance.
func (g *longRig) hear(conn net.Conn) {
	defer conn.Close()
	r, bytes := bufio.NewReader(conn), 0
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var h struct {
			Type    string `json:"type"`
			Data    int64  `json:"data_length"`
			Payload int64  `json:"payload_length"`
		}
		_ = json.Unmarshal(line, &h)
		_, _ = io.CopyN(io.Discard, r, h.Data+h.Payload)
		bytes += int(h.Payload)
		if h.Type == "audio-stop" {
			g.mu.Lock()
			g.got = append(g.got, bytes)
			text := ""
			if n := len(g.got); n <= len(g.says) {
				text = g.says[n-1]
			}
			g.mu.Unlock()
			b, _ := json.Marshal(map[string]any{"type": "transcript", "data": map[string]string{"text": text}})
			_, _ = fmt.Fprintf(conn, "%s\n", b)
			return
		}
	}
}

// played is the open turn's answer having been said, an add-on having asked for longer listening of for d.
func (g *longRig) played(d time.Duration) {
	c := g.c
	c.handle(event{kind: evLonger, longer: &Longer{Addon: "Meals", For: d}})
	c.enter(phaseReplying)
	c.handle(event{kind: evPlayed})
}

// say puts sound into the microphone, the loop handling what comes of it.
func (g *longRig) say(t *testing.T, parts ...[]int16) {
	t.Helper()
	for _, f := range frames(parts...) {
		for sent := false; !sent; {
			select {
			case g.mic <- f:
				sent = true
			case e := <-g.c.events:
				g.c.handle(e)
			case fn := <-g.c.out:
				_ = fn()
			case <-time.After(5 * time.Second):
				t.Fatal("the microphone is not read")
			}
			if g.c.phase != phaseListening {
				return
			}
		}
	}
}

// run handles what the turn posts until ok.
func (g *longRig) run(t *testing.T, ok func() bool) {
	t.Helper()
	end := time.After(5 * time.Second)
	for !ok() {
		select {
		case e := <-g.c.events:
			g.c.handle(e)
		case fn := <-g.c.out:
			_ = fn()
		case <-time.After(5 * time.Millisecond):
		case <-end:
			t.Fatalf("not in time, phase %v", g.c.phase)
		}
	}
}

// "Next", with no wake word, half a minute after the answer: nothing of the quiet before it is sent, the
// sign is up until it is said, and it is answered like any request.
func TestLongerListeningHearsTheNextThing(t *testing.T) {
	g := newLongRig(t)
	g.says = []string{"next"}
	c := g.c
	g.played(60 * time.Second)
	if c.phase != phaseListening || c.longer == nil || c.shown.Longer != "Meals" || !c.shown.Until.Equal(g.now.Add(60*time.Second)) {
		t.Fatalf("after the answer: %v, %+v", c.phase, c.shown)
	}
	g.say(t, room(30*time.Second, 60))
	if _, n, _ := g.state(); n != 0 || c.phase != phaseListening || c.shown.Until.IsZero() {
		t.Fatalf("in the quiet: %d utterances, %v, until %v", n, c.phase, c.shown.Until)
	}
	d := c.be.(*direct)
	d.mu.Lock()
	kept := len(d.pcm)
	d.mu.Unlock()
	if kept != 0 {
		t.Errorf("%d bytes of the quiet given to the voice service's side", kept)
	}
	g.say(t, toneFor(400*time.Millisecond, 1500), room(3*time.Second, 60))
	g.run(t, func() bool { _, _, asked := g.state(); return asked == 1 })
	if g.asked[0] != "next" || !c.shown.Until.IsZero() {
		t.Errorf("asked %q, until %v", g.asked, c.shown.Until)
	}
	if got := g.got[0]; got < 2*samplesIn(time.Second) || got > 2*samplesIn(4*time.Second) {
		t.Errorf("%d bytes sent", got)
	}
}

// An announcement while it listens is the device's own voice, not somebody speaking: nothing of it is sent,
// the listening goes on, and what somebody says after it is heard.
func TestLongerListeningDoesNotHearTheDevice(t *testing.T) {
	// Put back once the rig, made after this, has stopped listening.
	was, wasClock := ownSound, clock
	t.Cleanup(func() { streams.Wait(); ownSound, clock = was, wasClock })
	g := newLongRig(t)
	g.says = []string{"next"}
	c := g.c
	var sounding atomic.Bool
	ownSound = sounding.Load
	now, mu := time.Now(), sync.Mutex{}
	clock = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	pass := func(d time.Duration) { mu.Lock(); defer mu.Unlock(); now = now.Add(d) }
	g.played(60 * time.Second)
	pass(5 * time.Second)
	g.say(t, room(5*time.Second, 60))
	sounding.Store(true)
	g.say(t, toneFor(3*time.Second, 4000), room(time.Second, 60))
	pass(490 * time.Millisecond)
	g.say(t, toneFor(400*time.Millisecond, 4000))
	sounding.Store(false)
	pass(20 * time.Millisecond)                                            // over half a second since it was first heard, not since it ended
	g.say(t, toneFor(400*time.Millisecond, 1500), room(2*time.Second, 60)) // its tail in the room
	if _, n, _ := g.state(); n != 0 || c.phase != phaseListening || c.longer == nil || c.longer.spoke {
		t.Fatalf("after an announcement: %d utterances, %v, %+v", n, c.phase, c.longer)
	}
	pass(5 * time.Second)
	g.say(t, room(2*time.Second, 60), toneFor(400*time.Millisecond, 1500), room(3*time.Second, 60))
	g.run(t, func() bool { _, _, asked := g.state(); return asked == 1 })
}

// The stop word in longer listening ends the listening and leaves the music and a video alone.
func TestTheStopWordInLongerListeningLeavesTheMusic(t *testing.T) {
	g := newLongRig(t)
	wasPlaying, wasPause, wasRunning, wasStop := musicPlaying, pauseMusic, videoRunning, stopVideo
	t.Cleanup(func() { musicPlaying, pauseMusic, videoRunning, stopVideo = wasPlaying, wasPause, wasRunning, wasStop })
	musicPlaying, videoRunning = func() bool { return true }, func() bool { return true }
	pauseMusic = func() { t.Error("the music was paused") }
	stopVideo = func() { t.Error("the video was stopped") }
	g.played(60 * time.Second)
	(&Voice{turn: g.c}).Interrupt()
	g.run(t, func() bool { return g.c.phase == phaseIdle })
}

// A clang is listened past, for the time that was left and with no second sound; "stop" ends it, unasked.
func TestLongerListeningGoesOnAndStops(t *testing.T) {
	g := newLongRig(t)
	g.says = []string{"", "Stop."}
	c := g.c
	chimes := 0
	wakeChime = func(int, bool) { chimes++ }
	g.played(60 * time.Second)
	until := c.shown.Until
	g.say(t, room(5*time.Second, 60), toneFor(300*time.Millisecond, 4000), room(3*time.Second, 60))
	g.run(t, func() bool { opened, _, _ := g.state(); return opened == 2 && c.phase == phaseListening })
	if !c.shown.Until.Equal(until) || c.shown.Longer != "Meals" || chimes != 1 {
		t.Errorf("after a clang: until %v, want %v; %d sounds", c.shown.Until, until, chimes)
	}
	g.say(t, room(5*time.Second, 60), toneFor(500*time.Millisecond, 1500), room(3*time.Second, 60))
	g.run(t, func() bool { return c.phase == phaseIdle })
	if c.pending != nil {
		t.Errorf("after stop: pending %+v", c.pending)
	}
	if opened, _, _ := g.state(); opened != 2 {
		t.Errorf("opened %d times", opened)
	}
}

// A thud that speech-to-text writes "Yeah." for, or a whole sentence, is listened past and never answered
// (a Show 8, 2026-12-24); the same words in a voice are.
func TestLongerListeningTakesAThudForNothing(t *testing.T) {
	for _, text := range []string{"Yeah.", "I'm going to take a look at it."} {
		g := newLongRig(t)
		g.says = []string{text, text}
		c := g.c
		g.played(60 * time.Second)
		until := c.shown.Until
		g.say(t, room(5*time.Second, 60), room(200*time.Millisecond, 1500), room(3*time.Second, 60))
		g.run(t, func() bool { opened, _, _ := g.state(); return opened == 2 && c.phase == phaseListening })
		if _, _, asked := g.state(); asked != 0 || !c.shown.Until.Equal(until) {
			t.Errorf("%q for a thud: asked %d times, until %v, want %v", text, asked, c.shown.Until, until)
		}
		g.say(t, room(5*time.Second, 60), toneFor(400*time.Millisecond, 1500), room(3*time.Second, 60))
		g.run(t, func() bool { _, _, asked := g.state(); return asked == 1 })
	}
}

// "Next" for as long as the recipe lasts: the five minutes are from the last thing heard, not the wake word.
func TestLongerListeningGoesOnWhileAsked(t *testing.T) {
	g := newLongRig(t)
	c := g.c
	for step := range 6 {
		g.advance(80 * time.Second) // eight minutes in all
		g.played(90 * time.Second)
		if c.phase != phaseListening || c.shown.Until.Sub(c.now()) != 90*time.Second {
			t.Fatalf("step %d: %v, until %v", step, c.phase, c.shown.Until)
		}
		c.think()
		c.handle(event{kind: evHeard, text: "next"})
	}
	c.handle(event{kind: evHeard, text: ""}) // nothing heard is nothing said
	g.advance(5 * time.Minute)
	g.played(90 * time.Second)
	if c.phase != phaseIdle {
		t.Error("listening five minutes after the last thing said")
	}
}

// It is a window, five minutes from the last thing said at the most, and nothing said ends it.
func TestLongerListeningHasItsLimits(t *testing.T) {
	g := newLongRig(t)
	c := g.c
	g.advance(4*time.Minute + 30*time.Second)
	g.played(90 * time.Second)
	if got := c.shown.Until.Sub(g.now); got != 30*time.Second {
		t.Fatalf("4:30 after the wake word: %v more", got)
	}
	c.handle(event{kind: evTimeout})
	if c.phase != phaseIdle || c.pending != nil {
		t.Fatalf("nothing said: %v, %+v", c.phase, c.pending)
	}

	g = newLongRig(t)
	g.advance(5*time.Minute - time.Second)
	g.played(90 * time.Second)
	if g.c.phase != phaseIdle {
		t.Error("listening past five minutes")
	}
}

// Ended with nobody having spoken, it asks nothing to be answered.
func TestLongerListeningUnansweredAsksNothing(t *testing.T) {
	for _, e := range []eventKind{evTimeout, evCancel} {
		g := newLongRig(t)
		g.played(60 * time.Second)
		for len(g.c.out) > 0 {
			_ = (<-g.c.out)()
		}
		g.c.handle(event{kind: e})
		if g.c.phase != phaseIdle {
			t.Fatalf("%v: %v", e, g.c.phase)
		}
		for len(g.c.out) > 0 {
			_ = (<-g.c.out)()
		}
		g.c.direct.answering.Wait()
		if _, n, _ := g.state(); n != 0 {
			t.Errorf("%v: %d utterances", e, n)
		}
	}
}

// The wake word opens a turn of its own over it, as over an answer, and over no other listening.
func TestTheWakeWordTakesLongerListeningOver(t *testing.T) {
	g := newLongRig(t)
	c := g.c
	v := &Voice{turn: c}
	g.played(60 * time.Second)
	if v.Listening() || !v.Interruptible() {
		t.Errorf("waiting: listening %v, interruptible %v", v.Listening(), v.Interruptible())
	}
	c.handle(event{kind: evStart, woke: true})
	if c.phase != phaseIdle || c.pending == nil || !c.pending.woke || c.pending.longer != nil {
		t.Fatalf("the wake word: %v, pending %+v", c.phase, c.pending)
	}
	c.handle(event{kind: evPending})
	if c.phase != phaseListening || c.longer != nil || c.shown.Longer != "" {
		t.Fatalf("its turn: %v, longer %+v, shown %+v", c.phase, c.longer, c.shown)
	}
	if !v.Listening() || v.Interruptible() {
		t.Errorf("its turn: listening %v, interruptible %v", v.Listening(), v.Interruptible())
	}
	c.handle(event{kind: evStart, woke: true})
	if c.phase != phaseListening {
		t.Errorf("the word again: %v", c.phase)
	}
}

// Quiet hours, Do not disturb, a call and the rest keep it from opening, and end it.
func TestLongerListeningIsBarred(t *testing.T) {
	g := newLongRig(t)
	why := "a call"
	longerBarred = func() string { return why }
	g.played(60 * time.Second)
	if g.c.phase != phaseIdle {
		t.Fatal("opened in a call")
	}
	g = newLongRig(t)
	why = ""
	longerBarred = func() string { return why }
	g.played(60 * time.Second)
	if g.c.phase != phaseListening {
		t.Fatal("not opened")
	}
	why = "a call"
	g.c.handle(event{kind: evWatch})
	if g.c.phase != phaseIdle {
		t.Error("still listening in a call")
	}
}

// The real bars, but the ones needing a call or a ring.
func TestWhatBarsLongerListening(t *testing.T) {
	thinkingTurn(t)
	if why := longerBarred(); why != "" {
		t.Fatalf("barred by %q at first", why)
	}
	if err := config.Set().Home().DoNotDisturb(true); err != nil {
		t.Fatal(err)
	}
	if longerBarred() == "" {
		t.Error("not barred by Do not disturb")
	}
	if err := config.Set().Home().DoNotDisturb(false); err != nil {
		t.Fatal(err)
	}
	was := screenTaken.Load()
	t.Cleanup(func() { screenTaken.Store(was) })
	SetScreenTaken(func() bool { return true })
	if longerBarred() == "" {
		t.Error("not barred by an add-on that draws the whole screen")
	}
}

// Home Assistant's pipeline has none of it, and "thank you" to the answer ends the conversation.
func TestLongerListeningIsNotForEveryTurn(t *testing.T) {
	g := newLongRig(t)
	g.c.be = g.c.ha
	g.played(60 * time.Second)
	if g.c.phase != phaseIdle {
		t.Error("opened on Home Assistant's pipeline")
	}
	g = newLongRig(t)
	g.c.closing, g.c.closingExact = true, true
	g.played(60 * time.Second)
	if g.c.phase != phaseIdle {
		t.Error("opened after thank you")
	}
}

func TestLongerOver(t *testing.T) {
	for text, want := range map[string]bool{"Stop.": true, "Thank you.": true, "That's all.": true, "para": true,
		"next": false, "Thanks, next.": false, "stop the timer": false, "off": true, "": false} {
		if got := longerOver(text); got != want {
			t.Errorf("longerOver(%q) = %v", text, got)
		}
	}
}

// In realtime voice an add-on's quick answer asks for it, a late one does not, and the session's own end
// is known.
func TestLongerListeningInRealtime(t *testing.T) {
	g := newRTRig(t)
	g.gate.addon = func(ctx context.Context) (string, bool) {
		AskLonger(ctx, Longer{Addon: "Cam", For: 20 * time.Second})
		return "Step 2.", false
	}
	if g.r.remaining() != 0 {
		t.Error("time left with no session")
	}
	_ = g.r.Start("")
	s := g.waitDial(t)
	s.events <- realtime.Event{Kind: realtime.Call, CallID: "c", Name: "addon_cam_look", Args: `{}`}
	for _, e := range g.waitPosted(t, evLonger) {
		if e.kind == evLonger && (e.longer == nil || e.longer.Addon != "Cam" || e.longer.For != 20*time.Second) {
			t.Errorf("asked %+v", e.longer)
		}
	}
	if left := g.r.remaining(); left <= 4*time.Minute || left > realtimeTurn {
		t.Errorf("%v left", left)
	}

	g = newRTRig(t)
	at := time.Now()
	var mu sync.Mutex
	g.r.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return at }
	ran := make(chan struct{})
	g.gate.addon = func(ctx context.Context) (string, bool) {
		mu.Lock()
		at = at.Add(haToolWait + time.Second)
		mu.Unlock()
		AskLonger(ctx, Longer{Addon: "Cam", For: 20 * time.Second})
		close(ran)
		return "Step 2.", false
	}
	_ = g.r.Start("")
	s = g.waitDial(t)
	s.events <- realtime.Event{Kind: realtime.Call, CallID: "c", Name: "addon_cam_look", Args: `{}`}
	<-ran
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, e := range g.posted {
		if e.kind == evLonger {
			t.Error("a late answer opened longer listening")
		}
	}
}

// Through a whole realtime conversation: the open session is kept, told of nothing while nobody speaks,
// and given the turn and its sound once somebody does.
func TestLongerListeningKeepsTheRealtimeSession(t *testing.T) {
	g := newLongRig(t)
	rt := newRTRig(t)
	if err := config.Set().Wake(0).Realtime(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).FollowUpTone(config.ToneNone); err != nil {
		t.Fatal(err)
	}
	c := g.c
	c.realtime, c.be = rt.r, rt.r
	_ = rt.r.Start("")
	s := rt.waitDial(t)
	waitUntilT(t, func() bool { return rt.r.remaining() > 0 })
	counts := func() (started, audio, ended int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.started, s.audio, s.ended
	}
	began, _, _ := counts()
	g.played(60 * time.Second)
	if c.phase != phaseListening || c.longer == nil {
		t.Fatalf("after the answer: %v", c.phase)
	}
	g.say(t, room(20*time.Second, 60))
	if started, audio, _ := counts(); started != began || audio != 0 {
		t.Errorf("in the quiet: %d more turns, %d samples", started-began, audio)
	}
	g.say(t, toneFor(400*time.Millisecond, 1500), room(3*time.Second, 60))
	g.run(t, func() bool { _, _, ended := counts(); return ended == 1 })
	if started, audio, _ := counts(); started != began+1 || audio < samplesIn(time.Second) {
		t.Errorf("spoken to: %d more turns, %d samples", started-began, audio)
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.sess) != 1 {
		t.Errorf("%d sessions", len(rt.sess))
	}
}
