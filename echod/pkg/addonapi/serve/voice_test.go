package serve

import (
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// voiceGrant is a grant of the capabilities given and nothing else.
func voiceGrant(caps ...string) func(dir string) Grant {
	return func(dir string) Grant {
		g := everything(dir)
		g.Caps = caps
		return g
	}
}

func nextVoice(t *testing.T, ch <-chan addonapi.VoiceEvent) addonapi.VoiceEvent {
	t.Helper()
	select {
	case v, ok := <-ch:
		if !ok {
			t.Fatal("the connection ended")
		}
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("no voice event came")
	}
	return addonapi.VoiceEvent{}
}

func noVoice(t *testing.T, ch <-chan addonapi.VoiceEvent, within time.Duration) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("a voice event came that should not have: %+v", v)
	case <-time.After(within):
	}
}

// aTurn is what the device says through a turn: listening, the words heard, thinking, the reply,
// replying, and idle.
func aTurn(s *Server) {
	s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceListening})
	s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceThinking, Heard: "turn on the kitchen light"})
	s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceReplying, Heard: "turn on the kitchen light", Reply: "Turned on the light"})
	s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceIdle, Heard: "turn on the kitchen light", Reply: "Turned on the light"})
}

// Without voice.events an add-on is told nothing of the voice and cannot ask; voice.transcripts alone
// is not enough either.
func TestVoiceNeedsItsCapability(t *testing.T) {
	for _, caps := range [][]string{{addonapi.CapTimers}, {addonapi.CapVoiceTranscripts}} {
		r := newRig(t, voiceGrant(caps...))
		c := r.dial()
		if _, err := c.VoiceStatus(ctx(t)); code(err) != addonapi.CodeDenied {
			t.Errorf("%v: voice.status: %v", caps, err)
		}
		voice := c.WatchVoice()
		aTurn(r.s)
		noVoice(t, voice, 100*time.Millisecond)
		r.s.Close("meals")
	}
}

// With voice.events alone an add-on is told each phase, in order, and never a word: not in the events,
// not in voice.status.
func TestVoiceEventsWithoutTranscripts(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVoiceEvents))
	c := r.dial()
	voice := c.WatchVoice()
	if v, err := c.VoiceStatus(ctx(t)); err != nil || v != (addonapi.VoiceEvent{State: addonapi.VoiceIdle}) {
		t.Fatalf("status before any turn: %+v %v", v, err)
	}
	aTurn(r.s)
	for _, want := range []string{addonapi.VoiceListening, addonapi.VoiceThinking, addonapi.VoiceReplying, addonapi.VoiceIdle} {
		if v := nextVoice(t, voice); v != (addonapi.VoiceEvent{State: want}) {
			t.Errorf("got %+v, want only %s", v, want)
		}
	}
	// Words arriving within a phase are no news to it.
	r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceListening})
	r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceListening, Heard: "what's the"})
	if v := nextVoice(t, voice); v != (addonapi.VoiceEvent{State: addonapi.VoiceListening}) {
		t.Errorf("got %+v", v)
	}
	noVoice(t, voice, 100*time.Millisecond)
	if v, err := c.VoiceStatus(ctx(t)); err != nil || v != (addonapi.VoiceEvent{State: addonapi.VoiceListening}) {
		t.Errorf("status in a turn: %+v %v", v, err)
	}
	if r.s.Transcribing("meals") {
		t.Error("an add-on without transcripts counts as transcribing")
	}
}

// With voice.transcripts too, the phases come with the turn's words, idle carries none, and voice.status
// still carries none.
func TestVoiceTranscripts(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVoiceEvents, addonapi.CapVoiceTranscripts))
	if r.s.Transcribing("meals") {
		t.Error("transcribing before it connected")
	}
	c := r.dial()
	if !r.s.Transcribing("meals") {
		t.Error("not transcribing while connected")
	}
	voice := c.WatchVoice()
	aTurn(r.s)
	heard, reply := "turn on the kitchen light", "Turned on the light"
	for _, want := range []addonapi.VoiceEvent{
		{State: addonapi.VoiceListening},
		{State: addonapi.VoiceThinking, Heard: heard},
		{State: addonapi.VoiceReplying, Heard: heard, Reply: reply},
		{State: addonapi.VoiceIdle},
	} {
		if v := nextVoice(t, voice); v != want {
			t.Errorf("got %+v, want %+v", v, want)
		}
	}
	// Words within a phase are news here.
	r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceListening})
	if v := nextVoice(t, voice); v.State != addonapi.VoiceListening {
		t.Fatalf("got %+v", v)
	}
	r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceListening, Heard: "what's the weather"})
	if v := nextVoice(t, voice); v != (addonapi.VoiceEvent{State: addonapi.VoiceListening, Heard: "what's the weather"}) {
		t.Errorf("got %+v", v)
	}
	if v, err := c.VoiceStatus(ctx(t)); err != nil || v != (addonapi.VoiceEvent{State: addonapi.VoiceListening}) {
		t.Errorf("status carries %+v %v", v, err)
	}
	// Words are held to MaxVoiceText characters, counted as characters.
	long := strings.Repeat("é", addonapi.MaxVoiceText+50)
	r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceThinking, Heard: long})
	if v := nextVoice(t, voice); len([]rune(v.Heard)) != addonapi.MaxVoiceText {
		t.Errorf("heard %d characters", len([]rune(v.Heard)))
	}
	c.Close()
	eventually(t, "the connection to close", func() bool { return !r.s.Transcribing("meals") })
}

// A state that is not one of the four is not sent on.
func TestVoiceUnknownState(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVoiceEvents))
	voice := r.dial().WatchVoice()
	r.s.Voice(addonapi.VoiceEvent{State: "recording"})
	noVoice(t, voice, 100*time.Millisecond)
}

// Every connection that said hello hears each state; one that has not said hello hears nothing; and
// an add-on that has gone is told nothing more, with nothing of it left behind.
func TestVoiceEveryConnectionAndCleanup(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVoiceEvents))
	a, b := r.dial().WatchVoice(), r.dial().WatchVoice()
	w := r.raw()
	r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceListening})
	for _, ch := range []<-chan addonapi.VoiceEvent{a, b} {
		if v := nextVoice(t, ch); v.State != addonapi.VoiceListening {
			t.Errorf("got %+v", v)
		}
	}
	// The state went to the two that said hello and passed the third by: the first it hears is hello's
	// answer.
	w.send(`{"id":1,"op":"hello","args":{"api":1}}`)
	if got := w.read(); !strings.Contains(got, `"ok":true`) || strings.Contains(got, "listening") {
		t.Fatalf("hello: %s", got)
	}
	r.s.Close("meals")
	r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceThinking})
	for _, ch := range []<-chan addonapi.VoiceEvent{a, b} {
		select {
		case v, ok := <-ch:
			if ok {
				t.Errorf("a closed add-on was told %+v", v)
			}
		case <-time.After(5 * time.Second):
			t.Error("the connection outlived Close")
		}
	}
	eventually(t, "the voice goroutine to end", func() bool {
		r.s.voice.mu.Lock()
		defer r.s.voice.mu.Unlock()
		return !r.s.voice.running && len(r.s.voice.queue) == 0
	})
}

// Voice never waits for an add-on: a burst far past the queue returns at once, the latest state
// arrives last, and the queue stays within its bound.
func TestVoiceBurst(t *testing.T) {
	r := newRig(t, voiceGrant(addonapi.CapVoiceEvents, addonapi.CapVoiceTranscripts))
	voice := r.dial().WatchVoice()
	// Read as an add-on does, all along, so what is tested is the queue, not an add-on left unread.
	got := make(chan addonapi.VoiceEvent, 1)
	go func() {
		var last addonapi.VoiceEvent
		for v := range voice {
			last = v
			if v.State == addonapi.VoiceIdle {
				break
			}
		}
		got <- last
	}()
	start := time.Now()
	states := []string{addonapi.VoiceListening, addonapi.VoiceThinking}
	for i := range 1000 {
		r.s.Voice(addonapi.VoiceEvent{State: states[i%2]})
		r.s.voice.mu.Lock()
		n := len(r.s.voice.queue)
		r.s.voice.mu.Unlock()
		if n > voiceQueue {
			t.Fatalf("%d states queued", n)
		}
	}
	r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceIdle})
	if d := time.Since(start); d > time.Second {
		t.Errorf("1001 states took %v", d)
	}
	select {
	case v := <-got:
		if v.State != addonapi.VoiceIdle {
			t.Errorf("the last state heard was %+v", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("idle never came")
	}
}
