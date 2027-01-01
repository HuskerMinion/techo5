package voice

import (
	"bytes"
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
)

// stretch is stretches of audio one after another, each so many milliseconds at a level.
func stretch(parts ...[2]int) []int16 {
	var out []int16
	for _, s := range parts {
		out = append(out, filledSamples(samplesIn(time.Duration(s[0])*time.Millisecond), int16(s[1]))...)
	}
	return out
}

// inFrames is audio as the microphones hand it on.
func inFrames(audio []int16) [][]int16 {
	var out [][]int16
	for ; len(audio) >= mic.FrameSamples; audio = audio[mic.FrameSamples:] {
		out = append(out, audio[:mic.FrameSamples])
	}
	return out
}

func handedOn(audio []int16) chan []int16 {
	frames := inFrames(audio)
	ch := make(chan []int16, len(frames))
	for _, f := range frames {
		ch <- f
	}
	return ch
}

// Somebody who ran straight on is told from somebody who paused, with the short stops and soft sounds speech
// has in it, and as soon as it can be. Where there is no telling it is no: nothing changes for them.
func TestWhoRanStraightOn(t *testing.T) {
	word := stretch([2]int{500, 1500})
	for _, l := range []struct {
		name  string
		room  int
		word  []int16 // up to when it was heard
		after []int16
		want  after
		took  int // milliseconds listened to
		at    int // milliseconds from when it was heard to where the pause began
	}{
		{"straight on", 80, word, stretch([2]int{400, 1200}), ranOn, 120, 0},
		{"a pause", 80, word, stretch([2]int{1500, 80}), paused, 120, 0},
		{"a pause already", 80, stretch([2]int{300, 1500}, [2]int{200, 80}), stretch([2]int{400, 80}), paused, 0, -200},
		{"a pause begun", 80, stretch([2]int{400, 1500}, [2]int{80, 80}), stretch([2]int{400, 80}), paused, 40, -80},
		{"heard before the word was over", 80, word, stretch([2]int{80, 1500}, [2]int{900, 80}), paused, 200, 80},
		{"a word's end little louder than the room", 300, stretch([2]int{300, 3000}, [2]int{160, 700}, [2]int{100, 300}), stretch([2]int{900, 300}), paused, 20, -100},
		{"talking again by then", 80, stretch([2]int{300, 1500}, [2]int{140, 80}, [2]int{60, 1200}), stretch([2]int{400, 1200}), ranOn, 0, 0},
		{"a knock after a pause", 80, stretch([2]int{300, 1500}, [2]int{160, 80}, [2]int{20, 1200}), stretch([2]int{400, 80}), paused, 0, -180},
		{"the stop in a t", 80, word, stretch([2]int{40, 1200}, [2]int{80, 80}, [2]int{300, 1200}), ranOn, 140, 0},
		{"a soft sh", 80, word, stretch([2]int{160, 400}, [2]int{300, 1200}), ranOn, 120, 0},
		{"a pause as late as one can be", 80, word, stretch([2]int{100, 1500}, [2]int{900, 80}), paused, 220, 100},
		{"microphones just started", 0, word, stretch([2]int{400, 1200}), untold, 120, 0},
		{"nothing heard at all", 0, stretch([2]int{500, 0}), stretch([2]int{400, 0}), untold, 120, 0},
		{"stop", 80, word, stretch([2]int{200, 1200}, [2]int{900, 80}), ranOn, 120, 0},
		{"a room as loud as the speaker", 1000, word, stretch([2]int{900, 1000}), untold, 120, 0},
		{"nothing but the room", 80, stretch([2]int{500, 80}), stretch([2]int{400, 80}), untold, 120, 0},
	} {
		ch := handedOn(l.after)
		all := len(ch)
		heard := append(stretch([2]int{1500, l.room}), l.word...)
		got, began := afterTheWord(context.Background(), heard, ch)
		took := (all - len(ch)) * 1000 * mic.FrameSamples / mic.Rate
		if got != l.want || took != l.took {
			t.Errorf("%s: %v after %d ms, want %v after %d", l.name, got, took, l.want, l.took)
		}
		if at := (began - len(heard)) * 1000 / mic.Rate; got == paused && at != l.at {
			t.Errorf("%s: a pause %d ms after it was heard, want %d", l.name, at, l.at)
		}
	}
}

// humming is stretch with a sound in it: every other sample the other way round.
func humming(parts ...[2]int) []int16 {
	out := stretch(parts...)
	for i := 1; i < len(out); i += 2 {
		out[i] = -out[i]
	}
	return out
}

// A request that was over before Home Assistant heard the word is told from a word on its own, and from
// talking that says nothing of where the word was.
func TestARequestOverBeforeTheWordWasHeard(t *testing.T) {
	sentence := [][2]int{{340, 1500}, {20, 100}, {700, 1200}}
	for _, l := range []struct {
		name  string
		parts [][2]int
		reach int // milliseconds, 0 for not said already
	}{
		{"over half a second before", append([][2]int{{1400, 80}}, append(slices.Clone(sentence), [2]int{540, 80})...), 1260},
		{"over just before", append([][2]int{{1800, 80}}, append(slices.Clone(sentence), [2]int{140, 80})...), 0},
		{"still talking", append([][2]int{{1900, 80}}, sentence...), 0},
		{"the word alone, heard late", [][2]int{{2000, 80}, {500, 1500}, {500, 80}}, 0},
		{"a long word, heard late", [][2]int{{1700, 80}, {960, 1500}, {400, 80}}, 0},
		{"a pause after the word", [][2]int{{860, 80}, {500, 1500}, {140, 80}, {1000, 1200}, {500, 80}}, 1520},
		{"a dip in the request after a pause", [][2]int{{860, 80}, {500, 1500}, {140, 80}, {400, 1200}, {20, 80}, {580, 1200}, {500, 80}}, 1520},
		{"a pause in the request", [][2]int{{500, 80}, {900, 1500}, {140, 80}, {1000, 1200}, {460, 80}}, 0},
		{"two pauses", [][2]int{{400, 80}, {400, 1500}, {140, 80}, {300, 1200}, {140, 80}, {1100, 1200}, {500, 80}}, 0},
		{"something said well before", [][2]int{{200, 80}, {300, 1200}, {600, 80}, {340, 1500}, {20, 100}, {700, 1200}, {540, 80}}, 1260},
		{"a stop at the start of talking all along", [][2]int{{20, 80}, {2480, 1200}, {500, 80}}, 0},
		{"talking, a pause and the word", [][2]int{{500, 80}, {1200, 1200}, {300, 80}, {500, 1500}, {400, 80}}, 0},
		{"talking all along", [][2]int{{2500, 1200}, {500, 80}}, 0},
		{"a room as loud as the speaker", [][2]int{{1400, 1000}, {1060, 1200}, {540, 1000}}, 0},
		{"nothing at all", nil, 0},
	} {
		reach, said := saidAlready(humming(l.parts...))
		if said != (l.reach > 0) || reach != time.Duration(l.reach)*time.Millisecond {
			t.Errorf("%s: said %v, %v before, want %d ms", l.name, said, reach, l.reach)
		}
	}
}

// "Alexa, what time is it?" as a Dot 5 heard it, which Home Assistant took a second longer than usual to hear
// the word in: sent from before "what", and not from the deeper stop before "time".
func TestALateWordAsMeasured(t *testing.T) {
	heard := asMeasured(
		[]int{
			47, 52, 42, 48, 46, 39, 40, 39, 44, 42, 35, 45, 38, 42, 37, 33, 48, 50, 53, 65,
			52, 116, 182, 193, 155, 298, 415, 456, 388, 230, 109, 51, 75, 82, 110, 114, 94, 63, 240, 271,
			290, 218, 195, 239, 291, 241, 141, 82, 56, 62, 118, 121, 160, 280, 381, 314, 376, 358, 269, 293,
			296, 283, 241, 186, 156, 139, 112, 88, 111, 129, 130, 134, 89, 56, 44, 30, 46, 52, 39, 52,
			57, 47, 58, 36, 41, 35, 38, 39, 35, 40, 61, 44, 50, 32, 46, 53, 31, 31, 28, 50,
		},
		[]int{
			13, 12, 14, 12, 13, 13, 13, 13, 13, 13, 13, 12, 12, 12, 14, 13, 15, 14, 13, 15,
			19, 28, 47, 47, 42, 80, 116, 113, 99, 65, 32, 18, 48, 50, 152, 190, 148, 65, 47, 68,
			59, 43, 42, 62, 80, 68, 33, 19, 15, 32, 128, 73, 76, 73, 84, 72, 84, 59, 38, 34,
			28, 31, 35, 49, 36, 33, 68, 92, 51, 37, 31, 30, 26, 23, 23, 18, 14, 13, 14, 14,
			12, 13, 12, 12, 13, 13, 14, 14, 13, 15, 13, 15, 15, 14, 14, 14, 13, 13, 14, 15,
		})
	if reach, said := saidAlready(heard); !said || reach != 1260*time.Millisecond {
		t.Errorf("said %v, %v before, want 1.26s", said, reach)
	}
}

// A rumble hides the dip after the word from its loudness, and a later stop is not taken for it.
func TestALateWordOverARumble(t *testing.T) {
	var whole, steps []int
	add := func(ms, level, edges int) {
		for range ms / 20 {
			whole, steps = append(whole, level), append(steps, edges)
		}
	}
	add(1400, 40, 13) // the room
	add(340, 250, 60) // the word
	add(20, 90, 15)
	add(180, 250, 60)
	add(20, 40, 14) // a "t"
	add(500, 250, 60)
	add(540, 40, 13)
	if reach, said := saidAlready(asMeasured(whole, steps)); !said || reach != 1260*time.Millisecond {
		t.Errorf("said %v, %v before, want 1.26s", said, reach)
	}
}

// It is sent from after the word, on a run of its own, with nothing more waited for.
func TestARequestOverBeforeTheWordWasHeardIsSent(t *testing.T) {
	r := newWakeRig(t, "Home Assistant 2026.12.1")
	if err := config.Set().OnHA().Stream(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
		t.Fatal(err)
	}
	r.ring = humming([2]int{1400, 80}, [2]int{340, 1500}, [2]int{20, 100}, [2]int{700, 1200}, [2]int{540, 80})
	r.handle(event{kind: evWatch})
	r.handle(event{kind: evWakeStart})
	r.handle(event{kind: evWakeEnd})
	r.decidedAfterWord()
	if r.pending == nil || !r.pending.ranOn || r.pending.reach != 1260*time.Millisecond {
		t.Fatalf("not sent from its start: %+v", r.pending)
	}
}

// Microphones that stopped, or a wait that is over, hold nothing up.
func TestWhoRanOnIsNotWaitedForWithoutMicrophones(t *testing.T) {
	word := stretch([2]int{1500, 80}, [2]int{500, 1500})
	closed := make(chan []int16)
	close(closed)
	over, cancel := context.WithCancel(context.Background())
	cancel()
	for _, l := range []struct {
		name string
		ctx  context.Context
		ch   chan []int16
	}{{"no frames", context.Background(), make(chan []int16)}, {"stopped", context.Background(), closed}, {"over", over, make(chan []int16)}} {
		for _, heard := range [][]int16{word, nil} {
			if got, _ := afterTheWord(l.ctx, heard, l.ch); got != untold {
				t.Errorf("%s: taken for %v", l.name, got)
			}
		}
	}
}

// streamedWake is a rig whose streaming run has just heard the word, with what the microphones heard around
// it, and no wake sound unless a tone is given.
func streamedWake(t *testing.T, after []int16, tone config.Tone) *wakeRig {
	t.Helper()
	r := newWakeRig(t, "Home Assistant 2026.12.1")
	if err := config.Set().OnHA().Stream(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).Tone(tone); err != nil {
		t.Fatal(err)
	}
	r.ring = stretch([2]int{1500, 80}, [2]int{500, 1500})
	r.live = inFrames(after)
	r.handle(event{kind: evWatch})
	r.handle(event{kind: evWakeStart})
	r.handle(event{kind: evWakeEnd})
	return r
}

// decidedAfterWord is the answer on whether they ran on, put to the conversation.
func (r *wakeRig) decidedAfterWord() {
	r.t.Helper()
	r.handle(next(r.t, r.conversation, evAfterWord))
}

// A request run straight on from the word is sent from its start, on a run of its own once the one that heard
// the word has closed, however that one ends, and with no wake word phrase: Home Assistant would refuse it.
func TestARequestRunStraightOnIsSentFromItsStart(t *testing.T) {
	r := streamedWake(t, stretch([2]int{400, 1200}), config.ToneNone)
	if r.phase != phaseIdle || !r.waitingLook {
		t.Fatalf("while it listens: phase %s, shown %v", r.phase, r.waitingLook)
	}
	r.decidedAfterWord()
	if r.pending == nil || len(r.plainStarts) != 0 || !r.waitingLook {
		t.Fatalf("the turn did not wait for the run to close: %+v, shown %v", r.pending, r.waitingLook)
	}
	r.mu.Lock()
	r.at = r.at.Add(200 * time.Millisecond) // the run took that long, and was heard through
	r.ring = append(r.ring, stretch([2]int{200, 1200})...)
	r.live = taggedFrames(2, 400)
	r.mu.Unlock()
	r.handle(event{kind: evError, code: errNoText})
	r.handle(event{kind: evRunEnd})
	r.drain()
	if r.phase != phaseListening || !r.woke || !slices.Equal(r.plainStarts, []string{""}) || r.stops != 1 {
		t.Fatalf("phase %s, woke %v, starts %q, stops %d", r.phase, r.woke, r.plainStarts, r.stops)
	}
	want := pcm(stretch([2]int{300, 1500}, [2]int{200, 1200}, [2]int{40, 400}))
	if !bytes.Equal(r.data2, want) {
		t.Errorf("sent %d bytes, want %d", len(r.data2), len(want))
	}
}

// Somebody who paused has the request sent from the pause, on a run of its own: the end of the word and the
// quiet after it, sent to the run there is, was taken for the whole request (#1472). Where there is no telling,
// and with a wake sound, the turn opens on the run there is.
func TestARequestAfterAPauseIsSentFromThePause(t *testing.T) {
	r := streamedWake(t, stretch([2]int{60, 1500}, [2]int{400, 80}), config.ToneNone)
	r.decidedAfterWord()
	if r.pending == nil || !r.pending.ranOn || r.pending.reach != -60*time.Millisecond {
		t.Fatalf("after a pause: %+v", r.pending)
	}
	r.mu.Lock()
	r.at = r.at.Add(300 * time.Millisecond)
	r.ring = append(r.ring, stretch([2]int{60, 1500}, [2]int{240, 80})...)
	r.live = taggedFrames(2, 400)
	r.mu.Unlock()
	r.handle(event{kind: evError, code: errNoText})
	r.handle(event{kind: evRunEnd})
	r.drain()
	if r.phase != phaseListening || !slices.Equal(r.plainStarts, []string{""}) || r.stops != 1 {
		t.Fatalf("phase %s, starts %q, stops %d", r.phase, r.plainStarts, r.stops)
	}
	if want := pcm(stretch([2]int{240, 80}, [2]int{40, 400})); !bytes.Equal(r.data2, want) {
		t.Errorf("sent %d bytes, want %d: the pause and what follows", len(r.data2), len(want))
	}

	kept := func(name string, r *wakeRig) {
		t.Helper()
		r.drain()
		if r.phase != phaseListening || !r.woke || r.deciding != nil || len(r.plainStarts) != 0 || r.stops != 0 || r.pending != nil {
			t.Errorf("%s: phase %s, starts %q, stops %d, pending %+v", name, r.phase, r.plainStarts, r.stops, r.pending)
		}
	}
	r = streamedWake(t, stretch([2]int{400, 1450}), config.ToneNone)
	r.handle(event{kind: evAfterWord, gen: r.decided}) // no telling
	kept("no telling", r)
	kept("a wake sound", streamedWake(t, stretch([2]int{400, 1200}), config.ToneHA))
}

// The word goes on being sent to Home Assistant while it is listened for, so a pause loses nothing.
func TestTheRunIsSentTheAudioUntilItIsKnown(t *testing.T) {
	r := streamedWake(t, nil, config.ToneNone)
	w := r.deciding.w
	stopped := false
	stop := w.stop
	w.stop = func() { stopped = true; stop() }
	if r.watch != nil || stopped {
		t.Fatal("the audio stopped as the word was heard")
	}
	r.decidedAfterWord()
	if !stopped {
		t.Error("the audio goes on beside the turn's own")
	}
}

// What else happens in that moment: the run's own events open the turn on it, as they found one before; the
// device's own engine hearing the same word changes nothing; a cancel, a cut microphone and a button end it.
func TestWhatComesWhileTheWordsEndIsListenedFor(t *testing.T) {
	check := func(name string, r *wakeRig, phase phase, stops int) {
		t.Helper()
		r.drain()
		if r.phase != phase || r.deciding != nil || r.stops != stops {
			t.Errorf("%s: phase %s, deciding %v, stops %d, want %s and %d", name, r.phase, r.deciding != nil, r.stops, phase, stops)
		}
	}
	talking := stretch([2]int{400, 1200})

	r := streamedWake(t, talking, config.ToneNone)
	r.handle(event{kind: evSTTStart})
	if r.deciding == nil {
		t.Error("speech-to-text starting ended the wait")
	}
	r.handle(event{kind: evHeard, text: "turn the light on"})
	check("heard", r, phaseThinking, 0)
	r.handle(event{kind: evAfterWord, gen: r.decided, answer: true})
	check("an answer too late", r, phaseThinking, 0)

	// With a wake sound the turn was open already: an error ends both the same way.
	r = streamedWake(t, talking, config.ToneHA)
	r.handle(event{kind: evError, code: errNoText})
	check("an error, with a wake sound", r, phaseIdle, 1)
	r = streamedWake(t, talking, config.ToneNone)
	r.handle(event{kind: evError, code: errNoText})
	check("an error", r, phaseIdle, 1)
	if r.pending != nil || r.waitingLook {
		t.Error("an error left the ring or a turn waiting")
	}

	r = streamedWake(t, talking, config.ToneNone)
	r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
	if r.deciding == nil || r.pending != nil {
		t.Error("the device's own wake for the same word took over")
	}
	r.decidedAfterWord()
	if r.pending == nil || !r.pending.ranOn {
		t.Errorf("after both heard it: %+v", r.pending)
	}

	r = streamedWake(t, talking, config.ToneNone)
	r.handle(event{kind: evCancel})
	check("a cancel", r, phaseIdle, 1)
	if r.waitingLook {
		t.Error("a cancel left the ring lit")
	}

	r = streamedWake(t, talking, config.ToneNone)
	answer := next(t, r.conversation, evAfterWord)
	r.mu.Lock()
	r.busyMic = true
	r.mu.Unlock()
	r.handle(answer)
	check("a cut microphone", r, phaseIdle, 1)
	if r.pending != nil || r.waitingLook {
		t.Error("a cut microphone left the ring or a turn waiting")
	}

	r = streamedWake(t, talking, config.ToneNone)
	r.handle(event{kind: evStart, slot: 0, at: r.at})
	if r.deciding != nil || r.pending == nil || r.pending.ranOn || r.pending.woke {
		t.Errorf("a button: %+v", r.pending)
	}
}

// While the run that heard the word closes, the device's own engine hearing it too does not take the turn's
// start away, and a run slow to close cannot end or answer the turn that gave up waiting for it.
func TestATurnWaitingForTheRunToCloseKeepsItsStart(t *testing.T) {
	r := streamedWake(t, stretch([2]int{400, 1200}), config.ToneNone)
	r.decidedAfterWord()
	r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
	if r.pending == nil || !r.pending.ranOn || !r.pending.afterWatch {
		t.Fatalf("the device's own wake took its place: %+v", r.pending)
	}
	r.handle(event{kind: evPending})
	r.drain()
	if r.phase != phaseListening || !slices.Equal(r.plainStarts, []string{""}) {
		t.Fatalf("waited long enough: phase %s, starts %q", r.phase, r.plainStarts)
	}
	r.handle(event{kind: evHeard, text: "the light on"})
	r.handle(event{kind: evError, code: errNoText})
	r.handle(event{kind: evRunEnd})
	if r.phase != phaseListening {
		t.Fatalf("the old run's last words ended the turn: phase %s", r.phase)
	}
	r.handle(event{kind: evRunStart})
	r.handle(event{kind: evHeard, text: "turn the light on"})
	if r.phase != phaseThinking {
		t.Errorf("its own run: phase %s", r.phase)
	}

	r = streamedWake(t, stretch([2]int{400, 1200}), config.ToneNone)
	r.decidedAfterWord()
	r.handle(event{kind: evStart, slot: 0, at: r.at})
	if r.pending == nil || r.pending.ranOn {
		t.Errorf("a button did not take over: %+v", r.pending)
	}
}

// A run that ends before it is known opens no turn, and an error with the microphones cut is not a failure to
// sound for.
func TestARunThatEndsWhileTheWordsEndIsListenedFor(t *testing.T) {
	r := streamedWake(t, stretch([2]int{400, 1200}), config.ToneNone)
	before := r.turn
	r.handle(event{kind: evRunEnd})
	r.drain()
	if r.phase != phaseIdle || r.turn != before || r.stops != 0 || r.waitingLook {
		t.Errorf("phase %s, a turn %v, stops %d, ring %v", r.phase, r.turn != before, r.stops, r.waitingLook)
	}

	r = streamedWake(t, stretch([2]int{400, 1200}), config.ToneNone)
	r.mu.Lock()
	r.busyMic = true
	r.mu.Unlock()
	r.handle(event{kind: evError, code: "stt-provider-missing"})
	if r.phase != phaseIdle || !r.draining || r.waitingLook {
		t.Errorf("phase %s, still closing %v, ring %v", r.phase, r.draining, r.waitingLook)
	}
}

// asMeasured is audio with the loudness measured every 20 ms on an Echo Dot 5th gen, whole and without the
// room's rumble (edges).
func asMeasured(whole, edges []int) []int16 {
	var out []int16
	for i, l := range whole {
		step := float64(edges[i]) / 2
		low := math.Sqrt(max(float64(l*l)-step*step, 0))
		for at := range mic.FrameSamples {
			if at%2 == 1 {
				step = -math.Abs(step)
			} else {
				step = math.Abs(step)
			}
			out = append(out, int16(math.Round(low+step)))
		}
	}
	return out
}

// The request is sent from the dip before it, without the end of the word: "Alexa, what time is it" in one
// breath came out as "So what time is it". Where the word runs into it with no dip, it is sent the longer way.
func TestARequestIsSentFromTheDipBeforeIt(t *testing.T) {
	room := stretch([2]int{20, 0})
	for range 70 {
		room = append(room, asMeasured([]int{38}, []int{13})...)
	}
	for range 15 { // the word
		room = append(room, asMeasured([]int{250}, []int{60})...)
	}
	for _, l := range []struct {
		name         string
		whole, edges []int // up to when the word was heard
		want         time.Duration
	}{
		{"a dip", []int{206, 226, 237, 182, 202, 169, 178, 175, 178, 114, 81, 48, 38},
			[]int{48, 55, 70, 54, 45, 44, 49, 58, 51, 28, 18, 15, 12}, 60 * time.Millisecond},
		{"one the rumble hides", []int{314, 365, 252, 195, 197, 270, 407, 222, 94, 64, 55, 51},
			[]int{70, 69, 56, 42, 44, 62, 98, 55, 25, 17, 15, 15}, 60 * time.Millisecond},
		{"over as it is heard", []int{227, 196, 169, 146, 153, 191, 203, 134, 71},
			[]int{55, 46, 41, 31, 37, 51, 48, 37, 22}, 20 * time.Millisecond},
		{"none", []int{95, 74, 189, 324, 379, 346, 306, 307, 236, 202, 179, 132, 158, 214, 358, 421},
			[]int{99, 60, 81, 87, 82, 81, 82, 62, 53, 40, 26, 29, 35, 66, 99, 85}, ranOnReach},
	} {
		if got := requestReach(append(slices.Clone(room), asMeasured(l.whole, l.edges)...)); got != l.want {
			t.Errorf("%s: sent from %v before, want %v", l.name, got, l.want)
		}
	}
	if got := requestReach(nil); got != ranOnReach {
		t.Errorf("nothing heard: %v", got)
	}
}

// A word Home Assistant's own check turns down is not answered, however far the request run straight on from it
// has come: still listened for, waiting for the check, or waiting for the run to close.
func TestAWordTurnedDownIsNotAnsweredOnARunOfItsOwn(t *testing.T) {
	talking := stretch([2]int{400, 1200})
	quiet := func(name string, r *wakeRig) {
		t.Helper()
		r.handle(event{kind: evWakeRejected})
		r.handle(event{kind: evSTTStart})
		r.handle(event{kind: evRunEnd})
		r.drain()
		if r.phase != phaseIdle || r.pending != nil || r.deciding != nil || len(r.plainStarts) != 0 || r.waitingLook || r.holding {
			t.Errorf("%s: phase %s, pending %+v, starts %q, ring %v, music held %v",
				name, r.phase, r.pending, r.plainStarts, r.waitingLook, r.holding)
		}
	}
	quiet("while it listens", streamedWake(t, talking, config.ToneNone))

	r := streamedWake(t, talking, config.ToneNone)
	r.decidedAfterWord()
	quiet("while the run closes", r)

	r = streamedWake(t, talking, config.ToneNone)
	r.wakeWordAudio.Store(true)
	r.decidedAfterWord()
	r.drain()
	if r.deciding == nil || r.pending != nil || r.stops != 0 {
		t.Fatalf("the run was stopped before its word was checked: pending %+v, stops %d", r.pending, r.stops)
	}
	quiet("while the word is checked", r)
}

// A word that passes the check has its request sent from the start, whichever of the two is known first.
func TestAWordThatPassesIsSentFromItsStart(t *testing.T) {
	for _, first := range []bool{true, false} {
		r := streamedWake(t, stretch([2]int{400, 1200}), config.ToneNone)
		r.wakeWordAudio.Store(true)
		if first {
			r.handle(event{kind: evSTTStart})
		}
		r.decidedAfterWord()
		if !first {
			r.handle(event{kind: evSTTStart})
		}
		r.drain()
		if r.pending == nil || !r.pending.ranOn || r.pending.reach == 0 || r.stops != 1 {
			t.Fatalf("checked first %v: pending %+v, stops %d", first, r.pending, r.stops)
		}
		r.handle(event{kind: evRunEnd})
		r.drain()
		if r.phase != phaseListening || !slices.Equal(r.plainStarts, []string{""}) {
			t.Errorf("checked first %v: phase %s, starts %q", first, r.phase, r.plainStarts)
		}
	}
}

// Music is down from the word on, and comes back up when no turn opens.
func TestMusicIsDownFromTheWordOn(t *testing.T) {
	talking := stretch([2]int{400, 1200})
	r := streamedWake(t, talking, config.ToneNone)
	if !r.holding {
		t.Error("full volume while the request begins")
	}
	r.decidedAfterWord()
	if !r.holding {
		t.Error("full volume while the run closes")
	}
	r.handle(event{kind: evRunEnd})
	if r.phase != phaseListening || !r.holding {
		t.Errorf("phase %s, held %v", r.phase, r.holding)
	}
	r.drain()

	for name, e := range map[string]event{"a cancel": {kind: evCancel}, "the run ended": {kind: evRunEnd}, "an error": {kind: evError, code: errNoText}} {
		r := streamedWake(t, talking, config.ToneNone)
		r.handle(e)
		if r.holding {
			t.Errorf("%s left the music down", name)
		}
		r.drain()
	}
}
