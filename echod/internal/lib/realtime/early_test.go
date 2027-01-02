package realtime

import (
	"context"
	"strings"
	"testing"
)

const earlier = "what was said earlier"

// A call read before EndOfSpeech is Early, in the first turn and in a follow-up; one that answers it is not.
// What was said earlier is in Gemini's setup and never sent as input of its own, which a model can act on
// before anything is said (#1496).
func TestGeminiCallsBeforeTheEndOfSpeech(t *testing.T) {
	const call = `{"toolCall":{"functionCalls":[{"id":"1","name":"f","args":{}}]}}`
	f := &fakeServer{}
	f.script = func(m map[string]any) []string {
		if _, ok := m["setup"]; ok {
			return []string{`{"setupComplete":{}}`}
		}
		if in, ok := m["realtimeInput"].(map[string]any); ok && in["audio"] != nil {
			return []string{call}
		}
		return nil
	}
	s, err := Dial(context.Background(), Config{Provider: Gemini, Key: "k", Endpoint: f.start(t),
		Instructions: "be brief", Earlier: earlier})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, turn := range []string{"the first turn", "a follow-up"} {
		_ = s.StartOfSpeech()
		_ = s.Audio([]int16{1, 2})
		if evs := collect(t, s, Call); !evs[len(evs)-1].Early {
			t.Errorf("%s: a call before the end of speech is not early", turn)
		}
		if err := s.EndOfSpeech(); err != nil {
			t.Fatal(err)
		}
		if s.speaking.Load() {
			t.Errorf("%s: still speaking after its end", turn)
		}
	}
	for i, m := range f.sent() {
		if has := strings.Contains(fmtJSON(m), earlier); has != (i == 0) {
			t.Errorf("message %d: %s", i, fmtJSON(m))
		}
	}
}

// What answers the end of speech is not early. The server is asked by another message after it, so that the
// call is read once EndOfSpeech is done.
func TestACallAfterTheEndOfSpeechIsNotEarly(t *testing.T) {
	f := &fakeServer{}
	f.script = func(m map[string]any) []string {
		if m["type"] == "conversation.item.create" && strings.Contains(fmtJSON(m), "ask") {
			return []string{`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"1","name":"f","arguments":"{}"}}`}
		}
		return nil
	}
	s, err := Dial(context.Background(), Config{Provider: OpenAI, Key: "k", Endpoint: f.start(t), Earlier: earlier})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = s.EndOfSpeech()
	_ = s.Note("ask")
	if evs := collect(t, s, Call); evs[len(evs)-1].Early {
		t.Error("a call after the end of speech is early")
	}
	// OpenAI is told it as a message right after the setup, and is not asked to answer it.
	got := f.sent()
	if got[0]["type"] != "session.update" || got[1]["type"] != "conversation.item.create" || !strings.Contains(fmtJSON(got[1]), earlier) {
		t.Errorf("sent first: %s then %s", fmtJSON(got[0]), fmtJSON(got[1]))
	}
}

// The calls of one message are all early or none is.
func TestTheCallsOfOneMessageGoTogether(t *testing.T) {
	const two = `{"toolCall":{"functionCalls":[{"id":"1","name":"f","args":{}},{"id":"2","name":"g","args":{}}]}}`
	var s Session
	s.codec, s.events, s.closed = &gemini{}, make(chan Event, 4), make(chan struct{})
	for _, speaking := range []bool{true, false} {
		s.speaking.Store(speaking)
		s.take([]byte(two))
		if a, b := <-s.events, <-s.events; a.Early != speaking || b.Early != speaking {
			t.Errorf("speaking %v: early %v and %v", speaking, a.Early, b.Early)
		}
	}
}
