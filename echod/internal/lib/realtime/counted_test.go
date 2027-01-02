package realtime

import (
	"context"
	"testing"
	"time"
)

// countedDone is OpenAI's end of a response with what went into it: 119 tokens of text, 64 of them kept
// from before, and 13 of audio.
const countedDone = `{"type":"response.done","response":{"status":"completed","output":[{"type":"message"}],` +
	`"usage":{"total_tokens":253,"input_tokens":132,"output_tokens":121,"input_token_details":{"text_tokens":119,` +
	`"audio_tokens":13,"cached_tokens":70,"cached_tokens_details":{"text_tokens":64,"audio_tokens":6}},` +
	`"output_token_details":{"text_tokens":30,"audio_tokens":91}}}}`

// countedRead is what a provider's codec makes of one message.
func countedRead(t *testing.T, provider, msg string) []Event {
	t.Helper()
	cd, err := codecFor(provider)
	if err != nil {
		t.Fatal(err)
	}
	var evs []Event
	cd.read([]byte(msg), func(e Event) { evs = append(evs, e) })
	return evs
}

// OpenAI says it has taken the session, and with each answer what went into it: the count comes before
// the answer's end, for each response that has one.
func TestOpenAISaysWhatItCounted(t *testing.T) {
	f := &fakeServer{}
	asked := 0
	f.script = func(m map[string]any) []string {
		switch m["type"] {
		case "session.update":
			return []string{`{"type":"session.created","session":{}}`, `{"type":"session.updated","session":{"type":"realtime"}}`}
		case "response.create":
			if asked++; asked == 1 {
				return []string{countedDone}
			}
			return []string{`{"type":"response.done","response":{"status":"completed","output":[{"type":"message"}]}}`}
		}
		return nil
	}
	s, err := Dial(context.Background(), Config{Provider: OpenAI, Endpoint: f.start(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = s.EndOfSpeech()
	evs := collect(t, s, Done)
	if kinds(evs) != "accepted,counted,done" || evs[1].TextTokens != 119 || evs[1].CachedTokens != 64 {
		t.Fatalf("%+v", evs)
	}
	// A response with no usage says nothing counted.
	_ = s.EndOfSpeech()
	if evs := collect(t, s, Done); kinds(evs) != "done" {
		t.Fatalf("%+v", evs)
	}
}

func TestOpenAIUsage(t *testing.T) {
	for _, c := range []struct {
		name, msg, want string
	}{
		{"a response that called functions", `{"type":"response.done","response":{"status":"completed",` +
			`"output":[{"type":"function_call"}],"usage":{"input_token_details":{"text_tokens":9}}}}`, "counted,calls"},
		{"one that failed", `{"type":"response.done","response":{"status":"failed","output":[],` +
			`"usage":{"input_token_details":{"text_tokens":9}}}}`, "counted,failed"},
		{"usage with no details", `{"type":"response.done","response":{"status":"completed","output":[],` +
			`"usage":{"input_tokens":132}}}`, "done"},
		{"no text counted", `{"type":"response.done","response":{"status":"completed","output":[],` +
			`"usage":{"input_token_details":{"text_tokens":0,"audio_tokens":13}}}}`, "done"},
		{"usage that is null", `{"type":"response.done","response":{"status":"completed","output":[],"usage":null}}`, "done"},
	} {
		if got := kinds(countedRead(t, OpenAI, c.msg)); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// xAI speaks OpenAI's events, but documents no usage with an answer: none is read from it, whatever a
// server sends. That it took the session is read, which it does say.
func TestXAIIsReadNoUsage(t *testing.T) {
	if got := kinds(countedRead(t, XAI, countedDone)); got != "done" {
		t.Errorf("read %s from xAI", got)
	}
	if got := kinds(countedRead(t, XAI, `{"type":"session.updated","session":{}}`)); got != "accepted" {
		t.Errorf("read %s from xAI", got)
	}
}

// Gemini says what the prompt came to with the message that ends a turn: the speech in it is taken off,
// and the count comes before the turn's end.
func TestGeminiSaysWhatItCounted(t *testing.T) {
	f := &fakeServer{}
	ended := 0
	f.script = func(m map[string]any) []string {
		if _, ok := m["setup"]; ok {
			return []string{`{"setupComplete":{}}`}
		}
		if ri, ok := m["realtimeInput"].(map[string]any); ok {
			if _, end := ri["activityEnd"]; end {
				if ended++; ended == 1 {
					return []string{`{"serverContent":{"turnComplete":true},"usageMetadata":{"promptTokenCount":9000,` +
						`"cachedContentTokenCount":520,"responseTokenCount":80,"totalTokenCount":9080,` +
						`"promptTokensDetails":[{"modality":"TEXT","tokenCount":8840},{"modality":"AUDIO","tokenCount":150}],` +
						`"cacheTokensDetails":[{"modality":"TEXT","tokenCount":500},{"modality":"AUDIO","tokenCount":20}]}}`}
				}
				return []string{`{"serverContent":{"turnComplete":true}}`}
			}
		}
		return nil
	}
	s, err := Dial(context.Background(), Config{Provider: Gemini, Endpoint: f.start(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = s.EndOfSpeech()
	// The kinds do not add up to the count here, as they do not always: it is the audio that is taken off.
	evs := collect(t, s, Done)
	if kinds(evs) != "counted,done" || evs[0].TextTokens != 8850 || evs[0].CachedTokens != 500 {
		t.Fatalf("%+v", evs)
	}
	_ = s.StartOfSpeech()
	_ = s.EndOfSpeech()
	if evs := collect(t, s, Done); kinds(evs) != "done" {
		t.Fatalf("%+v", evs)
	}
}

// Gemini can count an answer that called a function only at its end, the call and its result in it: that
// is not what the session started with, and nothing counted is said once a result has gone.
func TestGeminiSaysNothingCountedAfterAResult(t *testing.T) {
	f := &fakeServer{}
	f.script = func(m map[string]any) []string {
		if _, ok := m["setup"]; ok {
			return []string{`{"setupComplete":{}}`}
		}
		if ri, ok := m["realtimeInput"].(map[string]any); ok {
			if _, end := ri["activityEnd"]; end {
				return []string{`{"toolCall":{"functionCalls":[{"id":"f1","name":"get_time"}]}}`}
			}
		}
		if _, ok := m["toolResponse"]; ok {
			return []string{`{"serverContent":{"outputTranscription":{"text":"It is noon."}}}`,
				`{"serverContent":{"turnComplete":true},"usageMetadata":{"promptTokenCount":9400,` +
					`"promptTokensDetails":[{"modality":"TEXT","tokenCount":9250},{"modality":"AUDIO","tokenCount":150}]}}`}
		}
		return nil
	}
	s, err := Dial(context.Background(), Config{Provider: Gemini, Endpoint: f.start(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = s.EndOfSpeech()
	if evs := collect(t, s, Call); kinds(evs) != "call" {
		t.Fatalf("%+v", evs)
	}
	_ = s.ToolResult("f1", "get_time", "12:00")
	if evs := collect(t, s, Done); kinds(evs) != "saying,done" {
		t.Fatalf("%+v", evs)
	}
}

func TestGeminiUsage(t *testing.T) {
	for _, c := range []struct {
		name, msg, want string
		text, cached    int
	}{
		{"a message of its own", `{"usageMetadata":{"promptTokenCount":700}}`, "counted", 700, 0},
		{"with a call", `{"toolCall":{"functionCalls":[{"id":"f1","name":"get_time"}]},` +
			`"usageMetadata":{"promptTokenCount":700,"cachedContentTokenCount":30}}`, "counted,call", 700, 30},
		{"only speech", `{"usageMetadata":{"promptTokenCount":40,"promptTokensDetails":[{"modality":"AUDIO","tokenCount":40}]}}`, "", 0, 0},
		{"nothing counted", `{"usageMetadata":{}}`, "", 0, 0},
	} {
		evs := countedRead(t, Gemini, c.msg)
		if got := kinds(evs); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
			continue
		}
		if len(evs) > 0 && (evs[0].TextTokens != c.text || evs[0].CachedTokens != c.cached) {
			t.Errorf("%s: %+v", c.name, evs[0])
		}
	}
}

// Wire is a function as the setup carries it: what a session's size is told from is what goes.
func TestWireIsWhatIsSent(t *testing.T) {
	fns := []Function{
		{Name: "set_timer", Description: "a timer"},
		{Name: "script__set_volume", Description: "Lauter & leiser <im Raum>, für die Küche", Parameters: map[string]any{
			"type": "object", "properties": map[string]any{"volume_level": map[string]any{"type": "integer"}},
		}},
	}
	for _, c := range []struct {
		provider string
		sent     func(setup map[string]any) []any
		first    string
	}{
		{OpenAI, func(m map[string]any) []any { return m["session"].(map[string]any)["tools"].([]any) },
			`{"description":"a timer","name":"set_timer","parameters":{"properties":{},"type":"object"},"type":"function"}`},
		{XAI, func(m map[string]any) []any { return m["session"].(map[string]any)["tools"].([]any) },
			`{"description":"a timer","name":"set_timer","parameters":{"properties":{},"type":"object"},"type":"function"}`},
		{Gemini, func(m map[string]any) []any {
			tools := m["setup"].(map[string]any)["tools"].([]any)
			return tools[0].(map[string]any)["functionDeclarations"].([]any)
		}, `{"description":"a timer","name":"set_timer"}`},
	} {
		f := &fakeServer{script: func(m map[string]any) []string {
			if _, ok := m["setup"]; ok {
				return []string{`{"setupComplete":{}}`}
			}
			return nil
		}}
		s, err := Dial(context.Background(), Config{Provider: c.provider, Endpoint: f.start(t), Functions: fns})
		if err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
		// The server has the setup a moment after it was written.
		var sent []any
		for range 500 {
			if got := f.sent(); len(got) > 0 {
				sent = c.sent(got[0])
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if len(sent) != len(fns) {
			t.Fatalf("%s: %d functions sent", c.provider, len(sent))
		}
		for i, fn := range fns {
			if got, want := string(Wire(c.provider, fn)), fmtJSON(sent[i]); got != want {
				t.Errorf("%s: Wire %s, sent %s", c.provider, got, want)
			}
		}
		if got := string(Wire(c.provider, fns[0])); got != c.first {
			t.Errorf("%s: Wire %s", c.provider, got)
		}
	}
	if b := Wire("nobody", fns[0]); b != nil {
		t.Errorf("no provider: %s", b)
	}
}
