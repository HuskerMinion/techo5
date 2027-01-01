package voice

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// emptySpeech serves a valid WAVE header with zero samples of audio.
func emptySpeech(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36))
	b.WriteString("WAVEfmt ")
	binary.Write(&b, binary.LittleEndian, uint32(16))
	binary.Write(&b, binary.LittleEndian, uint16(1)) // PCM
	binary.Write(&b, binary.LittleEndian, uint16(1)) // mono
	binary.Write(&b, binary.LittleEndian, uint32(speaker.VoiceRate))
	binary.Write(&b, binary.LittleEndian, uint32(speaker.VoiceRate*2))
	binary.Write(&b, binary.LittleEndian, uint16(2))
	binary.Write(&b, binary.LittleEndian, uint16(16))
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(0))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(b.Bytes())
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return srv.URL + "/empty.wav"
}

// failedSpeech serves an HTTP error so fetching the reply fails before any audio arrives.
func failedSpeech(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "tts failed", http.StatusInternalServerError)
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	return srv.URL + "/fail.wav"
}

// isolateURLFailure saves and restores package-level fallback state touched by replyURLFailed.
func isolateURLFailure(t *testing.T) {
	t.Helper()
	wasUnreachable := urlUnreachable.Load()
	wasReconnect := askReconnect
	urlUnreachable.Store(false)
	askReconnect = func() {}
	t.Cleanup(func() {
		urlUnreachable.Store(wasUnreachable)
		askReconnect = wasReconnect
	})
}

// isolateStreamed sets whether this connection is treated as streaming replies over the API.
func isolateStreamed(t *testing.T, on bool) {
	t.Helper()
	was := streamed.Swap(on)
	t.Cleanup(func() { streamed.Store(was) })
}

// replyingOnly returns the states whose phase is replying, in the order they were emitted.
func replyingOnly(got []State) []State {
	var out []State
	for _, s := range got {
		if s.Phase == "replying" {
			out = append(out, s)
		}
	}
	return out
}

// A fetched reply enters replying without Audio while TTS is still synthesizing, then emits replying
// again with Audio set once the first audio reaches the speaker (both whole and early-fetched paths),
// and returns to idle with Audio cleared.
func TestFetchedReplyEmitsReplyingThenAudio(t *testing.T) {
	cases := []struct {
		name     string
		delivery config.Delivery
	}{
		{name: "whole", delivery: config.DeliveryWhole},
		{name: "early_fetch", delivery: config.DeliveryStream},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateStreamed(t, false)
			c := thinkingTurn(t)
			if err := config.Set().Wake(0).Delivery(tc.delivery); err != nil {
				t.Fatal(err)
			}
			got := shownStates(t)
			url, release := heldSpeech(t)

			c.handle(event{kind: evReplyText, text: "It's noon."})
			c.handle(event{kind: evReplyURL, url: url})
			settle(c, 100*time.Millisecond)

			before := replyingOnly(*got)
			if len(before) != 1 || before[0].Audio {
				t.Fatalf("while fetch is held, replying states = %+v, want one with Audio:false", before)
			}

			close(release)
			c.handle(next(t, c, evPlayed))

			want := []State{
				{Phase: "replying", Reply: "It's noon.", Audio: false},
				{Phase: "replying", Reply: "It's noon.", Audio: true},
			}
			after := replyingOnly(*got)
			if len(after) != len(want) || after[0] != want[0] || after[1] != want[1] {
				t.Fatalf("replying states = %+v, want %+v", after, want)
			}
			last := (*got)[len(*got)-1]
			if last.Phase != "idle" || last.Audio {
				t.Fatalf("final state = %+v, want idle with Audio:false", last)
			}
		})
	}
}

// A streamed reply enters replying without Audio on TTS_STREAM_START and emits replying with Audio
// once the first audio reaches the speaker, once per reply.
func TestStreamedReplyEmitsReplyingThenAudio(t *testing.T) {
	isolateStreamed(t, true)
	c := thinkingTurn(t)
	if err := config.Set().Wake(0).Delivery(config.DeliveryStream); err != nil {
		t.Fatal(err)
	}
	got := shownStates(t)

	c.handle(event{kind: evReplyText, text: "It's noon."})
	c.handle(event{kind: evStreamStart})
	settle(c, 100*time.Millisecond)

	before := replyingOnly(*got)
	if len(before) != 1 || before[0].Audio {
		t.Fatalf("before streamed audio arrives, replying states = %+v, want one with Audio:false", before)
	}

	c.handle(event{kind: evStreamAudio, audio: make([]byte, 1600)})
	c.handle(event{kind: evStreamEnd})
	c.handle(next(t, c, evPlayed))

	want := []State{
		{Phase: "replying", Reply: "It's noon.", Audio: false},
		{Phase: "replying", Reply: "It's noon.", Audio: true},
	}
	after := replyingOnly(*got)
	if len(after) != len(want) || after[0] != want[0] || after[1] != want[1] {
		t.Fatalf("replying states = %+v, want %+v", after, want)
	}
	last := (*got)[len(*got)-1]
	if last.Phase != "idle" || last.Audio {
		t.Fatalf("final state = %+v, want idle with Audio:false", last)
	}
}

// When no reply audio ever reaches the speaker (a failed fetch, an empty WAVE body, an empty stream,
// or a reply canceled while still fetching), replying is emitted once without Audio and the turn ends
// in idle without ever emitting Audio:true.
func TestReplyWithNoAudioNeverEmitsAudio(t *testing.T) {
	assertNoAudio := func(t *testing.T, got []State) {
		t.Helper()
		if len(replyingOnly(got)) == 0 {
			t.Fatalf("never entered replying: %+v", got)
		}
		for _, s := range got {
			if s.Audio {
				t.Fatalf("unexpected Audio:true in %+v", got)
			}
		}
		if last := got[len(got)-1]; last.Phase != "idle" {
			t.Fatalf("final state = %+v, want idle", last)
		}
	}

	t.Run("failed_fetch", func(t *testing.T) {
		isolateURLFailure(t)
		isolateStreamed(t, false)
		c := thinkingTurn(t)
		got := shownStates(t)
		url := failedSpeech(t)

		c.handle(event{kind: evReplyText, text: "It's noon."})
		c.handle(event{kind: evReplyURL, url: url})
		c.handle(next(t, c, evPlayed))
		assertNoAudio(t, *got)
	})

	t.Run("empty_wav", func(t *testing.T) {
		isolateStreamed(t, false)
		c := thinkingTurn(t)
		got := shownStates(t)
		url := emptySpeech(t)

		c.handle(event{kind: evReplyText, text: "It's noon."})
		c.handle(event{kind: evReplyURL, url: url})
		c.handle(next(t, c, evPlayed))
		assertNoAudio(t, *got)
	})

	t.Run("empty_stream", func(t *testing.T) {
		isolateStreamed(t, true)
		c := thinkingTurn(t)
		if err := config.Set().Wake(0).Delivery(config.DeliveryStream); err != nil {
			t.Fatal(err)
		}
		got := shownStates(t)

		c.handle(event{kind: evReplyText, text: "It's noon."})
		c.handle(event{kind: evStreamStart})
		c.handle(event{kind: evStreamEnd})
		c.handle(next(t, c, evPlayed))
		assertNoAudio(t, *got)
	})

	t.Run("canceled_before_audio", func(t *testing.T) {
		isolateStreamed(t, false)
		c := thinkingTurn(t)
		got := shownStates(t)
		url, _ := heldSpeech(t)

		c.handle(event{kind: evReplyText, text: "It's noon."})
		c.handle(event{kind: evReplyURL, url: url})
		settle(c, 100*time.Millisecond)
		c.handle(event{kind: evCancel})
		settle(c, 100*time.Millisecond)
		assertNoAudio(t, *got)
	})
}

// A question Home Assistant asks (start_conversation with text) enters replying when announced, emits
// replying with Audio:true once the question's speech reaches the speaker (after any pre-announce
// chime), and never emits Audio:true if the fetch fails.
func TestAnnouncedQuestionEmitsReplyingThenAudio(t *testing.T) {
	t.Run("question", func(t *testing.T) {
		c := idleTurn(t)
		got := shownStates(t)
		url, release := heldSpeech(t)

		c.announce(esphome.Announce{MediaID: url, Text: "Shall I turn off the lights?", StartConversation: true})
		settle(c, 100*time.Millisecond)

		before := replyingOnly(*got)
		if len(before) != 1 || before[0].Audio {
			t.Fatalf("while question fetch is held, replying states = %+v, want one with Audio:false", before)
		}

		close(release)
		next(t, c, evStart)

		want := []State{
			{Phase: "replying", Reply: "Shall I turn off the lights?", Audio: false},
			{Phase: "replying", Reply: "Shall I turn off the lights?", Audio: true},
		}
		after := replyingOnly(*got)
		if len(after) != len(want) || after[0] != want[0] || after[1] != want[1] {
			t.Fatalf("replying states = %+v, want %+v", after, want)
		}
	})

	t.Run("preannounce_chime_then_question", func(t *testing.T) {
		c := idleTurn(t)
		got := shownStates(t)
		chime, releaseChime := heldSpeech(t)
		close(releaseChime)
		question, releaseQuestion := heldSpeech(t)

		c.announce(esphome.Announce{
			PreannounceMediaID: chime,
			MediaID:            question,
			Text:               "Ready to go?",
			StartConversation:  true,
		})
		settle(c, 150*time.Millisecond)

		before := replyingOnly(*got)
		if len(before) != 1 || before[0].Audio {
			t.Fatalf("after pre-announce chime while question is held, replying states = %+v, want one with Audio:false", before)
		}

		close(releaseQuestion)
		next(t, c, evStart)

		want := []State{
			{Phase: "replying", Reply: "Ready to go?", Audio: false},
			{Phase: "replying", Reply: "Ready to go?", Audio: true},
		}
		after := replyingOnly(*got)
		if len(after) != len(want) || after[0] != want[0] || after[1] != want[1] {
			t.Fatalf("replying states = %+v, want %+v", after, want)
		}
	})

	t.Run("failed_question", func(t *testing.T) {
		c := idleTurn(t)
		got := shownStates(t)
		url := failedSpeech(t)

		c.announce(esphome.Announce{MediaID: url, Text: "Are you there?", StartConversation: true})
		next(t, c, evStart)

		after := replyingOnly(*got)
		if len(after) != 1 || after[0].Audio {
			t.Fatalf("failed question replying states = %+v, want one with Audio:false", after)
		}
	})
}

// When a URL takes over a streamed reply that has already reached the speaker, Audio stays true rather
// than dropping to false and rising again, and the URL's own evReplyAudio does not emit a second start.
func TestReplyAudioEmitsOnceWhenURLTakesOverStream(t *testing.T) {
	isolateStreamed(t, false)
	c := thinkingTurn(t)
	got := shownStates(t)

	c.handle(event{kind: evReplyText, text: "It's noon."})
	// Send enough PCM to fill the cushion so the streamed reply flushes to the speaker immediately.
	bytesNeeded := int(wakeword.Buffer(0)/time.Millisecond)*speaker.VoiceRate/1000*2 + 2048
	c.handle(event{kind: evStreamAudio, audio: make([]byte, max(bytesNeeded, 2048))})
	c.handle(next(t, c, evReplyAudio))

	url, release := heldSpeech(t)
	close(release)
	c.handle(event{kind: evReplyURL, url: url})
	beforeSecond := len(*got)
	c.handle(next(t, c, evReplyAudio))
	if len(*got) != beforeSecond {
		t.Fatalf("second evReplyAudio emitted another state: %+v", (*got)[beforeSecond:])
	}
	c.handle(next(t, c, evPlayed))

	rises := 0
	prev := false
	for _, s := range replyingOnly(*got) {
		if s.Audio && !prev {
			rises++
		}
		prev = s.Audio
	}
	if rises != 1 {
		t.Fatalf("Audio rose from false to true %d times in %+v, want 1", rises, replyingOnly(*got))
	}
}
