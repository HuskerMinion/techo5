package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// shortSpeechAt serves d of mono silence WAV at rate once release is closed.
func shortSpeechAt(t *testing.T, rate int, d time.Duration) (url string, release chan struct{}) {
	t.Helper()
	release = make(chan struct{})
	samples := int(d/time.Millisecond) * rate / 1000
	pcm := make([]byte, samples*2)
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+len(pcm)))
	b.WriteString("WAVEfmt ")
	binary.Write(&b, binary.LittleEndian, uint32(16))
	binary.Write(&b, binary.LittleEndian, uint16(1)) // PCM
	binary.Write(&b, binary.LittleEndian, uint16(1)) // mono
	binary.Write(&b, binary.LittleEndian, uint32(rate))
	binary.Write(&b, binary.LittleEndian, uint32(rate*2))
	binary.Write(&b, binary.LittleEndian, uint16(2))
	binary.Write(&b, binary.LittleEndian, uint16(16))
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(len(pcm)))
	b.Write(pcm)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Write(b.Bytes())
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return srv.URL + "/reply.wav", release
}

// followUpRig builds a thinking conversation backed by a buffered, paced speaker so queued speech
// and media.Tail drain over time like real hardware, recording each follow-up turn's requested
// microphone history and open time.
func followUpRig(t *testing.T, delivery config.Delivery, followUpTone config.Tone, cancel, preroll bool) (
	c *conversation,
	gotHistory func() (time.Duration, time.Time),
	chimes *int,
) {
	t.Helper()
	return followUpRigWithLatency(t, delivery, followUpTone, cancel, preroll, 0)
}

func followUpRigWithLatency(t *testing.T, delivery config.Delivery, followUpTone config.Tone, cancel, preroll bool, latency time.Duration) (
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

	p := speaker.NewBuffered(latency)
	t.Cleanup(func() { _ = p.Close() })

	c = newConversation(&esphome.VoiceSatellite{ActiveWakeWords: []string{"hey_jarvis"}})
	c.speaker = p
	c.sound = speaker.NewDriver(p)
	c.claim = c.leds.Claim(led.PriorityTurn)
	c.ha.ready = func() bool { return true }
	c.ha.start = func(string) error { return nil }
	c.ha.stop = func() error { return nil }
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
			url, release := shortSpeechAt(t, speaker.Rate, 250*time.Millisecond)
			close(release)

			c.handle(event{kind: evContinue})
			c.handle(event{kind: evReplyText, text: "Soll ich die Musik ausschalten?"})
			c.handle(event{kind: evReplyURL, url: url})

			ev := next(t, c, evPlayed)
			if ev.replyEnd.IsZero() {
				t.Fatal("evPlayed missing replyEnd")
			}
			tail := ev.at.Sub(ev.replyEnd)
			if delivery == config.DeliveryWhole {
				if tail < 50*time.Millisecond || tail > time.Duration(media.Tail)*time.Millisecond {
					t.Fatalf("DeliveryWhole tail = %v, want in [50ms, %dms]", tail, media.Tail)
				}
			} else if tail != 0 {
				t.Fatalf("DeliveryStream tail = %v, want 0", tail)
			}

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

			sinceEnd := openedAt.Sub(ev.replyEnd)
			outLag := c.speaker.Latency()
			// Must not reach back before the reply finished sounding at the speaker.
			maxClean := max(sinceEnd-outLag-captureLag, 0) + 25*time.Millisecond
			if hist > maxClean {
				t.Errorf("history %v reaches back into the reply (sinceEnd=%v, outLag=%v, maxClean=%v)",
					hist, sinceEnd, outLag, maxClean)
			}
			// Must cover everything after the reply finished sounding so immediate speech is not lost.
			uncovered := sinceEnd - hist
			if maxUncovered := outLag + captureLag + 25*time.Millisecond; uncovered > maxUncovered {
				t.Errorf("follow-up lost %v after reply ended (sinceEnd=%v, history=%v, want uncovered <= %v)",
					uncovered, sinceEnd, hist, maxUncovered)
			}
		})
	}
}

// usualLatency skips a test that counts on the speaker's latency being under HardwareTail, as it is on every
// board but the Iris: there the clean part starts later, which the tests of a longer latency cover.
func usualLatency(t *testing.T) {
	t.Helper()
	if speaker.DefaultLatency >= speaker.HardwareTail {
		t.Skip("this board's playback ring is longer than HardwareTail")
	}
}

// Without the echo canceller, a silent follow-up must stay clear of HardwareTail so the device's own
// reply and room tail are never sent as the user's answer (#960). On whole-file playback, tail
// subtraction still recovers clean history captured after HardwareTail.
func TestFollowUpWithoutCancellerDoesNotReachIntoReply(t *testing.T) {
	usualLatency(t)
	c, gotHistory, _ := followUpRig(t, config.DeliveryWhole, config.ToneNone, false, true)
	url, release := shortSpeechAt(t, speaker.Rate, 250*time.Millisecond)
	close(release)

	c.handle(event{kind: evContinue})
	c.handle(event{kind: evReplyText, text: "Alles klar?"})
	c.handle(event{kind: evReplyURL, url: url})

	ev := next(t, c, evPlayed)
	if tail := ev.at.Sub(ev.replyEnd); tail < 50*time.Millisecond || tail > time.Duration(media.Tail)*time.Millisecond {
		t.Fatalf("DeliveryWhole tail = %v, want in [50ms, %dms]", tail, media.Tail)
	}
	c.handle(ev)
	hist, openedAt := gotHistory()
	sinceEnd := openedAt.Sub(ev.replyEnd)

	outLag := max(c.speaker.Latency(), speaker.HardwareTail)
	maxSafe := max(sinceEnd-outLag-captureLag, 0) + 25*time.Millisecond
	if hist > maxSafe {
		t.Fatalf("without echo canceller, follow-up history %v reached into HardwareTail (sinceEnd=%v, maxSafe=%v)",
			hist, sinceEnd, maxSafe)
	}
	if hist <= 0 {
		t.Fatalf("without echo canceller on whole-file reply, expected positive clean history after tail+HardwareTail (sinceEnd=%v)", sinceEnd)
	}
}

// When the follow-up tone is on, behavior stays the same: the tone plays as the turn opens, without
// the echo canceller history is held back and live audio waits out the tone, and with pre-roll on it
// still never reaches back into the device's own reply (#960).
func TestFollowUpWithToneKeepsToneBeforeListening(t *testing.T) {
	t.Run("without canceller holds for tone", func(t *testing.T) {
		c, gotHistory, chimes := followUpRig(t, config.DeliveryWhole, config.ToneHA, false, false)
		url, release := shortSpeechAt(t, speaker.Rate, 250*time.Millisecond)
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
		url, release := shortSpeechAt(t, speaker.Rate, 250*time.Millisecond)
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
		url, release := shortSpeechAt(t, speaker.Rate, 250*time.Millisecond)
		close(release)

		c.handle(event{kind: evContinue})
		c.handle(event{kind: evReplyText, text: "Noch etwas?"})
		c.handle(event{kind: evReplyURL, url: url})

		ev := next(t, c, evPlayed)
		if tail := ev.at.Sub(ev.replyEnd); tail < 50*time.Millisecond || tail > time.Duration(media.Tail)*time.Millisecond {
			t.Fatalf("DeliveryWhole tail = %v, want in [50ms, %dms]", tail, media.Tail)
		}
		c.handle(ev)
		if *chimes != 1 {
			t.Fatalf("follow-up with ToneHA chimed %d times, want 1", *chimes)
		}
		hist, openedAt := gotHistory()
		sinceEnd := openedAt.Sub(ev.replyEnd)
		maxClean := min(mic.History, max(sinceEnd-c.speaker.Latency()-captureLag, 0)) + 25*time.Millisecond
		if hist > maxClean {
			t.Errorf("follow-up with tone+preroll history %v reached back into reply (sinceEnd=%v, maxClean=%v)",
				hist, sinceEnd, maxClean)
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

	t.Run("preempted during buffered playback does not post evPlayed or open follow-up", func(t *testing.T) {
		c, _, _ := followUpRig(t, config.DeliveryWhole, config.ToneNone, true, true)
		url, release := shortSpeechAt(t, speaker.Rate, 500*time.Millisecond)
		close(release)

		c.handle(event{kind: evContinue})
		c.handle(event{kind: evReplyText, text: "Ausschalten?"})
		c.handle(event{kind: evReplyURL, url: url})
		c.handle(next(t, c, evPlaying))

		// Let c.play finish queueing speech + media.Tail and enter driver.await while audio is still
		// draining from the speaker queue.
		time.Sleep(20 * time.Millisecond)
		if q := c.speaker.Queued(); q == 0 {
			t.Fatal("speaker queue already empty before preemption; test did not exercise await preemption")
		}

		other := c.sound.ClaimSpeech("announce", func(context.Context, *speaker.Player) error { return nil })
		<-other.Done()

		deadline := time.After(2 * time.Second)
		gotCutOff := false
		for !gotCutOff {
			select {
			case e := <-c.events:
				if e.kind == evPlayed {
					t.Fatalf("preempted reply unexpectedly posted evPlayed: %+v", e)
				}
				c.handle(e)
				if e.kind == evCutOff {
					gotCutOff = true
				}
			case <-deadline:
				t.Fatal("timed out waiting for evCutOff after preemption")
			}
		}
		if c.phase != phaseIdle || c.pending != nil {
			t.Fatalf("after preemption: phase=%s pending=%v, want idle and nil", c.phase, c.pending)
		}
		// Ensure no late evPlayed arrives after evCutOff.
		end := time.After(200 * time.Millisecond)
		for {
			select {
			case e := <-c.events:
				if e.kind == evPlayed {
					t.Fatalf("late evPlayed arrived after preemption: %+v", e)
				}
				c.handle(e)
			case <-end:
				if c.phase != phaseIdle {
					t.Fatalf("phase after preemption settle = %s, want idle", c.phase)
				}
				return
			}
		}
	})

	t.Run("duplicate evPlayed does not reopen", func(t *testing.T) {
		c, gotHistory, _ := followUpRig(t, config.DeliveryWhole, config.ToneNone, true, true)
		url, release := shortSpeechAt(t, speaker.Rate, 250*time.Millisecond)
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

// Without echo cancellation and with FollowUpTone=None, live microphone frames captured inside
// HardwareTail (or before speaker playback finishes when output latency + captureLag > HardwareTail)
// must be held back until replyEnd + clearLag + captureLag (#960). With echo cancellation on and
// normal output latency, ClaimSpeech's HardwareTail wait already clears that point and live frames
// go through immediately.
func TestFollowUpLiveAudioHeldUntilClear(t *testing.T) {
	t.Run("without canceller holds captureLag on streamed follow-up", func(t *testing.T) {
		usualLatency(t)
		c, _, _ := followUpRig(t, config.DeliveryStream, config.ToneNone, false, true)
		c.handle(event{kind: evCancel})
		streams.Wait()

		t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		c.now = func() time.Time { return t0 }

		var mu sync.Mutex
		calls := 0
		wasClock := clock
		clock = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			calls++
			switch calls {
			case 1:
				return t0 // sets sounding = t0 + captureLag
			case 2:
				return t0.Add(10 * time.Millisecond) // frame 1: still inside HardwareTail + captureLag
			case 3:
				return t0.Add(captureLag - time.Millisecond) // frame 2: 1 ms before clear
			default:
				return t0.Add(captureLag) // frame 3+: clear
			}
		}
		t.Cleanup(func() { clock = wasClock })

		var gotHist time.Duration
		var sent []byte
		c.ha.send = func(d, _ []byte) error {
			mu.Lock()
			sent = append(sent, d...)
			mu.Unlock()
			return nil
		}
		c.listen = func(_ string, d time.Duration) (<-chan []int16, []int16, func()) {
			gotHist = d
			ch := make(chan []int16, 4)
			ch <- filledSamples(mic.FrameSamples, 100)
			ch <- filledSamples(mic.FrameSamples, 200)
			ch <- filledSamples(mic.FrameSamples, 300)
			ch <- filledSamples(mic.FrameSamples, 400)
			close(ch)
			return ch, nil, func() {}
		}

		if !c.start(nextTurn{slot: 0, followUp: true, replyEnd: t0.Add(-speaker.HardwareTail)}) {
			t.Fatal("follow-up turn did not start")
		}
		streams.Wait()
		for len(c.out) > 0 {
			_ = (<-c.out)()
		}

		if gotHist != 0 {
			t.Fatalf("history = %v, want 0", gotHist)
		}
		want := append(pcm(filledSamples(mic.FrameSamples, 300)), pcm(filledSamples(mic.FrameSamples, 400))...)
		if !bytes.Equal(sent, want) {
			t.Fatalf("sent %d bytes, want %d (only frames at/after replyEnd+HardwareTail+captureLag)", len(sent), len(want))
		}
	})

	t.Run("without canceller holds live frames when output latency exceeds HardwareTail", func(t *testing.T) {
		const highLatency = 260 * time.Millisecond
		c, _, _ := followUpRigWithLatency(t, config.DeliveryStream, config.ToneNone, false, true, highLatency)

		liveCh := make(chan []int16, 4)
		var closeOnce sync.Once
		closeLive := func() { closeOnce.Do(func() { close(liveCh) }) }
		t.Cleanup(closeLive)

		var mu sync.Mutex
		var gotHist time.Duration
		var sent []byte
		listened := make(chan struct{}, 1)
		c.ha.send = func(d, _ []byte) error {
			mu.Lock()
			sent = append(sent, d...)
			mu.Unlock()
			return nil
		}
		c.listen = func(_ string, d time.Duration) (<-chan []int16, []int16, func()) {
			mu.Lock()
			gotHist = d
			mu.Unlock()
			// Frame 1 arrives immediately while reply audio is still playing out of the speaker ring.
			liveCh <- filledSamples(mic.FrameSamples, 100)
			select {
			case listened <- struct{}{}:
			default:
			}
			return liveCh, nil, func() {}
		}

		url, release := shortSpeechAt(t, speaker.Rate, 250*time.Millisecond)
		close(release)
		c.handle(event{kind: evContinue})
		c.handle(event{kind: evReplyText, text: "Alles klar?"})
		c.handle(event{kind: evReplyURL, url: url})

		ev := next(t, c, evPlayed)
		c.handle(ev)
		select {
		case <-listened:
		case <-time.After(2 * time.Second):
			t.Fatal("follow-up turn never started listening")
		}
		mu.Lock()
		h := gotHist
		mu.Unlock()
		if h != 0 {
			t.Fatalf("history = %v, want 0 when output latency exceeds HardwareTail", h)
		}

		// Wait until replyEnd + highLatency + captureLag has passed, then send frame 2.
		if wait := time.Until(ev.replyEnd.Add(highLatency + captureLag + 80*time.Millisecond)); wait > 0 {
			time.Sleep(wait)
		}
		liveCh <- filledSamples(mic.FrameSamples, 200)
		closeLive()
		streams.Wait()
		for len(c.out) > 0 {
			_ = (<-c.out)()
		}

		want := pcm(filledSamples(mic.FrameSamples, 200))
		if !bytes.Equal(sent, want) {
			t.Fatalf("sent %d bytes, want %d (early frame inside output latency must be held back)", len(sent), len(want))
		}
	})

	t.Run("with canceller and standard latency forwards immediate live frames", func(t *testing.T) {
		usualLatency(t)
		c, _, _ := followUpRig(t, config.DeliveryStream, config.ToneNone, true, true)
		c.handle(event{kind: evCancel})
		streams.Wait()

		t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		c.now = func() time.Time { return t0 }
		wasClock := clock
		clock = func() time.Time { return t0 }
		t.Cleanup(func() { clock = wasClock })

		var mu sync.Mutex
		var gotHist time.Duration
		var sent []byte
		c.ha.send = func(d, _ []byte) error {
			mu.Lock()
			sent = append(sent, d...)
			mu.Unlock()
			return nil
		}
		c.listen = func(_ string, d time.Duration) (<-chan []int16, []int16, func()) {
			gotHist = d
			ch := make(chan []int16, 1)
			ch <- filledSamples(mic.FrameSamples, 300)
			close(ch)
			return ch, filledSamples(samplesIn(d), 50), func() {}
		}

		if !c.start(nextTurn{slot: 0, followUp: true, replyEnd: t0.Add(-speaker.HardwareTail)}) {
			t.Fatal("follow-up turn did not start")
		}
		streams.Wait()
		for len(c.out) > 0 {
			_ = (<-c.out)()
		}

		if gotHist <= 0 {
			t.Fatalf("history = %v, want > 0 with canceller on and standard latency", gotHist)
		}
		want := append(pcm(filledSamples(samplesIn(gotHist), 50)), pcm(filledSamples(mic.FrameSamples, 300))...)
		if !bytes.Equal(sent, want) {
			t.Fatalf("sent %d bytes, want %d (history + immediate live frame with AEC on)", len(sent), len(want))
		}
	})
}

// An announcement with StartConversation sets event.replyEnd only when media actually played on this
// speaker (#960): when both media IDs are empty, replyEnd stays zero so the turn uses historyFor
// instead of truncating pre-roll through followUpHistory.
func TestAnnounceReplyEndMatchesPlayback(t *testing.T) {
	t.Run("empty media IDs leave replyEnd zero", func(t *testing.T) {
		c, gotHistory, _ := followUpRig(t, config.DeliveryWhole, config.ToneNone, false, true)
		if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
			t.Fatal(err)
		}
		c.handle(event{kind: evCancel})
		streams.Wait()

		c.announce(esphome.Announce{Text: "Still there?", StartConversation: true})
		ev := next(t, c, evStart)
		if !ev.replyEnd.IsZero() {
			t.Fatalf("empty announcement set replyEnd = %v, want zero", ev.replyEnd)
		}

		c.handle(ev)
		hist, _ := gotHistory()
		if hist != mic.History {
			t.Fatalf("history after empty announcement = %v, want %v (historyFor)", hist, mic.History)
		}
	})

	t.Run("played media sets replyEnd before quiet by tail", func(t *testing.T) {
		c, _, _ := followUpRig(t, config.DeliveryWhole, config.ToneNone, true, true)
		c.handle(event{kind: evCancel})
		streams.Wait()

		url, release := shortSpeechAt(t, speaker.Rate, 250*time.Millisecond)
		close(release)
		c.announce(esphome.Announce{MediaID: url, Text: "Still there?", StartConversation: true})

		ev := next(t, c, evStart)
		if ev.replyEnd.IsZero() {
			t.Fatal("played announcement left replyEnd zero")
		}
		// ev.at is taken right after HardwareTail; replyEnd is quiet - tail, so ev.at - replyEnd
		// covers both HardwareTail and the subtracted media.Tail.
		if sinceEnd := ev.at.Sub(ev.replyEnd); sinceEnd < speaker.HardwareTail+50*time.Millisecond {
			t.Fatalf("ev.at - replyEnd = %v, want >= %v (HardwareTail + tail)",
				sinceEnd, speaker.HardwareTail+50*time.Millisecond)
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
		sinking  bool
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
		{
			name:     "bluetooth sink adds HardwareTail plus 250ms allowance",
			tone:     config.ToneNone,
			cancel:   true,
			preroll:  true,
			sinking:  true,
			sinceEnd: 500 * time.Millisecond,
			output:   dotOut,
			want:     500*time.Millisecond - (speaker.HardwareTail + followUpSinkLag) - captureLag,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config.Use(filepath.Join(t.TempDir(), "state.json"))
			_ = config.Set().Wake(0).Tone(config.ToneHA)
			_ = config.Set().Wake(0).FollowUpTone(tc.tone)
			_ = config.Set().Microphone().Cancel(tc.cancel)
			_ = config.Set().Microphone().PrerollWithSound(tc.preroll)

			if got := followUpHistory(0, true, tc.sinceEnd, tc.output, tc.sinking); got != tc.want {
				t.Errorf("followUpHistory = %v, want %v", got, tc.want)
			}
		})
	}
}

// followUpHold computes the live-frame hold needed when a turn opens before
// replyEnd + clearLag + captureLag (#960).
func TestFollowUpHoldBoundaries(t *testing.T) {
	cases := []struct {
		name     string
		cancel   bool
		sinking  bool
		sinceEnd time.Duration
		output   time.Duration
		want     time.Duration
	}{
		{
			name:     "without canceller streamed holds captureLag",
			cancel:   false,
			sinceEnd: speaker.HardwareTail,
			output:   86 * time.Millisecond,
			want:     captureLag,
		},
		{
			name:     "without canceller high latency holds output plus captureLag minus sinceEnd",
			cancel:   false,
			sinceEnd: speaker.HardwareTail,
			output:   200 * time.Millisecond,
			want:     200*time.Millisecond + captureLag - speaker.HardwareTail,
		},
		{
			name:     "without canceller whole-file already past HardwareTail plus captureLag",
			cancel:   false,
			sinceEnd: 250 * time.Millisecond,
			output:   86 * time.Millisecond,
			want:     0,
		},
		{
			name:     "without canceller whole-file with very high latency still holds",
			cancel:   false,
			sinceEnd: 250 * time.Millisecond,
			output:   260 * time.Millisecond,
			want:     260*time.Millisecond + captureLag - 250*time.Millisecond,
		},
		{
			name:     "with canceller dot latency is already safe",
			cancel:   true,
			sinceEnd: speaker.HardwareTail,
			output:   86 * time.Millisecond,
			want:     0,
		},
		{
			name:     "with canceller show latency is already safe",
			cancel:   true,
			sinceEnd: speaker.HardwareTail,
			output:   65 * time.Millisecond,
			want:     0,
		},
		{
			name:     "with canceller high latency exceeding HardwareTail holds remaining playback",
			cancel:   true,
			sinceEnd: speaker.HardwareTail,
			output:   180 * time.Millisecond,
			want:     180*time.Millisecond + captureLag - speaker.HardwareTail,
		},
		{
			name:     "bluetooth sink holds HardwareTail plus 250ms plus captureLag",
			cancel:   true,
			sinking:  true,
			sinceEnd: speaker.HardwareTail,
			output:   86 * time.Millisecond,
			want:     followUpSinkLag + captureLag,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config.Use(filepath.Join(t.TempDir(), "state.json"))
			_ = config.Set().Microphone().Cancel(tc.cancel)

			if got := followUpHold(tc.sinceEnd, tc.output, tc.sinking); got != tc.want {
				t.Errorf("followUpHold = %v, want %v", got, tc.want)
			}
		})
	}
}

type noopSink struct{}

func (noopSink) Write(b []byte) (int, error) { return len(b), nil }
func (noopSink) Pause() error                { return nil }
func (noopSink) Resume() error               { return nil }
func (noopSink) Close() error                { return nil }

// With an external sink (Bluetooth) attached, followUpClearLag is at least 250 ms larger than
// without one, and a follow-up turn on a sinking speaker holds history back by that allowance (#960).
func TestFollowUpSinkAllowance(t *testing.T) {
	for _, cancel := range []bool{true, false} {
		for _, out := range []time.Duration{65 * time.Millisecond, 86 * time.Millisecond, 220 * time.Millisecond} {
			config.Use(filepath.Join(t.TempDir(), "state.json"))
			_ = config.Set().Microphone().Cancel(cancel)

			plain := followUpClearLag(out, false)
			withSink := followUpClearLag(out, true)
			if diff := withSink - plain; diff < 250*time.Millisecond {
				t.Errorf("cancel=%v out=%v: clearLag with sink %v - without %v = %v, want >= 250ms",
					cancel, out, withSink, plain, diff)
			}
			if wantMin := speaker.HardwareTail + 250*time.Millisecond; withSink < wantMin {
				t.Errorf("cancel=%v out=%v: clearLag with sink = %v, want >= %v", cancel, out, withSink, wantMin)
			}
		}
	}

	c, _, _ := followUpRig(t, config.DeliveryStream, config.ToneNone, true, true)
	c.handle(event{kind: evCancel})
	streams.Wait()

	c.speaker.SetSink(noopSink{}, "bt-speaker", speaker.Rate, speaker.Channels)
	t.Cleanup(func() { c.speaker.SetSink(nil, "", 0, 0) })
	if !c.speakerSinking() {
		t.Fatal("speakerSinking() = false with sink attached")
	}

	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return t0 }
	wasClock := clock
	clock = func() time.Time { return t0 }
	t.Cleanup(func() { clock = wasClock })

	var gotHist time.Duration
	c.listen = func(_ string, d time.Duration) (<-chan []int16, []int16, func()) {
		gotHist = d
		ch := make(chan []int16)
		close(ch)
		return ch, nil, func() {}
	}

	// 250 ms after replyEnd would yield positive history without a sink, but with a Bluetooth sink
	// active (clear lag >= 400 ms) history must stay 0 so the question is never sent back.
	if !c.start(nextTurn{slot: 0, followUp: true, replyEnd: t0.Add(-250 * time.Millisecond)}) {
		t.Fatal("follow-up turn did not start")
	}
	streams.Wait()
	if gotHist != 0 {
		t.Fatalf("with Bluetooth sink at 250ms after replyEnd, history = %v, want 0", gotHist)
	}
}

// Interrupting an active turn with a nextTurn that carries replyEnd preserves replyEnd on c.pending
// so the delayed turn still anchors its history and hold to the preceding reply.
func TestInterruptPreservesReplyEnd(t *testing.T) {
	c, _, _ := followUpRig(t, config.DeliveryWhole, config.ToneNone, true, true)
	replyEnd := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	c.handle(event{kind: evStart, slot: 0, asked: true, at: replyEnd.Add(200 * time.Millisecond), replyEnd: replyEnd})

	if c.phase != phaseIdle || c.pending == nil {
		t.Fatalf("after interrupt: phase=%s pending=%+v, want idle with pending turn", c.phase, c.pending)
	}
	if !c.pending.replyEnd.Equal(replyEnd) {
		t.Fatalf("c.pending.replyEnd = %v, want %v", c.pending.replyEnd, replyEnd)
	}
}
