package voice

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
)

// The fallback wait is one second by default: long enough for Home Assistant's Voice Support app
// to answer, short enough that a slow or unreachable app still chimes and lets the turn continue.
func TestWakeChimeFallbackDefault(t *testing.T) {
	if wakeChimeFallback != time.Second {
		t.Fatalf("wakeChimeFallback = %v, want 1s", wakeChimeFallback)
	}
}

// chimeRecorder installs a wakeChime stub for the test and lets callers read the count or wait on
// a chime deterministically.
type chimeRecorder struct {
	count atomic.Int32
	ch    chan struct{}
}

func recordChimes(t *testing.T) *chimeRecorder {
	t.Helper()
	rec := &chimeRecorder{ch: make(chan struct{}, 16)}
	was := wakeChime
	wakeChime = func(int, bool) {
		rec.count.Add(1)
		select {
		case rec.ch <- struct{}{}:
		default:
		}
	}
	t.Cleanup(func() { wakeChime = was })
	return rec
}

func captureInfoLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	var logs lockedBuffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &logs
}

// startChimeLoop runs r.Run(ctx) on a background goroutine for tests that exercise the real
// wakeChimeFallback timer, stopping the loop before newWakeRig's cleanup runs.
func startChimeLoop(t *testing.T, r *wakeRig) {
	t.Helper()
	// newWakeRig already took r.claim; release it so Run owns the claim cleanly while active.
	r.claim.Release()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		streams.Wait()
		// Re-claim so newWakeRig's cleanup can run evCancel and release cleanly.
		r.claim = r.leds.Claim(led.PriorityTurn)
	})
}

func waitPhase(t *testing.T, c *conversation, want phase) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c.Phase() == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("phase = %s, want %s", c.Phase(), want)
}

func setupCheckedWakeRig(t *testing.T) (*Voice, *wakeRig, *chimeRecorder, *lockedBuffer) {
	t.Helper()
	logs := captureInfoLogs(t)
	r := newWakeRig(t, "Home Assistant 2026.12.1")
	if err := config.Set().Wake(0).Tone(config.ToneChirp); err != nil {
		t.Fatal(err)
	}
	rec := recordChimes(t)
	r.wakeWordAudio.Store(true)
	r.ring = filledSamples(2*mic.Rate, 200)
	r.live = taggedFrames(1, 400)
	v := &Voice{vs: r.vs, turn: r.conversation}
	return v, r, rec, logs
}

// When Voice Support will check a local wake word, ChimeNow stays silent, the turn holds the wake
// sound while still sending StartWake and audio, and moving on to speech-to-text (STT_START) plays
// the sound once with an "accepted" log line and disarms the fallback timer — whether or not
// WAKE_WORD_END arrived beforehand (#954).
func TestWakeChimeHeldAndPlayedOnAccept(t *testing.T) {
	for _, tc := range []struct {
		name        string
		sendWakeEnd bool
	}{
		{"WAKE_WORD_END then STT_START", true},
		{"STT_START directly", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wasFallback := wakeChimeFallback
			wakeChimeFallback = 200 * time.Millisecond
			t.Cleanup(func() { wakeChimeFallback = wasFallback })

			v, r, rec, logs := setupCheckedWakeRig(t)

			// ChimeNow must not chime ahead of the turn when Voice Support will check the wake.
			if chimed := v.ChimeNow(0); !chimed.IsZero() {
				t.Fatalf("ChimeNow returned %v while Voice Support is checking, want zero", chimed)
			}
			if rec.count.Load() != 0 {
				t.Fatalf("ChimeNow played %d chimes while Voice Support is checking, want 0", rec.count.Load())
			}

			startChimeLoop(t, r)
			r.post(event{kind: evStart, slot: 0, woke: true, at: r.at})
			waitPhase(t, r.conversation, phaseListening)

			// Wait until StartWake and audio have gone out while the chime is still held.
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				r.mu.Lock()
				nStarts := len(r.wakeStarts)
				nData := len(r.data)
				r.mu.Unlock()
				if nStarts == 1 && nData > 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			r.mu.Lock()
			nStarts, nData := len(r.wakeStarts), len(r.data)
			r.mu.Unlock()
			if nStarts != 1 || nData == 0 {
				t.Fatalf("before verdict: wakeStarts=%d audioBytes=%d, want 1 and >0", nStarts, nData)
			}
			if rec.count.Load() != 0 {
				t.Fatalf("chimes while held = %d, want 0", rec.count.Load())
			}
			if !strings.Contains(logs.String(), `msg="wake sound held for home assistant check"`) {
				t.Fatalf("expected hold log line, got:\n%s", logs.String())
			}

			r.pipeline(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_RUN_START})
			if tc.sendWakeEnd {
				// WAKE_WORD_END can precede WAKE_WORD_REJECTED (hawake.go), so it must not release
				// the held chime yet.
				r.pipeline(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_WAKE_WORD_END})
				time.Sleep(20 * time.Millisecond)
				if got := rec.count.Load(); got != 0 {
					t.Fatalf("chimes after WAKE_WORD_END before STT_START = %d, want 0", got)
				}
			}

			// Run moves on to STT after Voice Support accepts: chime plays once and logs why=accepted.
			r.pipeline(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_START})
			select {
			case <-rec.ch:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for held chime on STT_START")
			}

			// A duplicate STT_START and waiting past wakeChimeFallback must not play a second chime.
			r.pipeline(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_START})
			time.Sleep(wakeChimeFallback + 50*time.Millisecond)
			if got := rec.count.Load(); got != 1 {
				t.Fatalf("chimes after accept + fallback window = %d, want 1", got)
			}
			gotLogs := logs.String()
			if !strings.Contains(gotLogs, `msg="wake sound played"`) || !strings.Contains(gotLogs, "why=accepted") {
				t.Fatalf("expected wake sound played log with why=accepted, got:\n%s", gotLogs)
			}
		})
	}
}

// If no verdict arrives within wakeChimeFallback, the held wake sound plays once with why=fallback,
// the turn keeps listening, and a later acceptance does not play a second sound (#954).
func TestWakeChimeFallbackPlaysOnce(t *testing.T) {
	wasFallback := wakeChimeFallback
	wakeChimeFallback = 40 * time.Millisecond
	t.Cleanup(func() { wakeChimeFallback = wasFallback })

	_, r, rec, logs := setupCheckedWakeRig(t)
	startChimeLoop(t, r)

	r.post(event{kind: evStart, slot: 0, woke: true, at: r.at})
	waitPhase(t, r.conversation, phaseListening)

	select {
	case <-rec.ch:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fallback chime")
	}

	if r.Phase() != phaseListening {
		t.Fatalf("phase after fallback chime = %s, want listening", r.Phase())
	}
	gotLogs := logs.String()
	if !strings.Contains(gotLogs, `msg="wake sound held for home assistant check"`) {
		t.Fatalf("expected hold log line, got:\n%s", gotLogs)
	}
	if !strings.Contains(gotLogs, `msg="wake sound played"`) || !strings.Contains(gotLogs, "why=fallback") {
		t.Fatalf("expected wake sound played log with why=fallback, got:\n%s", gotLogs)
	}

	// A late STT_START after fallback must not play a second chime.
	r.pipeline(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_START})
	time.Sleep(2 * wakeChimeFallback)
	if got := rec.count.Load(); got != 1 {
		t.Fatalf("chimes after fallback + late STT_START = %d, want 1", got)
	}
	if strings.Contains(logs.String(), "why=accepted") {
		t.Fatalf("late STT_START logged why=accepted after fallback:\n%s", logs.String())
	}

	// The turn still proceeds normally after the fallback chime.
	r.post(event{kind: evHeard, text: "what time is it"})
	r.post(event{kind: evCancel})
	waitPhase(t, r.conversation, phaseIdle)
}

// A wake turned down by Voice Support (WAKE_WORD_REJECTED) ends quietly with no wake sound,
// whether WAKE_WORD_END preceded the rejection or not, and waiting past wakeChimeFallback produces
// no stray beep (#954).
func TestWakeChimeSilentOnTurnDown(t *testing.T) {
	for _, tc := range []struct {
		name        string
		sendWakeEnd bool
	}{
		{"WAKE_WORD_REJECTED directly", false},
		{"WAKE_WORD_END then WAKE_WORD_REJECTED", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wasFallback := wakeChimeFallback
			wakeChimeFallback = 150 * time.Millisecond
			t.Cleanup(func() { wakeChimeFallback = wasFallback })

			_, r, rec, logs := setupCheckedWakeRig(t)
			startChimeLoop(t, r)

			r.post(event{kind: evStart, slot: 0, woke: true, at: r.at})
			waitPhase(t, r.conversation, phaseListening)

			r.pipeline(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_RUN_START})
			if tc.sendWakeEnd {
				r.pipeline(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_WAKE_WORD_END})
				time.Sleep(20 * time.Millisecond)
				if got := rec.count.Load(); got != 0 {
					t.Fatalf("chimes after WAKE_WORD_END before rejection = %d, want 0", got)
				}
			}

			r.pipeline(esphome.PipelineEvent{Type: eventWakeWordRejected})
			waitPhase(t, r.conversation, phaseIdle)

			// Wait past the fallback window to verify the timer was stopped and never fires a stray beep.
			time.Sleep(wakeChimeFallback + 50*time.Millisecond)
			if got := rec.count.Load(); got != 0 {
				t.Fatalf("chimes on turned-down wake = %d, want 0", got)
			}
			if strings.Contains(logs.String(), `msg="wake sound played"`) {
				t.Fatalf("turned-down wake logged wake sound played:\n%s", logs.String())
			}
		})
	}
}

// Ending or leaving listening before a verdict (cancel, duplicate, no-speech, error, timeout,
// wake drop, run end, thinking, replying) disarms the fallback timer so no stray chime can fire.
// A stale STT_START from a previous run while lateRun is set is also ignored.
func TestWakeChimeNoStrayBeepOnOtherExits(t *testing.T) {
	cases := []struct {
		name string
		exit func(r *wakeRig)
	}{
		{"cancel", func(r *wakeRig) { r.post(event{kind: evCancel}) }},
		{"duplicate error", func(r *wakeRig) { r.post(event{kind: evError, code: errDuplicate}) }},
		{"no speech error", func(r *wakeRig) { r.post(event{kind: evError, code: errNoText}) }},
		{"pipeline error", func(r *wakeRig) { r.post(event{kind: evError, code: "stt-failed"}) }},
		{"timeout", func(r *wakeRig) { r.post(event{kind: evTimeout}) }},
		{"run end", func(r *wakeRig) { r.post(event{kind: evRunEnd}) }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wasFallback := wakeChimeFallback
			wakeChimeFallback = 100 * time.Millisecond
			t.Cleanup(func() { wakeChimeFallback = wasFallback })

			_, r, rec, _ := setupCheckedWakeRig(t)
			startChimeLoop(t, r)

			r.post(event{kind: evStart, slot: 0, woke: true, at: r.at})
			waitPhase(t, r.conversation, phaseListening)

			tc.exit(r)
			waitPhase(t, r.conversation, phaseIdle)

			time.Sleep(wakeChimeFallback + 50*time.Millisecond)
			if got := rec.count.Load(); got != 0 {
				t.Fatalf("%s: stray chimes after leaving listening = %d, want 0", tc.name, got)
			}
		})
	}

	t.Run("thinking via heard", func(t *testing.T) {
		wasFallback := wakeChimeFallback
		wakeChimeFallback = 100 * time.Millisecond
		t.Cleanup(func() { wakeChimeFallback = wasFallback })

		// Drive handle directly without Run/sends, matching existing tests that reach phaseThinking:
		// think() calls stopStreaming() -> ha.End() -> vs.EndAudio(), and wakeRig's unsubscribed
		// VoiceSatellite has no ha.End hook so the background sender goroutine turns that error
		// into evError and ends the turn.
		_, r, rec, _ := setupCheckedWakeRig(t)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		if r.phase != phaseListening || !r.chimeHeld || r.chimeTimer == nil {
			t.Fatalf("after evStart: phase=%s chimeHeld=%v chimeTimer=%v, want listening/true/non-nil",
				r.phase, r.chimeHeld, r.chimeTimer != nil)
		}
		timer := r.chimeTimer

		r.handle(event{kind: evHeard, text: "turn on lights"})
		if r.phase != phaseThinking {
			t.Fatalf("phase = %s, want thinking", r.phase)
		}
		if r.chimeHeld || r.chimeTimer != nil {
			t.Fatalf("after evHeard: chimeHeld=%v chimeTimer=%v, want false/nil", r.chimeHeld, r.chimeTimer != nil)
		}

		// Wait past wakeChimeFallback to prove the real timer was stopped and never fires, and
		// verify late fallback/acceptance events while thinking cannot play a stray chime either.
		select {
		case <-timer.C:
			t.Fatal("held chime fallback timer fired after moving to thinking")
		case <-time.After(wakeChimeFallback + 50*time.Millisecond):
		}
		r.handle(event{kind: evChimeFallback})
		r.handle(event{kind: evSTTStart})
		if r.phase != phaseThinking {
			t.Fatalf("phase after late events = %s, want thinking", r.phase)
		}
		if got := rec.count.Load(); got != 0 {
			t.Fatalf("thinking via heard: stray chimes after leaving listening = %d, want 0", got)
		}
	})

	t.Run("wake dropped", func(t *testing.T) {
		_, r, rec, _ := setupCheckedWakeRig(t)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		id := r.turn.ID()
		r.handle(event{kind: evWakeDropped, text: id, unsent: true})
		if r.chimeHeld || r.chimeTimer != nil {
			t.Fatalf("after evWakeDropped: chimeHeld=%v chimeTimer=%v, want false/nil", r.chimeHeld, r.chimeTimer != nil)
		}
		r.handle(event{kind: evChimeFallback})
		if got := rec.count.Load(); got != 0 {
			t.Fatalf("chimes after evWakeDropped = %d, want 0", got)
		}
	})

	t.Run("replying directly", func(t *testing.T) {
		_, r, rec, _ := setupCheckedWakeRig(t)
		url, _ := heldSpeech(t)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.handle(event{kind: evReplyURL, url: url})
		if r.phase != phaseReplying {
			t.Fatalf("phase = %s, want replying", r.phase)
		}
		if r.chimeHeld || r.chimeTimer != nil {
			t.Fatalf("after evReplyURL: chimeHeld=%v chimeTimer=%v, want false/nil", r.chimeHeld, r.chimeTimer != nil)
		}
		r.handle(event{kind: evChimeFallback})
		if got := rec.count.Load(); got != 0 {
			t.Fatalf("chimes after evReplyURL = %d, want 0", got)
		}
	})

	t.Run("stale STT_START dropped while lateRun is set", func(t *testing.T) {
		if !ofRun(evSTTStart) {
			t.Fatal("expected evSTTStart in ofRun")
		}
		if ofRun(evWakeRejected) {
			t.Fatal("evWakeRejected must stay out of ofRun")
		}
		_, r, rec, _ := setupCheckedWakeRig(t)
		// Simulate a prior run whose RUN_END has not arrived yet when the new turn opens.
		r.runTail = true
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		if !r.lateRun {
			t.Fatal("expected lateRun=true when opening over runTail")
		}
		// Stale STT_START from the closing run must be dropped; chime stays held.
		r.handle(event{kind: evSTTStart})
		if got := rec.count.Load(); got != 0 || !r.chimeHeld {
			t.Fatalf("stale STT_START: chimes=%d chimeHeld=%v, want 0 and true", got, r.chimeHeld)
		}
		// Once our own run starts, STT_START plays the held chime.
		r.handle(event{kind: evRunStart})
		r.handle(event{kind: evSTTStart})
		if got := rec.count.Load(); got != 1 {
			t.Fatalf("after RUN_START + STT_START: chimes=%d, want 1", got)
		}
	})
}

// Whenever Voice Support does not check a wake (older HA / feature off, direct pipeline, realtime
// voice, add-on words, wake calls, non-local or excluded turns, or short ring), behavior is
// unchanged: ChimeNow keeps playing early for Nearest device (with all existing guards intact) and
// turns chime as they open without holding (#954).
func TestWakeChimeUnchangedWhenNotChecked(t *testing.T) {
	t.Run("wake word audio off", func(t *testing.T) {
		v, r, rec, logs := setupCheckedWakeRig(t)
		r.wakeWordAudio.Store(false)
		if chimed := v.ChimeNow(0); chimed.IsZero() {
			t.Fatal("ChimeNow returned zero with wakeWordAudio off")
		}
		if rec.count.Load() != 1 {
			t.Fatalf("ChimeNow chimes = %d, want 1", rec.count.Load())
		}
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		if rec.count.Load() != 2 || r.chimeHeld {
			t.Fatalf("start without early chime: chimes=%d chimeHeld=%v, want 2 and false", rec.count.Load(), r.chimeHeld)
		}
		if strings.Contains(logs.String(), "wake sound held") {
			t.Fatalf("logged hold with wakeWordAudio off:\n%s", logs.String())
		}
	})

	t.Run("direct pipeline", func(t *testing.T) {
		v, r, rec, _ := setupCheckedWakeRig(t)
		if err := config.Set().Brain().Set(config.Brain{
			Mode: config.BrainDirect,
			STT:  "198.51.100.1:10300",
			TTS:  "198.51.100.1:10200",
			LLM:  "http://198.51.100.1:8080/v1",
		}); err != nil {
			t.Fatal(err)
		}
		if chimed := v.ChimeNow(0); chimed.IsZero() {
			t.Fatal("ChimeNow returned zero for direct pipeline")
		}
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		_ = r.direct.Stop()
		if rec.count.Load() != 2 || r.chimeHeld {
			t.Fatalf("direct pipeline: chimes=%d chimeHeld=%v, want 2 and false", rec.count.Load(), r.chimeHeld)
		}
	})

	t.Run("realtime slot", func(t *testing.T) {
		v, r, rec, _ := setupCheckedWakeRig(t)
		if err := config.Set().Wake(0).Realtime(true); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Realtime().Set("openai", "", "", "", 0); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Realtime().SetKey("sk-test"); err != nil {
			t.Fatal(err)
		}
		r.realtime.dial = func(context.Context, realtime.Config) (rtSession, error) {
			return nil, errors.New("not dialed in test")
		}
		t.Cleanup(func() { _ = r.realtime.Stop(); r.realtime.counting.Wait() })
		if chimed := v.ChimeNow(0); chimed.IsZero() {
			t.Fatal("ChimeNow returned zero for realtime slot")
		}
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		streams.Wait()
		if rec.count.Load() != 2 || r.chimeHeld {
			t.Fatalf("realtime slot: chimes=%d chimeHeld=%v, want 2 and false", rec.count.Load(), r.chimeHeld)
		}
	})

	t.Run("add-on wake word", func(t *testing.T) {
		v, r, rec, _ := setupCheckedWakeRig(t)
		v.setActiveWakeWords([]string{"addon_custom:alexa"})
		if chimed := v.ChimeNow(0); chimed.IsZero() {
			t.Fatal("ChimeNow returned zero for add-on wake word")
		}
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		if rec.count.Load() != 2 || r.chimeHeld {
			t.Fatalf("add-on wake word: chimes=%d chimeHeld=%v, want 2 and false", rec.count.Load(), r.chimeHeld)
		}
	})

	t.Run("wake call slot keeps ChimeNow silent", func(t *testing.T) {
		v, r, rec, _ := setupCheckedWakeRig(t)
		r.wakeWordAudio.Store(false)
		_ = config.Set().Wake(0).ID("okay_nabu")
		_ = standIn(t)
		if err := SetWakeCall(1, "assistant"); err != nil {
			t.Fatal(err)
		}
		if chimed := v.ChimeNow(0); !chimed.IsZero() || rec.count.Load() != 0 {
			t.Fatalf("wake call slot: chimed=%v chimes=%d, want zero and 0", chimed, rec.count.Load())
		}
	})

	t.Run("ChimeNow existing guards stay intact", func(t *testing.T) {
		v, r, rec, _ := setupCheckedWakeRig(t)
		r.wakeWordAudio.Store(false)

		// Slot tones off.
		if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
			t.Fatal(err)
		}
		if !v.ChimeNow(0).IsZero() {
			t.Fatal("ChimeNow chimed with slot tones off")
		}
		if err := config.Set().Wake(0).Tone(config.ToneChirp); err != nil {
			t.Fatal(err)
		}

		// Slot > 0 without an active wake word phrase.
		v.setActiveWakeWords([]string{"okay_nabu"})
		if !v.ChimeNow(1).IsZero() {
			t.Fatal("ChimeNow chimed for slot 1 with no wake word")
		}

		// Turn already busy.
		r.enter(phaseListening)
		if !v.ChimeNow(0).IsZero() {
			t.Fatal("ChimeNow chimed while a turn was running")
		}
		r.enter(phaseIdle)

		if rec.count.Load() != 0 {
			t.Fatalf("guarded ChimeNow played %d chimes, want 0", rec.count.Load())
		}
	})

	t.Run("excluded turns chime immediately without holding", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			open func(r *wakeRig)
		}{
			{"overTurn", func(r *wakeRig) { r.handle(event{kind: evStart, slot: 0, woke: true, overTurn: true, at: r.at}) }},
			{"button start", func(r *wakeRig) { r.handle(event{kind: evStart, slot: 0, woke: false, at: r.at}) }},
			{"follow-up", func(r *wakeRig) {
				_ = config.Set().Wake(0).FollowUpTone(config.ToneHA)
				r.start(nextTurn{slot: 0, followUp: true, at: r.at})
			}},
			{"HA start_conversation", func(r *wakeRig) { r.handle(event{kind: evStart, slot: 0, asked: true, at: r.at}) }},
			{"afterWatch", func(r *wakeRig) { r.start(nextTurn{slot: 0, woke: true, afterWatch: true, at: r.at}) }},
			{"confirmed", func(r *wakeRig) { r.start(nextTurn{slot: 0, woke: true, confirmed: true, at: r.at}) }},
			{"short ring falls back to plain start", func(r *wakeRig) {
				r.ring = filledSamples(mic.Rate/4, 200)
				r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, r, rec, _ := setupCheckedWakeRig(t)
				tc.open(r)
				r.drain()
				if rec.count.Load() != 1 || r.chimeHeld {
					t.Fatalf("%s: chimes=%d chimeHeld=%v, want 1 and false", tc.name, rec.count.Load(), r.chimeHeld)
				}
			})
		}
	})

	t.Run("tone off does not hold or log when checked", func(t *testing.T) {
		_, r, rec, logs := setupCheckedWakeRig(t)
		if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
			t.Fatal(err)
		}
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		if r.chimeHeld || r.chimeTimer != nil {
			t.Fatalf("tone off: chimeHeld=%v chimeTimer=%v, want false/nil", r.chimeHeld, r.chimeTimer != nil)
		}
		r.handle(event{kind: evSTTStart})
		if rec.count.Load() != 0 {
			t.Fatalf("tone off chimes = %d, want 0", rec.count.Load())
		}
		if strings.Contains(logs.String(), "wake sound held") || strings.Contains(logs.String(), "wake sound played") {
			t.Fatalf("tone off logged wake sound hold/play:\n%s", logs.String())
		}
	})

	t.Run("early chime already played does not chime a second time", func(t *testing.T) {
		_, r, rec, _ := setupCheckedWakeRig(t)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at, chimed: r.at.Add(-100 * time.Millisecond)})
		r.drain()
		r.handle(event{kind: evSTTStart})
		if rec.count.Load() != 0 || r.chimeHeld {
			t.Fatalf("already chimed early: chimes=%d chimeHeld=%v, want 0 and false", rec.count.Load(), r.chimeHeld)
		}
	})
}

// With echo cancellation on and a held wake sound, endpoint detection stays held while waiting
// for Voice Support and through toneEnds after the chime plays, then ends a request said during
// the wait via saidCheck once quiet follows. If tones turn off mid-wait (quiet hours), closing
// chimePlayed still releases endpoint hold so speech detection continues normally.
func TestWakeChimeAudioTimingWithAEC(t *testing.T) {
	t.Run("speech during wait ends via saidCheck after chime finishes", func(t *testing.T) {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Wake(0).Tone(config.ToneChirp); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().Cancel(true); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().DeviceEnds(true); err != nil {
			t.Fatal(err)
		}

		t0 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		var clockMu sync.Mutex
		fakeNow := t0
		clockCalls := 0
		armed := make(chan struct{})
		wasClock := clock
		clock = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			clockCalls++
			if clockCalls == 1 {
				close(armed)
			}
			return fakeNow
		}
		t.Cleanup(func() { clock = wasClock })

		wakeSpeech, _ := voiced(2.0, -12)
		_, cmdSpeech := voiced(0.5, -12)
		quiet := filledSamples(mic.FrameSamples, 0)

		c := &conversation{source: mic.New(), out: make(chan func() error, 4096), events: make(chan event, 64)}
		in := make(chan []int16)
		chimePlayed := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			c.pumpAudioChime(context.Background(), (&channels{}).backend(), 0, false, false, false, "turn-aec",
				-1, 0, 0, wakeSpeech, len(wakeSpeech), nil, true, chimePlayed, in)
		}()

		// Speech followed by plenty of silence while still waiting for Voice Support must not end
		// the turn early before the chime has played.
		for _, f := range cmdSpeech {
			in <- f
		}
		for range 100 {
			in <- quiet
		}
		if hasSpokeEnd(c.events) {
			t.Fatal("end-of-speech fired while wake sound was still held")
		}

		// Chime plays: wait until chimeNow() arms deafUntil at t0.
		close(chimePlayed)
		select {
		case <-armed:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for pump to arm deafUntil")
		}
		// Quiet frames while clock is still inside toneEnds must not end the turn either.
		for range 10 {
			in <- quiet
		}
		if hasSpokeEnd(c.events) {
			t.Fatal("end-of-speech fired while held chime was still sounding")
		}

		// Advance past toneEnds: heardOut() hands off to saidCheck, and quiet frames end the turn.
		clockMu.Lock()
		fakeNow = t0.Add(toneEnds(0, false) + time.Millisecond)
		clockMu.Unlock()
		for range 180 {
			in <- quiet
		}
		close(in)
		<-done
		if !hasSpokeEnd(c.events) {
			t.Fatal("saidCheck did not fire after held chime finished")
		}
	})

	t.Run("quiet hours starting mid-wait still release endpoint hold", func(t *testing.T) {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Wake(0).Tone(config.ToneChirp); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().Cancel(true); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().DeviceEnds(true); err != nil {
			t.Fatal(err)
		}

		wakeSpeech, _ := voiced(2.0, -12)
		_, cmdSpeech := voiced(0.5, -12)
		quiet := filledSamples(mic.FrameSamples, 0)

		c := &conversation{source: mic.New(), out: make(chan func() error, 4096), events: make(chan event, 64)}
		in := make(chan []int16)
		chimePlayed := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			c.pumpAudioChime(context.Background(), (&channels{}).backend(), 0, false, false, false, "turn-quiet",
				-1, 0, 0, wakeSpeech, len(wakeSpeech), nil, true, chimePlayed, in)
		}()

		// Send one frame so the pump is inside the live loop, then disable tones and close
		// chimePlayed (as playHeldChime does when quiet hours begin mid-wait).
		in <- quiet
		if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
			t.Fatal(err)
		}
		close(chimePlayed)

		// Subsequent speech followed by silence must trigger end-of-speech (ep.Hold released).
		for _, f := range cmdSpeech {
			in <- f
		}
		for range 100 {
			in <- quiet
		}
		close(in)
		<-done
		if !hasSpokeEnd(c.events) {
			t.Fatal("endpoint remained held after tones turned off mid-wait")
		}
	})
}

// Home Assistant wake-word watch runs (watchConfirm / watchStream) still receive WAKE_WORD_END in
// watchEvent as before, unaffected by held wake chimes now using STT_START.
func TestWakeChimeWatchModeUnaffected(t *testing.T) {
	_, r, rec, _ := setupCheckedWakeRig(t)
	if err := config.Set().OnHA().Confirm(true); err != nil {
		t.Fatal(err)
	}
	r.handle(event{kind: evCandidate, slot: 0, peak: 0.78})
	if r.watch == nil {
		t.Fatal("expected watchConfirm to be active")
	}
	r.handle(event{kind: evWakeEnd})
	r.drain()
	if r.phase != phaseListening || r.chimeHeld {
		t.Fatalf("watchConfirm after WAKE_WORD_END: phase=%s chimeHeld=%v, want listening and false", r.phase, r.chimeHeld)
	}
	if rec.count.Load() != 1 {
		t.Fatalf("watchConfirm chimes = %d, want 1", rec.count.Load())
	}
}

// With echo cancellation off (hold == true) and a held wake sound, endpoint detection must also
// stay held during the wait for Voice Support: a person who pauses for the default 6-window (0.6 s)
// End pause waiting for the wake sound must not trigger evSpokeEnd -> think() before the chime plays.
// Once the chime plays, both sounding and deafUntil are armed to the tone's end, and after the chime
// finishes the fresh detector handles a normal request (or saidCheck ends one spoken during the wait).
func TestWakeChimeAudioTimingWithoutAEC(t *testing.T) {
	t.Run("6-window pause waiting for chime does not end turn early", func(t *testing.T) {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Wake(0).Tone(config.ToneChirp); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().Cancel(false); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().DeviceEnds(true); err != nil {
			t.Fatal(err)
		}
		if !holdsForTone(0, false) {
			t.Fatal("holdsForTone(0, false) = false with Cancel(false) and ToneChirp, want true")
		}

		t0 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		var clockMu sync.Mutex
		fakeNow := t0
		clockCalls := 0
		armed := make(chan struct{})
		frameHeld := make(chan struct{})
		wasClock := clock
		clock = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			clockCalls++
			if clockCalls == 1 {
				close(armed)
			}
			if clockCalls == 2 {
				close(frameHeld)
			}
			return fakeNow
		}
		t.Cleanup(func() { clock = wasClock })

		// 2.0 s wake audio + 0.35 s post-wake speech (enough for Speech=3 windows) in pre.
		wakeSpeech, _ := voiced(2.0, -12)
		postSpeech, _ := voiced(0.35, -12)
		pre := append(append([]int16(nil), wakeSpeech...), postSpeech...)
		_, reqSpeech := voiced(0.5, -12)
		quiet := filledSamples(mic.FrameSamples, 0)

		c := &conversation{source: mic.New(), out: make(chan func() error, 4096), events: make(chan event, 64)}
		in := make(chan []int16)
		chimePlayed := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			c.pumpAudioChime(context.Background(), (&channels{}).backend(), 0, false, false, true, "turn-noaec",
				-1, 0, 0, pre, len(wakeSpeech), nil, true, chimePlayed, in)
		}()

		// Pause for 8 windows (0.8 s, exceeding the default 6-window / 0.6 s End pause) while
		// waiting for the wake sound: evSpokeEnd must NOT fire.
		for range 45 {
			in <- quiet
		}
		if hasSpokeEnd(c.events) {
			t.Fatal("end-of-speech fired during 6-window pause with AEC off while wake sound was still held")
		}

		// Chime plays: chimeNow() arms both sounding and deafUntil to toneEnds.
		close(chimePlayed)
		select {
		case <-armed:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for pump to arm sounding/deafUntil")
		}
		// A live frame during toneEnds is held back by sounding.
		in <- quiet
		select {
		case <-frameHeld:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for pump to hold during-chime frame")
		}
		if hasSpokeEnd(c.events) {
			t.Fatal("end-of-speech fired while held chime was still sounding")
		}

		// Advance past toneEnds: heardOut() resets ep; the person speaks their request and pauses
		// for the 6-window End pause, ending the turn normally.
		clockMu.Lock()
		fakeNow = t0.Add(toneEnds(0, false) + time.Millisecond)
		clockMu.Unlock()
		for _, f := range reqSpeech {
			in <- f
		}
		for range 40 {
			in <- quiet
		}
		close(in)
		<-done
		if !hasSpokeEnd(c.events) {
			t.Fatal("normal end-of-speech did not fire after held chime finished and request ended")
		}
	})

	t.Run("request spoken during wait ends via saidCheck after chime finishes", func(t *testing.T) {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Wake(0).Tone(config.ToneChirp); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().Cancel(false); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().DeviceEnds(true); err != nil {
			t.Fatal(err)
		}

		t0 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		var clockMu sync.Mutex
		fakeNow := t0
		clockCalls := 0
		armed := make(chan struct{})
		wasClock := clock
		clock = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			clockCalls++
			if clockCalls == 1 {
				close(armed)
			}
			return fakeNow
		}
		t.Cleanup(func() { clock = wasClock })

		wakeSpeech, _ := voiced(2.0, -12)
		_, cmdSpeech := voiced(0.5, -12)
		quiet := filledSamples(mic.FrameSamples, 0)

		c := &conversation{source: mic.New(), out: make(chan func() error, 4096), events: make(chan event, 64)}
		in := make(chan []int16)
		chimePlayed := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			c.pumpAudioChime(context.Background(), (&channels{}).backend(), 0, false, false, true, "turn-noaec-said",
				-1, 0, 0, wakeSpeech, len(wakeSpeech), nil, true, chimePlayed, in)
		}()

		for _, f := range cmdSpeech {
			in <- f
		}
		for range 45 {
			in <- quiet
		}
		if hasSpokeEnd(c.events) {
			t.Fatal("end-of-speech fired while wake sound was still held with AEC off")
		}

		close(chimePlayed)
		select {
		case <-armed:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for pump to arm sounding/deafUntil")
		}

		clockMu.Lock()
		fakeNow = t0.Add(toneEnds(0, false) + time.Millisecond)
		clockMu.Unlock()
		for range 180 {
			in <- quiet
		}
		close(in)
		<-done
		if !hasSpokeEnd(c.events) {
			t.Fatal("saidCheck did not fire after held chime finished with AEC off")
		}
	})
}

// willCheckWake mirrors start()'s busyAt duration clamp and minimum ring depth race-free so
// ChimeNow does not stay silent when start() would take the plain-start path anyway; and if
// conditions flip after a silent ChimeNow, start() still chimes immediately rather than losing
// the sound (#954).
func TestWakeChimeWillCheckWakeMatchesStart(t *testing.T) {
	t.Run("busyAt clamp lets ChimeNow play early", func(t *testing.T) {
		v, r, rec, _ := setupCheckedWakeRig(t)

		// Mic was busy on an evWatch tick: busyAt and busyAtNS record it.
		r.mu.Lock()
		r.busyMic = true
		r.mu.Unlock()
		r.handle(event{kind: evWatch})
		r.mu.Lock()
		r.busyMic = false
		// Less than watchTick + wakeAudioMin since busyAt: wakeAudioDuration returns 0.
		r.at = r.at.Add(watchTick + wakeAudioMin - 100*time.Millisecond)
		r.mu.Unlock()

		if chimed := v.ChimeNow(0); chimed.IsZero() {
			t.Fatal("ChimeNow returned zero while busyAt clamped wake audio below wakeAudioMin")
		}
		if rec.count.Load() != 1 {
			t.Fatalf("ChimeNow chimes while clamped = %d, want 1", rec.count.Load())
		}

		// Once busyAt is far enough in the past, willCheckWake holds the chime again.
		r.mu.Lock()
		r.at = r.at.Add(200 * time.Millisecond)
		r.mu.Unlock()
		if chimed := v.ChimeNow(0); !chimed.IsZero() {
			t.Fatalf("ChimeNow returned %v after busyAt cleared, want zero", chimed)
		}
		if rec.count.Load() != 1 {
			t.Fatalf("ChimeNow chimes after busyAt cleared = %d, want 1", rec.count.Load())
		}
	})

	t.Run("short ring lets ChimeNow play early", func(t *testing.T) {
		v, r, rec, _ := setupCheckedWakeRig(t)

		r.mu.Lock()
		r.ring = filledSamples(samplesIn(wakeAudioMin)-1, 200)
		r.mu.Unlock()
		if chimed := v.ChimeNow(0); chimed.IsZero() {
			t.Fatal("ChimeNow returned zero with ring below wakeAudioMin")
		}
		if rec.count.Load() != 1 {
			t.Fatalf("ChimeNow chimes with short ring = %d, want 1", rec.count.Load())
		}

		r.mu.Lock()
		r.ring = filledSamples(samplesIn(wakeAudioMin), 200)
		r.mu.Unlock()
		if chimed := v.ChimeNow(0); !chimed.IsZero() {
			t.Fatalf("ChimeNow returned %v with ring at wakeAudioMin, want zero", chimed)
		}
		if rec.count.Load() != 1 {
			t.Fatalf("ChimeNow chimes once ring reached wakeAudioMin = %d, want 1", rec.count.Load())
		}
	})

	t.Run("plain-start fallback after silent ChimeNow still chimes immediately", func(t *testing.T) {
		v, r, rec, _ := setupCheckedWakeRig(t)
		if chimed := v.ChimeNow(0); !chimed.IsZero() {
			t.Fatalf("ChimeNow returned %v, want zero", chimed)
		}
		// Conditions flip between detection and turn open (e.g. wakeWordAudio turned off).
		r.wakeWordAudio.Store(false)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		if rec.count.Load() != 1 || r.chimeHeld {
			t.Fatalf("after fallback: chimes=%d chimeHeld=%v, want 1 and false", rec.count.Load(), r.chimeHeld)
		}
	})
}

// Unchecked turns chime at the old position in start() — before waitWakeTail, history subscription,
// and queueing the start send. Checked turns that fall back to a plain start (short ring or busyAt
// clamp) chime immediately at the fallback before queueing the plain start (#954).
func TestWakeChimeOrderInStart(t *testing.T) {
	recordOrder := func(t *testing.T, r *wakeRig) *[]string {
		t.Helper()
		var mu sync.Mutex
		var steps []string
		add := func(s string) {
			mu.Lock()
			steps = append(steps, s)
			mu.Unlock()
		}

		wasChime := wakeChime
		wakeChime = func(int, bool) {
			if len(r.out) != 0 {
				add("chime-after-out")
			} else {
				add("chime")
			}
		}
		t.Cleanup(func() { wakeChime = wasChime })

		wasWait := waitWakeTail
		waitWakeTail = func(d time.Duration) {
			add("waitWakeTail")
			wasWait(d)
		}
		t.Cleanup(func() { waitWakeTail = wasWait })

		origListen := r.listen
		r.listen = func(name string, d time.Duration) (<-chan []int16, []int16, func()) {
			add("listen")
			return origListen(name, d)
		}
		return &steps
	}

	t.Run("unchecked wake chimes before listen and start send", func(t *testing.T) {
		_, r, _, _ := setupCheckedWakeRig(t)
		r.wakeWordAudio.Store(false)
		steps := recordOrder(t, r)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		if len(*steps) == 0 || (*steps)[0] != "chime" {
			t.Fatalf("order = %v, want chime first before listen and start send", *steps)
		}
	})

	t.Run("add-on wake with wakeWordAudio on chimes before waitWakeTail, listen, and start send", func(t *testing.T) {
		v, r, _, _ := setupCheckedWakeRig(t)
		v.setActiveWakeWords([]string{"addon_custom:alexa"})
		steps := recordOrder(t, r)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		if len(*steps) < 3 || (*steps)[0] != "chime" || (*steps)[1] != "waitWakeTail" || (*steps)[2] != "listen" {
			t.Fatalf("order = %v, want [chime waitWakeTail listen ...]", *steps)
		}
		if r.chimeHeld {
			t.Fatal("add-on wake held chime, want false")
		}
	})

	t.Run("short-ring fallback chimes immediately before queueing plain start", func(t *testing.T) {
		_, r, _, _ := setupCheckedWakeRig(t)
		r.ring = filledSamples(mic.Rate/4, 200)
		steps := recordOrder(t, r)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		if len(*steps) < 3 || (*steps)[0] != "waitWakeTail" || (*steps)[1] != "listen" || (*steps)[2] != "chime" {
			t.Fatalf("order = %v, want [waitWakeTail listen chime ...]", *steps)
		}
		if r.chimeHeld || len(r.plainStarts) != 1 || len(r.wakeStarts) != 0 {
			t.Fatalf("fallback: chimeHeld=%v plainStarts=%d wakeStarts=%d, want false/1/0",
				r.chimeHeld, len(r.plainStarts), len(r.wakeStarts))
		}
	})

	t.Run("busyAt clamp fallback chimes immediately without waitWakeTail before queueing plain start", func(t *testing.T) {
		_, r, _, _ := setupCheckedWakeRig(t)
		r.mu.Lock()
		r.busyMic = true
		r.mu.Unlock()
		r.handle(event{kind: evWatch})
		r.mu.Lock()
		r.busyMic = false
		r.at = r.at.Add(watchTick)
		r.mu.Unlock()

		steps := recordOrder(t, r)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		if len(*steps) == 0 || (*steps)[0] != "chime" {
			t.Fatalf("order = %v, want chime first without waitWakeTail before plain start", *steps)
		}
		if r.waited != 0 || r.chimeHeld || len(r.plainStarts) != 1 || len(r.wakeStarts) != 0 {
			t.Fatalf("busyAt fallback: waited=%v chimeHeld=%v plainStarts=%d wakeStarts=%d, want 0/false/1/0",
				r.waited, r.chimeHeld, len(r.plainStarts), len(r.wakeStarts))
		}
	})
}
