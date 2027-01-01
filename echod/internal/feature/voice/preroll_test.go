package voice

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/endpoint"
)

// sink is a backend that keeps the audio it is sent.
type sink struct {
	samples int
	first   []byte
}

func (s *sink) Ready() bool        { return true }
func (s *sink) Start(string) error { return nil }
func (s *sink) End() error         { return nil }
func (s *sink) Stop() error        { return nil }
func (s *sink) Name() string       { return "sink" }
func (s *sink) Audio(f []byte) error {
	if s.first == nil {
		s.first = f
	}
	s.samples += len(f) / 2
	return nil
}

// run pumps pre and then frames through a turn on slot 0 and reports what the backend was sent and
// whether the device decided the speaker had finished.
func run(t *testing.T, tone config.Tone, cancel bool, pre []int16, frames ...[]int16) (be *sink, ended bool) {
	t.Helper()
	return runWith(t, tone, cancel, -1, pre, frames...)
}

// runWith is run for a turn whose wake sound played chimed before the end of its history (#727),
// negative for one that chimes as it opens.
func runWith(t *testing.T, tone config.Tone, cancel bool, chimed time.Duration, pre []int16, frames ...[]int16) (be *sink, ended bool) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).Tone(tone); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Microphone().Cancel(cancel); err != nil {
		t.Fatal(err)
	}
	c := &conversation{source: mic.New(), out: make(chan func() error, 1024), events: make(chan event, 64)}
	be = &sink{}
	ch := make(chan []int16, len(frames))
	for _, f := range frames {
		ch <- f
	}
	close(ch)
	c.pump(context.Background(), be, 0, false, false, holdsForTone(0, false), "turn", chimed, 0, pre, ch)
	for len(c.out) > 0 {
		_ = (<-c.out)()
	}
	for len(c.events) > 0 {
		if (<-c.events).kind == evSpokeEnd {
			ended = true
		}
	}
	return be, ended
}

// With a wake sound the history reaches back only to the moment the word was heard: the 250 ms before
// it are the end of the wake word, which speech-to-text took for the start of the request (#445).
func TestHistoryLeavesTheWakeWordOutWhenASoundPlays(t *testing.T) {
	waited := 400 * time.Millisecond
	for _, l := range []struct {
		tone config.Tone
		want time.Duration
	}{
		{config.ToneHA, waited},
		{config.ToneNone, mic.History + waited},
	} {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		_ = config.Set().Wake(0).Tone(l.tone)
		if got := historyFor(0, false, false, waited, waited); got != l.want {
			t.Errorf("tone %v: history %v, want %v", l.tone, got, l.want)
		}
	}
	// The moment between the word being heard and the turn opening is kept, never more than the reach
	// without a sound.
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	_ = config.Set().Wake(0).Tone(config.ToneHA)
	if got := historyFor(0, false, false, 0, 30*time.Millisecond); got != 30*time.Millisecond {
		t.Errorf("heard 30 ms ago: history %v, want 30ms", got)
	}
	if got := historyFor(0, false, false, 0, time.Minute); got != mic.History {
		t.Errorf("heard a minute ago: history %v, want at most %v", got, mic.History)
	}
}

// With Microphone pre-roll with wake sound on, a turn with a wake sound keeps the 250 ms before the word
// too, for a request said in one breath with the word. With the canceller off the sound is waited out
// and nothing changes.
func TestHistoryKeepsThePrerollWithASoundWhenAsked(t *testing.T) {
	waited := 400 * time.Millisecond
	for _, l := range []struct {
		cancel bool
		want   time.Duration
	}{
		{true, mic.History + waited},
		{false, waited},
	} {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		_ = config.Set().Wake(0).Tone(config.ToneHA)
		_ = config.Set().Microphone().PrerollWithSound(true)
		_ = config.Set().Microphone().Cancel(l.cancel)
		if got := historyFor(0, false, false, waited, waited); got != l.want {
			t.Errorf("cancel %v: history %v, want %v", l.cancel, got, l.want)
		}
	}
}

// measured is how much history is taken for want of it to be sent: with no wake sound and the word's end known,
// as much as it takes to tell the gap after the word from the room (afterTail).
func measured(want time.Duration, tone config.Tone, ended bool) time.Duration {
	if ended && tone == config.ToneNone {
		return want - wordEndMargin + roomBefore
	}
	return want
}

// With the word's own end known, a turn with no wake sound starts there, a frame before it, and not the
// fixed 250 ms back; one with a sound keeps its own rule, and one with no end known keeps the 250 ms (#1155).
func TestHistoryStartsAtTheWordsEnd(t *testing.T) {
	const ago = 150 * time.Millisecond
	for _, l := range []struct {
		name    string
		tone    config.Tone
		preroll bool
		ended   bool
		want    time.Duration
	}{
		{"no sound, end known", config.ToneNone, false, true, ago + wordEndMargin},
		{"no sound, end not known", config.ToneNone, false, false, mic.History},
		{"sound", config.ToneHA, false, true, 0},
		{"sound with the pre-roll on", config.ToneHA, true, true, ago + wordEndMargin},
	} {
		t.Run(l.name, func(t *testing.T) {
			r := newWakeRig(t, "Home Assistant 2026.5.3")
			r.ring = stretch([2]int{3000, 500})
			_ = config.Set().Wake(0).Tone(l.tone)
			_ = config.Set().Microphone().PrerollWithSound(l.preroll)
			_ = config.Set().Microphone().Cancel(true)
			var took []time.Duration
			listen := r.listen
			r.listen = func(name string, d time.Duration) (<-chan []int16, []int16, func()) {
				took = append(took, d)
				return listen(name, d)
			}
			var ended time.Time
			if l.ended {
				ended = r.at.Add(-ago)
			}
			r.wakeCrossed(0, 1, 0.97, r.at, ended)
			r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
			r.drain()
			if want := measured(l.want, l.tone, l.ended); len(took) != 1 || took[0] != want {
				t.Errorf("history taken %v, want one of %v", took, want)
			}
			if sent := len(r.data) / 2; sent != samplesIn(l.want) {
				t.Errorf("sent %d ms, want %v", sent*1000/mic.Rate, l.want)
			}
		})
	}
	// A turn that opened late still reaches the end, never past what the microphones hold.
	if got := endHistory(900 * time.Millisecond); got != 900*time.Millisecond+wordEndMargin {
		t.Errorf("opened late: %v", got)
	}
	if got := endHistory(time.Minute); got != mic.Held {
		t.Errorf("a minute ago: %v, want %v", got, mic.Held)
	}
}

// A wake Home Assistant confirmed reaches back to when the device scored the word, with or without a
// wake sound, as far as the microphones' history goes (#477).
// A turn on a run Home Assistant heard the word in sends no history, its run has had it; one it
// confirmed does, since that audio went to its wake word stage (#477).
func TestAConfirmedTurnSendsItsHistory(t *testing.T) {
	if hadAudio(nextTurn{continued: true, confirmed: true}) {
		t.Error("a confirmed turn counted as having had its audio")
	}
	if !hadAudio(nextTurn{continued: true}) {
		t.Error("a turn Home Assistant heard the word in did not count as having had its audio")
	}
	if hadAudio(nextTurn{}) {
		t.Error("a turn of the device's own counted as having had its audio")
	}
}

func TestAConfirmedWakeReachesBackToTheScore(t *testing.T) {
	for _, tone := range []config.Tone{config.ToneNone, config.ToneHA} {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		_ = config.Set().Wake(0).Tone(tone)
		if got, want := historyFor(0, false, true, 0, 900*time.Millisecond), 900*time.Millisecond+mic.History; got != want {
			t.Errorf("tone %v, scored 900 ms ago: history %v, want %v", tone, got, want)
		}
		// Confirmed after the house decided who answers (#685): 2.4 s back, all of it kept.
		if got, want := historyFor(0, false, true, 0, 2400*time.Millisecond), 2400*time.Millisecond+mic.History; got != want {
			t.Errorf("tone %v, scored 2.4 s ago: history %v, want %v", tone, got, want)
		}
		if got := historyFor(0, false, true, 0, time.Minute); got != mic.Held {
			t.Errorf("tone %v, scored a minute ago: history %v, want at most %v", tone, got, mic.Held)
		}
	}
}

// A faint wake Home Assistant confirmed starts where the engine said the word ended, with or without a wake
// sound, and not a fixed 250 ms before the wake was heard, which lost the first word of a request said in
// one breath (#1444). With no end known, or one less than 250 ms before, it keeps the 250 ms: it never
// starts later than that.
func TestAConfirmedFaintWakeStartsAtTheWordsEnd(t *testing.T) {
	const window, asked = 200 * time.Millisecond, 700 * time.Millisecond
	for _, tone := range []config.Tone{config.ToneNone, config.ToneHA} {
		for _, l := range []struct {
			name  string
			ago   time.Duration // how long before the wake was heard the word ended, zero for not known
			again bool          // the word said again before Home Assistant answers, with an end of its own
			want  time.Duration
		}{
			{"reported late", 450 * time.Millisecond, false, window + asked + 450*time.Millisecond + wordEndMargin},
			{"reported quickly", 60 * time.Millisecond, false, window + asked + mic.History},
			{"end not known", 0, false, window + asked + mic.History},
			{"said again", 450 * time.Millisecond, true, window + asked + 450*time.Millisecond + wordEndMargin},
			{"said again, first end not known", 0, true, window + asked + mic.History},
		} {
			t.Run(string(tone)+" "+l.name, func(t *testing.T) {
				w := faintWatcher(t, 8)
				_ = config.Set().Wake(0).Tone(tone)
				_ = config.Set().Microphone().Cancel(true)
				heard := w.at
				var ended time.Time
				if l.ago > 0 {
					ended = heard.Add(-l.ago)
				}
				w.wakeCrossed(0, 1, 0.97, heard, ended)
				w.at = heard.Add(window)
				w.handle(event{kind: evFaint, slot: 0, at: heard, then: func() { t.Error("opened without asking") }})
				took := make(chan time.Duration, 4)
				w.listen = func(_ string, d time.Duration) (<-chan []int16, []int16, func()) {
					took <- d
					ch := make(chan []int16)
					close(ch)
					return ch, nil, func() {}
				}
				w.at = w.at.Add(asked)
				if l.again {
					w.wakeCrossed(0, 1, 0.97, w.at.Add(-100*time.Millisecond), w.at.Add(-150*time.Millisecond))
				}
				w.handle(event{kind: evWakeEnd})
				select {
				case got := <-took:
					if w.phase != phaseListening || got != l.want {
						t.Errorf("phase %s, history taken %v, want %v", w.phase, got, l.want)
					}
				case <-time.After(5 * time.Second):
					t.Error("the turn took no audio")
				}
			})
		}
	}
}

// A wake word said over this device's own reply opens its turn only once that run has closed. What was said
// meanwhile is kept, with or without a wake sound: "Alexa, stop" in one breath lost its "stop" (#1462).
func TestAWakeOverAReplyKeepsWhatWasSaidWhileTheRunClosed(t *testing.T) {
	const closing, ago = 600 * time.Millisecond, 150 * time.Millisecond
	for _, l := range []struct {
		name    string
		tone    config.Tone
		preroll bool
		ended   bool
		want    time.Duration
	}{
		{"no sound, end known", config.ToneNone, false, true, closing + ago + wordEndMargin},
		{"no sound, end not known", config.ToneNone, false, false, closing + mic.History},
		{"sound, end known", config.ToneHA, false, true, closing + ago + wordEndMargin},
		{"sound, end not known", config.ToneHA, false, false, closing},
		{"sound with the pre-roll on, end known", config.ToneHA, true, true, closing + ago + wordEndMargin},
		{"sound with the pre-roll on, end not known", config.ToneHA, true, false, closing + mic.History},
	} {
		t.Run(l.name, func(t *testing.T) {
			r := newWakeRig(t, "Home Assistant 2026.5.3")
			_ = config.Set().Wake(0).Tone(l.tone)
			_ = config.Set().Microphone().PrerollWithSound(l.preroll)
			_ = config.Set().Microphone().Cancel(true)
			r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
			r.drain()
			r.think()
			r.enter(phaseReplying)

			var took []time.Duration
			listen := r.listen
			r.listen = func(name string, d time.Duration) (<-chan []int16, []int16, func()) {
				took = append(took, d)
				return listen(name, d)
			}
			heard := r.at
			var ended time.Time
			if l.ended {
				ended = heard.Add(-ago)
			}
			r.wakeCrossed(0, 1, 0.97, heard, ended)
			r.handle(event{kind: evStart, slot: 0, woke: true, at: heard})
			if r.phase != phaseIdle || r.pending == nil {
				t.Fatalf("phase %s, pending %v: the turn did not wait for the old run", r.phase, r.pending)
			}
			r.mu.Lock()
			r.at = r.at.Add(closing)
			r.mu.Unlock()
			r.handle(event{kind: evRunEnd})
			r.drain()
			if want := measured(l.want, l.tone, l.ended); r.phase != phaseListening || len(took) != 1 || took[0] != want {
				t.Errorf("phase %s, history taken %v, want one of %v", r.phase, took, want)
			}
		})
	}
	if got := overTurnHistory(0, false, time.Minute, 0); got != mic.Held {
		t.Errorf("heard a minute ago: %v, want %v", got, mic.Held)
	}
}

// Where the canceller cannot take the cut reply out of the microphones, a wake over it reaches back only to
// where the reply was over in the room, and never less than a turn that opens at once does (#1462).
func TestAWakeOverAReplyLeavesAnUncanceledReplyOut(t *testing.T) {
	const ago = 150 * time.Millisecond
	for _, l := range []struct {
		name           string
		tone           config.Tone
		cancel, sink   bool
		ended          bool
		closing        time.Duration
		least, clearOf time.Duration
	}{
		{"no canceller, no sound, end not known", config.ToneNone, false, false, false, 600 * time.Millisecond, mic.History, speaker.HardwareTail},
		{"no canceller, sound: no longer reach", config.ToneHA, false, false, true, 600 * time.Millisecond, mic.History, time.Hour},
		{"bluetooth, sound", config.ToneHA, true, true, true, 740 * time.Millisecond, mic.History, speaker.HardwareTail + followUpSinkLag},
		{"bluetooth, sound, closed at once", config.ToneHA, true, true, true, 100 * time.Millisecond, 100 * time.Millisecond, speaker.HardwareTail + followUpSinkLag},
	} {
		t.Run(l.name, func(t *testing.T) {
			r := newWakeRig(t, "Home Assistant 2026.5.3")
			_ = config.Set().Wake(0).Tone(l.tone)
			_ = config.Set().Microphone().Cancel(l.cancel)
			r.speaker = speaker.Get()
			if l.sink {
				r.speaker.SetSink(noopSink{}, "bt-speaker", speaker.Rate, speaker.Channels)
				t.Cleanup(func() { r.speaker.SetSink(nil, "", 0, 0) })
			}
			r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
			r.drain()
			r.think()
			r.enter(phaseReplying)
			var took []time.Duration
			listen := r.listen
			r.listen = func(name string, d time.Duration) (<-chan []int16, []int16, func()) {
				took = append(took, d)
				return listen(name, d)
			}
			heard := r.at
			var ended time.Time
			if l.ended {
				ended = heard.Add(-ago)
			}
			r.wakeCrossed(0, 1, 0.97, heard, ended)
			r.handle(event{kind: evStart, slot: 0, woke: true, at: heard})
			r.mu.Lock()
			r.at = r.at.Add(l.closing)
			r.mu.Unlock()
			r.handle(event{kind: evRunEnd})
			r.drain()
			out := max(l.clearOf, r.speakerLatency()+l.clearOf-speaker.HardwareTail)
			want := max(l.least, l.closing-out-captureLag)
			if r.phase != phaseListening || len(took) != 1 || took[0] != want {
				t.Errorf("phase %s, history taken %v, want one of %v", r.phase, took, want)
			}
		})
	}
}

func TestHoldsForToneOnlyWithoutTheCanceller(t *testing.T) {
	for _, l := range []struct {
		tone   config.Tone
		cancel bool
		want   bool
	}{
		{config.ToneHA, true, false},
		{config.ToneHA, false, true},
		{config.ToneNone, false, false},
		{config.ToneNone, true, false},
	} {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		_ = config.Set().Wake(0).Tone(l.tone)
		_ = config.Set().Microphone().Cancel(l.cancel)
		if got := holdsForTone(0, false); got != l.want {
			t.Errorf("tone %s, canceller %v: holds %v, want %v", l.tone, l.cancel, got, l.want)
		}
	}
}

// With the canceller on, the wake sound does not gate the microphones: the history and the first live
// frame go out at once, in that order, while the sound is still playing.
func TestWakeSoundDoesNotGateWithTheCanceller(t *testing.T) {
	pre := voiceAt(3, 1500)
	live := voiceAt(2, 1500)
	be, _ := run(t, config.ToneHA, true, pre, live)
	if be.samples != len(pre)+len(live) {
		t.Fatalf("sent %d samples, want the history and the live frame, %d", be.samples, len(pre)+len(live))
	}
	if int16(be.first[0])|int16(be.first[1])<<8 != pre[0] {
		t.Error("the first audio sent is not the start of the history")
	}
}

// Without it, today's behavior: no history, and nothing while the sound plays.
func TestWakeSoundGatesWithoutTheCanceller(t *testing.T) {
	be, _ := run(t, config.ToneHA, false, voiceAt(3, 1500), voiceAt(2, 1500))
	if be.samples != 0 {
		t.Fatalf("sent %d samples through the wake sound with no canceller", be.samples)
	}
}

// A slot with no sound sends the history either way.
func TestSilentSlotSendsHistory(t *testing.T) {
	for _, cancel := range []bool{true, false} {
		pre := voiceAt(3, 1500)
		be, _ := run(t, config.ToneNone, cancel, pre)
		if be.samples != len(pre) {
			t.Errorf("canceller %v: sent %d, want %d", cancel, be.samples, len(pre))
		}
	}
}

// A wake word with nothing after it ends cleanly where nothing plays, and the history that holds the
// wake word cannot end a turn whose wake sound is still playing, whose person is waiting for it.
func TestHistoryDoesNotEndATurnEarly(t *testing.T) {
	word := voiceAt(5, 1500)
	quiet := voiceAt(10, 20)
	if _, ended := run(t, config.ToneNone, true, word, quiet); !ended {
		t.Error("a wake word with nothing after it did not end the turn")
	}
	if _, ended := run(t, config.ToneHA, true, word, quiet); ended {
		t.Error("the wake word and the quiet while the wake sound plays ended the turn")
	}
	if got := endpoint.Window; got == 0 {
		t.Fatal("window")
	}
}

// stepping makes the turn's clock move a tenth of a second at each look, which is one frame of
// voiceAt's, so a test needs no real waiting. It returns the number of frames the wake sound lasts.
func stepping(t *testing.T) int {
	t.Helper()
	now := time.Unix(1000, 0)
	clock = func() time.Time { now = now.Add(100 * time.Millisecond); return now }
	t.Cleanup(func() { clock = time.Now })
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	_ = config.Set().Wake(0).Tone(config.ToneHA)
	_ = config.Set().Microphone().Cancel(true)
	return int(toneEnds(0, false)/(100*time.Millisecond)) + 1
}

// A request said in one breath after the wake word fits inside the wake sound. The turn ends on the
// quiet after the sound, not at the listening limit.
func TestRequestInsideTheWakeSoundEndsAfterIt(t *testing.T) {
	n := stepping(t)
	var frames [][]int16
	frames = append(frames, voiceAt(1, 1500), voiceAt(1, 1500), voiceAt(1, 1500), voiceAt(1, 1500))
	for len(frames) < n {
		frames = append(frames, voiceAt(1, 20))
	}
	if _, ended := run(t, config.ToneHA, true, nil, frames...); ended {
		t.Fatal("the turn ended inside the wake sound")
	}
	// the same, with quiet after the request that is still short of saidQuiet
	for len(frames) < 4+saidQuiet-1 {
		frames = append(frames, voiceAt(1, 20))
	}
	if _, ended := run(t, config.ToneHA, true, nil, frames...); ended {
		t.Fatal("the turn ended before saidQuiet of quiet after the request")
	}
	// and with all of it
	frames = append(frames, voiceAt(1, 20))
	if _, ended := run(t, config.ToneHA, true, nil, frames...); !ended {
		t.Fatal("a request spoken inside the wake sound did not end the turn on the quiet after it")
	}
}

// The end of the wake word and the sound itself count as speech inside the sound. Someone who waits for
// the sound and a second more before asking is not cut off in that pause, and the turn ends on the
// quiet after what they asked.
func TestWaitingAfterTheWakeSoundIsNotCutOff(t *testing.T) {
	n := stepping(t)
	var frames [][]int16
	frames = append(frames, voiceAt(1, 1100), voiceAt(1, 1100), voiceAt(1, 1100))
	for len(frames) < n+10 {
		frames = append(frames, voiceAt(1, 20))
	}
	if _, ended := run(t, config.ToneHA, true, nil, frames...); ended {
		t.Fatal("the wake word and the sound ended the turn in the pause before the request")
	}
	for range 10 {
		frames = append(frames, voiceAt(1, 1500))
	}
	if _, ended := run(t, config.ToneHA, true, nil, frames...); ended {
		t.Fatal("the turn ended while the request was being said")
	}
	for range 8 {
		frames = append(frames, voiceAt(1, 20))
	}
	if _, ended := run(t, config.ToneHA, true, nil, frames...); !ended {
		t.Fatal("the quiet after the request did not end the turn")
	}
}

// Someone who says the wake word, waits for the sound and then speaks is not cut off, and the wake
// word in the history does not count as speech.
func TestSpeakingAfterTheWakeSoundIsNotCutOff(t *testing.T) {
	n := stepping(t)
	var frames [][]int16
	for range n + 3 {
		frames = append(frames, voiceAt(1, 20))
	}
	frames = append(frames, voiceAt(5, 1500))
	if _, ended := run(t, config.ToneHA, true, nil, frames...); ended {
		t.Fatal("quiet after the wake word ended the turn before the request")
	}
}

// Nothing said still ends the turn only as before: never from the detector, since there was no speech.
func TestSilenceAfterTheWakeSoundEndsAsBefore(t *testing.T) {
	n := stepping(t)
	var frames [][]int16
	for range n + 15 {
		frames = append(frames, voiceAt(1, 0))
	}
	if _, ended := run(t, config.ToneHA, true, nil, frames...); ended {
		t.Fatal("silence ended the turn")
	}
}

// A request from across the room, at a quarter of the wake word's level, after the sound and a
// pause, is not cut off by the check for a request said inside the sound.
func TestASoftRequestAfterTheWakeSoundIsNotCutOff(t *testing.T) {
	n := stepping(t)
	var frames [][]int16
	frames = append(frames, voiceAt(1, 1100), voiceAt(1, 1100), voiceAt(1, 1100))
	for len(frames) < n+20 {
		frames = append(frames, voiceAt(1, 20))
	}
	for range 30 {
		frames = append(frames, voiceAt(1, 275))
	}
	if _, ended := run(t, config.ToneHA, true, nil, frames...); ended {
		t.Fatal("a soft request after the wake sound was cut off")
	}
}

// A candidate wake confirmed by Home Assistant (#832) reaches mic.ConfirmHistory before the ask, clamped to
// when the device last spoke or lent the microphones out, and holds endpoint detection across the pre-ask
// prefix so a pause after the wake word before the ask does not end the turn on the first frame.
func TestConfirmedCandidateHistoryReachesBeforeTheAskAndHoldsEndpoint(t *testing.T) {
	w := newWatcher(t, config.OnHA{Confirm: true})
	if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
		t.Fatal(err)
	}

	if mic.ConfirmHistory != 1750*time.Millisecond || mic.Held < 4*time.Second {
		t.Fatalf("ConfirmHistory=%v Held=%v, want 1750ms and >=4s", mic.ConfirmHistory, mic.Held)
	}
	asked := w.confirmedWake() // asks at t0, confirms at t0 + 900ms
	if !w.conversation.opened.Equal(asked) || w.phase != phaseListening {
		t.Fatalf("opened %v in phase %s, want %v in listening", w.conversation.opened, w.phase, asked)
	}
	w.handle(event{kind: evCancel})
	w.handle(event{kind: evRunEnd})
	streams.Wait()

	// Next candidate starts only 400 ms after the device finished speaking a reply: pre-ask history clamps
	// at quietAt instead of reaching back into the device's own speech.
	w.nextConfirm = time.Time{}
	w.quietAt = w.at
	w.at = w.at.Add(400 * time.Millisecond)
	askedAfterReply := w.at
	n := nextTurn{slot: 0, woke: true, at: askedAfterReply, continued: true, confirmed: true, candidate: true, peak: 0.72}
	w.at = askedAfterReply.Add(600 * time.Millisecond)
	before := mic.ConfirmHistory
	if since := w.quietSince(); !since.IsZero() {
		before = min(before, max(n.at.Sub(since), 0))
	}
	if before != 400*time.Millisecond {
		t.Fatalf("clamped pre-ask reach %v, want 400ms since last reply", before)
	}

	// Endpoint hold over pre-ask prefix: wake word (500ms loud) + 800ms quiet BEFORE the ask, followed by
	// request speech AFTER the ask, must NOT end the turn on the pre-ask pause.
	pre := append(voiceAt(5, 1500), voiceAt(8, 20)...) // 1.3s before ask
	after := voiceAt(5, 1500)                          // 0.5s after ask (still speaking)
	pre = append(pre, after...)
	c := &conversation{source: mic.New(), out: make(chan func() error, 1024), events: make(chan event, 64)}
	be := &sink{}
	ch := make(chan []int16)
	close(ch)
	c.pump(context.Background(), be, 0, false, false, false, "turn", -1, 500*time.Millisecond, pre, ch)
	for len(c.events) > 0 {
		if (<-c.events).kind == evSpokeEnd {
			t.Fatal("pause inside pre-ask history ended the turn while the user was still speaking")
		}
	}
	// Once quiet follows after the ask, the turn ends cleanly.
	ch2 := make(chan []int16, 1)
	ch2 <- voiceAt(8, 20)
	close(ch2)
	c.pump(context.Background(), be, 0, false, false, false, "turn", -1, 500*time.Millisecond, pre, ch2)
	ended := false
	for len(c.events) > 0 {
		if (<-c.events).kind == evSpokeEnd {
			ended = true
		}
	}
	if !ended {
		t.Fatal("quiet after the post-ask request did not end the turn")
	}
}

// The microphones' history reaches back over the longest a candidate wake can wait to be confirmed and
// decided, and ConfirmHistory before it: a late confirm from a slow server (#795) still sends the lead-in
// and the first words of the request. The candidate's settle is mic.CandidateFor, which is detect's
// CandidateFor (detect imports voice, so this package cannot import it).
func TestHeldCoversTheSlowestConfirm(t *testing.T) {
	worst := mic.CandidateFor + confirmStartFor + confirmFor + decideMost + mic.ConfirmHistory
	if mic.Held < worst {
		t.Fatalf("mic.Held is %v, a late confirmed turn reaches back %v", mic.Held, worst)
	}
}
