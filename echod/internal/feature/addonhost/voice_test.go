package addonhost

import (
	"context"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// voiceRig is an add-on whose manifest uses the voice capabilities given and whose owner agreed to
// those agreed, connected, with its voice events on the channel.
func voiceRig(t *testing.T, uses, agreed []string) (*hostRig, <-chan addonapi.VoiceEvent) {
	t.Helper()
	r := newHostRig(t)
	r.g.Man.Capabilities = append(r.g.Man.Capabilities, uses...)
	r.g.Agreed.Capabilities = append(r.g.Agreed.Capabilities, agreed...)
	path, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return r, c.WatchVoice()
}

func sending(t *testing.T, on bool) {
	t.Helper()
	was := wordsSent
	wordsSent = func() bool { return on }
	t.Cleanup(func() { wordsSent = was })
}

func heardVoice(t *testing.T, ch <-chan addonapi.VoiceEvent) addonapi.VoiceEvent {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("no voice event came")
	}
	return addonapi.VoiceEvent{}
}

// The screen's state goes on as the add-on's voice events, the words only with transcripts.
func TestTheVoiceReachesAnAddon(t *testing.T) {
	sending(t, true)
	r, ch := voiceRig(t, []string{addonapi.CapVoiceEvents, addonapi.CapVoiceTranscripts},
		[]string{addonapi.CapVoiceEvents, addonapi.CapVoiceTranscripts})
	if !r.h.Transcribing("meals") {
		t.Error("not transcribing while connected")
	}
	r.h.voiceChanged(voice.State{Phase: "listening"})
	r.h.voiceChanged(voice.State{Phase: "thinking", Heard: "set a timer"})
	r.h.voiceChanged(voice.State{Phase: "replying", Heard: "set a timer", Reply: "For how long?"})
	r.h.voiceChanged(voice.State{Phase: "idle", Heard: "set a timer", Reply: "For how long?", Failed: voice.FailedTimeout})
	for _, want := range []addonapi.VoiceEvent{
		{State: "listening"}, {State: "thinking", Heard: "set a timer"},
		{State: "replying", Heard: "set a timer", Reply: "For how long?"}, {State: "idle"},
	} {
		if v := heardVoice(t, ch); v != want {
			t.Errorf("got %+v, want %+v", v, want)
		}
	}
}

// With Send voice text off, Home Assistant gets no words of a turn, and neither does an add-on, even one
// granted transcripts; its phases still go.
func TestNoWordsWhileVoiceTextIsNotSent(t *testing.T) {
	sending(t, false)
	r, ch := voiceRig(t, []string{addonapi.CapVoiceEvents, addonapi.CapVoiceTranscripts},
		[]string{addonapi.CapVoiceEvents, addonapi.CapVoiceTranscripts})
	r.h.voiceChanged(voice.State{Phase: "thinking", Heard: "set a timer"})
	if v := heardVoice(t, ch); v != (addonapi.VoiceEvent{State: "thinking"}) {
		t.Errorf("got %+v", v)
	}
	if r.h.WordsSent() {
		t.Error("the card would say words are sent")
	}
}

// Transcripts the manifest uses but the owner did not agree to are not granted: the add-on hears the
// phases and no word, and does not count as transcribing.
func TestTranscriptsNotAgreedAreNotGiven(t *testing.T) {
	sending(t, true)
	r, ch := voiceRig(t, []string{addonapi.CapVoiceEvents, addonapi.CapVoiceTranscripts}, []string{addonapi.CapVoiceEvents})
	if r.h.Transcribing("meals") {
		t.Error("transcribing without the owner's agreement")
	}
	r.h.voiceChanged(voice.State{Phase: "thinking", Heard: "set a timer"})
	if v := heardVoice(t, ch); v != (addonapi.VoiceEvent{State: "thinking"}) {
		t.Errorf("got %+v", v)
	}
}

// voiceChanged forwards Audio:true on replying to add-ons with voice.events, with or without
// voice.transcripts, and clears it on idle.
func TestVoiceReplyingAudioReachesAddon(t *testing.T) {
	sending(t, true)
	for _, transcripts := range []bool{false, true} {
		caps := []string{addonapi.CapVoiceEvents}
		if transcripts {
			caps = append(caps, addonapi.CapVoiceTranscripts)
		}
		r, ch := voiceRig(t, caps, caps)
		r.h.voiceChanged(voice.State{Phase: "listening"})
		r.h.voiceChanged(voice.State{Phase: "thinking", Heard: "what time is it"})
		r.h.voiceChanged(voice.State{Phase: "replying", Heard: "what time is it", Reply: "It is noon."})
		r.h.voiceChanged(voice.State{Phase: "replying", Heard: "what time is it", Reply: "It is noon.", Audio: true})
		r.h.voiceChanged(voice.State{Phase: "idle", Heard: "what time is it", Reply: "It is noon."})

		words := func(s string) string {
			if transcripts {
				return s
			}
			return ""
		}
		for _, want := range []addonapi.VoiceEvent{
			{State: "listening"},
			{State: "thinking", Heard: words("what time is it")},
			{State: "replying", Heard: words("what time is it"), Reply: words("It is noon.")},
			{State: "replying", Heard: words("what time is it"), Reply: words("It is noon."), Audio: true},
			{State: "idle"},
		} {
			if v := heardVoice(t, ch); v != want {
				t.Errorf("transcripts %v: got %+v, want %+v", transcripts, v, want)
			}
		}
	}
}
