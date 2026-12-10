package voice

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// followUpRig builds a thinking conversation ready to play a reply and open a follow-up turn,
// recording each follow-up turn's requested microphone history and open time.
func followUpRig(t *testing.T, delivery config.Delivery, followUpTone config.Tone, cancel, preroll bool) (
	c *conversation,
	gotHistory func() (time.Duration, time.Time),
	chimes *int,
) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).Delivery(delivery); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).Tone(config.ToneHA); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).FollowUpTone(followUpTone); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Microphone().Cancel(cancel); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Microphone().PrerollWithSound(preroll); err != nil {
		t.Fatal(err)
	}

	var audible int
	wasChime := wakeChime
	wakeChime = func(slot int, followUp bool) {
		if wakeword.Tones(slot, followUp) {
			audible++
		}
	}
	t.Cleanup(func() { wakeChime = wasChime })
	chimes = &audible
	c = newConversation(&esphome.VoiceSatellite{ActiveWakeWords: []string{"hey_jarvis"}})
	c.claim = c.leds.Claim(led.PriorityTurn)
	c.ha.ready = func() bool { return true }
	c.ha.start = func(string) error { return nil }
	c.ha.finished = func(bool) error { return nil }

	var mu sync.Mutex
	var hist time.Duration
	var openedAt time.Time
	listened := make(chan struct{}, 4)
	c.listen = func(_ string, d time.Duration) (<-chan []int16, []int16, func()) {
		mu.Lock()
		hist = d
		openedAt = time.Now()
		mu.Unlock()
		select {
		case listened <- struct{}{}:
		default:
		}
		ch := make(chan []int16)
		return ch, make([]int16, samplesIn(d)), func() {}
	}

	t.Cleanup(func() {
		c.handle(event{kind: evCancel})
		streams.Wait()
		c.claim.Release()
	})

	c.think()
	return c, func() (time.Duration, time.Time) {
		select {
		case <-listened:
		case <-time.After(2 * time.Second):
			t.Fatal("follow-up turn never started listening")
		}
		mu.Lock()
		defer mu.Unlock()
		return hist, openedAt
	}, chimes
}

// When Home Assistant asks a follow-up with FollowUpTone=None and reply delivery Whole file (#960),
// the follow-up turn must open promptly after the question drains and send microphone history from
// the moment the question finished sounding — neither losing the first words of an immediate answer
// nor reaching back into the device's own question.
func TestFollowUpOpensPromptlyAndCapturesImmediateAnswer(t *testing.T) {
	for _, delivery := range []config.Delivery{config.DeliveryWhole, config.DeliveryStream} {
		t.Run(string(delivery), func(t *testing.T) {
			c, gotHistory, chimes := followUpRig(t, delivery, config.ToneNone, true, true)
			url, release := heldSpeechAt(t, speaker.Rate)
			close(release)

			c.handle(event{kind: evContinue})
			c.handle(event{kind: evReplyText, text: "Soll ich die Musik ausschalten?"})
			c.handle(event{kind: evReplyURL, url: url})

			ev := next(t, c, evPlayed)
			c.handle(ev)
			if c.phase != phaseListening || !c.followUp {
				t.Fatalf("after evPlayed: phase=%s followUp=%v, want listening follow-up", c.phase, c.followUp)
			}
			if *chimes != 0 {
				t.Errorf("follow-up with ToneNone chimed %d times, want 0", *chimes)
			}

			hist, openedAt := gotHistory()
			sinceQuiet := openedAt.Sub(ev.at)
			if sinceQuiet > 300*time.Millisecond {
				t.Fatalf("follow-up opened %v after queue drained, want under 300ms", sinceQuiet)
			}

			outLag := c.speaker.Latency()
			// Must not reach back before the reply finished sounding at the speaker.
			maxClean := max(sinceQuiet-outLag-captureLag, 0) + 25*time.Millisecond
			if hist > maxClean {
				t.Errorf("history %v reaches back into the reply (sinceQuiet=%v, outLag=%v, maxClean=%v)",
					hist, sinceQuiet, outLag, maxClean)
			}
			// Must cover everything after the reply finished sounding so immediate speech is not lost.
			uncovered := sinceQuiet - hist
			if maxUncovered := outLag + captureLag + 25*time.Millisecond; uncovered > maxUncovered {
				t.Errorf("follow-up lost %v after queue drained (sinceQuiet=%v, history=%v, want uncovered <= %v)",
					uncovered, sinceQuiet, hist, maxUncovered)
			}
		})
	}
}

// Without the echo canceller, a silent follow-up must stay clear of HardwareTail so the device's own
// reply and room tail are never sent as the user's answer (#960).
func TestFollowUpWithoutCancellerDoesNotReachIntoReply(t *testing.T) {
	c, gotHistory, _ := followUpRig(t, config.DeliveryWhole, config.ToneNone, false, true)
	url, release := heldSpeechAt(t, speaker.Rate)
	close(release)

	c.handle(event{kind: evContinue})
	c.handle(event{kind: evReplyText, text: "Alles klar?"})
	c.handle(event{kind: evReplyURL, url: url})

	ev := next(t, c, evPlayed)
	c.handle(ev)
	hist, openedAt := gotHistory()
	sinceQuiet := openedAt.Sub(ev.at)

	maxSafe := max(sinceQuiet-speaker.HardwareTail-captureLag, 0) + 25*time.Millisecond
	if hist > maxSafe {
		t.Fatalf("without echo canceller, follow-up history %v reached into HardwareTail (sinceQuiet=%v, maxSafe=%v)",
			hist, sinceQuiet, maxSafe)
	}
}

// When the follow-up tone is on, behavior stays the same: the tone plays as the turn opens, without
// the echo canceller history is held back and live audio waits out the tone, and with pre-roll on it
// still never reaches back into the device's own reply (#960).
func TestFollowUpWithToneKeepsToneBeforeListening(t *testing.T) {
	t.Run("without canceller holds for tone", func(t *testing.T) {
		c, gotHistory, chimes := followUpRig(t, config.DeliveryWhole, config.ToneHA, false, false)
		url, release := heldSpeechAt(t, speaker.Rate)
		close(release)

		c.handle(event{kind: evContinue})
		c.handle(event{kind: evReplyText, text: "Noch etwas?"})
		c.handle(event{kind: evReplyURL, url: url})

		ev := next(t, c, evPlayed)
		c.handle(ev)
		if *chimes != 1 {
			t.Fatalf("follow-up with ToneHA chimed %d times, want 1", *chimes)
		}
		if !holdsForTone(0, true) {
			t.Fatal("expected holdsForTone=true when follow-up tone is on and canceller is off")
		}
		hist, _ := gotHistory()
		if hist != 0 {
			t.Errorf("history = %v, want 0 with follow-up tone on and canceller off", hist)
		}
	})

	t.Run("with canceller and preroll off sends no history", func(t *testing.T) {
		c, gotHistory, chimes := followUpRig(t, config.DeliveryWhole, config.ToneHA, true, false)
		url, release := heldSpeechAt(t, speaker.Rate)
		close(release)

		c.handle(event{kind: evContinue})
		c.handle(event{kind: evReplyText, text: "Noch etwas?"})
		c.handle(event{kind: evReplyURL, url: url})

		ev := next(t, c, evPlayed)
		c.handle(ev)
		if *chimes != 1 {
			t.Fatalf("follow-up with ToneHA chimed %d times, want 1", *chimes)
		}
		hist, _ := gotHistory()
		if hist != 0 {
			t.Errorf("history = %v, want 0 with follow-up tone on and preroll off", hist)
		}
	})

	t.Run("with canceller and preroll on clamps to post-reply audio", func(t *testing.T) {
		c, gotHistory, chimes := followUpRig(t, config.DeliveryWhole, config.ToneHA, true, true)
		url, release := heldSpeechAt(t, speaker.Rate)
		close(release)

		c.handle(event{kind: evContinue})
		c.handle(event{kind: evReplyText, text: "Noch etwas?"})
		c.handle(event{kind: evReplyURL, url: url})

		ev := next(t, c, evPlayed)
		c.handle(ev)
		if *chimes != 1 {
			t.Fatalf("follow-up with ToneHA chimed %d times, want 1", *chimes)
		}
		hist, openedAt := gotHistory()
		sinceQuiet := openedAt.Sub(ev.at)
		maxClean := min(mic.History, max(sinceQuiet-c.speaker.Latency()-captureLag, 0)) + 25*time.Millisecond
		if hist > maxClean {
			t.Errorf("follow-up with tone+preroll history %v reached back into reply (sinceQuiet=%v, maxClean=%v)",
				hist, sinceQuiet, maxClean)
		}
	})
}

// Canceling or interrupting a reply that asked for a follow-up must not open a follow-up turn, and a
// duplicate evPlayed must not open a second turn.
func TestFollowUpDoesNotDoubleOpen(t *testing.T) {
	t.Run("canceled clears pending follow-up", func(t *testing.T) {
		c, _, _ := followUpRig(t, config.DeliveryWhole, config.ToneNone, true, true)
		url, _ := heldSpeechAt(t, speaker.Rate) // held open so cancel wins
		c.handle(event{kind: evContinue})
		c.handle(event{kind: evReplyText, text: "Ausschalten?"})
		c.handle(event{kind: evReplyURL, url: url})
		settle(c, 50*time.Millisecond)
		c.handle(event{kind: evCancel})
		if c.phase != phaseIdle || c.pending != nil {
			t.Fatalf("after cancel: phase=%s pending=%v, want idle and nil", c.phase, c.pending)
		}
	})

	t.Run("duplicate evPlayed does not reopen", func(t *testing.T) {
		c, gotHistory, _ := followUpRig(t, config.DeliveryWhole, config.ToneNone, true, true)
		url, release := heldSpeechAt(t, speaker.Rate)
		close(release)
		c.handle(event{kind: evContinue})
		c.handle(event{kind: evReplyText, text: "Ausschalten?"})
		c.handle(event{kind: evReplyURL, url: url})

		ev := next(t, c, evPlayed)
		c.handle(ev)
		_, _ = gotHistory()
		firstID := c.turn.ID()

		c.handle(ev) // duplicate evPlayed while already listening
		if c.phase != phaseListening || c.turn.ID() != firstID || c.followUps != 1 {
			t.Fatalf("duplicate evPlayed changed turn: phase=%s id=%s followUps=%d", c.phase, c.turn.ID(), c.followUps)
		}
	})
}

// followUpHistory anchors the follow-up turn's pre-roll strictly to the end of the spoken reply:
// covering any gap up to mic.Held (even past mic.History when the turn opens late) without ever
// reaching back into the reply's own audio, honoring HardwareTail when the echo canceller is off,
// and preserving the wake-sound rules when a follow-up tone plays.
func TestFollowUpHistoryBoundaries(t *testing.T) {
	dotOut := 86 * time.Millisecond
	showOut := 65 * time.Millisecond

	cases := []struct {
		name     string
		tone     config.Tone
		cancel   bool
		preroll  bool
		sinceEnd time.Duration
		output   time.Duration
		want     time.Duration
	}{
		{
			name:     "dot whole file silent follow-up with canceller",
			tone:     config.ToneNone,
			cancel:   true,
			preroll:  true,
			sinceEnd: 250 * time.Millisecond, // 100 ms Tail + 150 ms HardwareTail
			output:   dotOut,
			want:     250*time.Millisecond - dotOut - captureLag,
		},
		{
			name:     "dot streamed silent follow-up with canceller",
			tone:     config.ToneNone,
			cancel:   true,
			preroll:  true,
			sinceEnd: 150 * time.Millisecond, // 0 ms Tail + 150 ms HardwareTail
			output:   dotOut,
			want:     150*time.Millisecond - dotOut - captureLag,
		},
		{
			name:     "delayed follow-up exceeds mic.History and still starts at reply end",
			tone:     config.ToneNone,
			cancel:   true,
			preroll:  false,
			sinceEnd: 500 * time.Millisecond,
			output:   dotOut,
			want:     500*time.Millisecond - dotOut - captureLag,
		},
		{
			name:     "silent follow-up without canceller stays clear of HardwareTail",
			tone:     config.ToneNone,
			cancel:   false,
			preroll:  true,
			sinceEnd: 250 * time.Millisecond,
			output:   showOut,
			want:     250*time.Millisecond - speaker.HardwareTail - captureLag,
		},
		{
			name:     "streamed silent follow-up without canceller sends zero inside HardwareTail",
			tone:     config.ToneNone,
			cancel:   false,
			preroll:  true,
			sinceEnd: 150 * time.Millisecond,
			output:   dotOut,
			want:     0,
		},
		{
			name:     "follow-up tone on with canceller and preroll off sends zero",
			tone:     config.ToneHA,
			cancel:   true,
			preroll:  false,
			sinceEnd: 250 * time.Millisecond,
			output:   dotOut,
			want:     0,
		},
		{
			name:     "follow-up tone on with canceller and preroll on clamps to post-reply audio",
			tone:     config.ToneHA,
			cancel:   true,
			preroll:  true,
			sinceEnd: 250 * time.Millisecond,
			output:   dotOut,
			want:     250*time.Millisecond - dotOut - captureLag,
		},
		{
			name:     "follow-up tone on with canceller and preroll on caps at mic.History",
			tone:     config.ToneHA,
			cancel:   true,
			preroll:  true,
			sinceEnd: 600 * time.Millisecond,
			output:   dotOut,
			want:     mic.History,
		},
		{
			name:     "follow-up tone on without canceller sends zero",
			tone:     config.ToneHA,
			cancel:   false,
			preroll:  true,
			sinceEnd: 600 * time.Millisecond,
			output:   dotOut,
			want:     0,
		},
		{
			name:     "very late follow-up caps at mic.Held",
			tone:     config.ToneNone,
			cancel:   true,
			preroll:  true,
			sinceEnd: time.Minute,
			output:   dotOut,
			want:     mic.Held,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config.Use(filepath.Join(t.TempDir(), "state.json"))
			_ = config.Set().Wake(0).Tone(config.ToneHA)
			_ = config.Set().Wake(0).FollowUpTone(tc.tone)
			_ = config.Set().Microphone().Cancel(tc.cancel)
			_ = config.Set().Microphone().PrerollWithSound(tc.preroll)

			if got := followUpHistory(0, true, tc.sinceEnd, tc.output); got != tc.want {
				t.Errorf("followUpHistory = %v, want %v", got, tc.want)
			}
		})
	}
}
