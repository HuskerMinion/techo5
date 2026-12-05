package realtime

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
)

// gemini is Google's Gemini Live API.
type gemini struct {
	// heard is what was heard of the question so far (hear); it is read on one goroutine at a time.
	heard *strings.Builder
	// called is whether the current turn segment made function calls and is yielding for toolResponse.
	called bool
	// ended is the person's speech marked finished: what is heard next is a new piece, to be marked
	// started, as a follow-up on a session kept open is.
	ended bool
	// quiet is the functions set up as Function.Quiet; talking is whether the model has said anything of
	// the turn under way. read runs on the session's reader and toolResult on the caller's goroutine.
	quiet   map[string]bool
	talking atomic.Bool
}

const (
	geminiBase  = "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
	geminiModel = "gemini-4-live"
	geminiVoice = "Puck"
	geminiRate  = 24000
)

func (g *gemini) address(c Config) (string, http.Header, error) {
	addr, keyOK, err := endpoint(c, geminiBase)
	if err != nil {
		return "", nil, err
	}
	u, err := url.Parse(addr)
	if err != nil {
		return "", nil, err
	}
	h := http.Header{}
	switch {
	case c.Key != "" && keyOK:
		// In a header, not the address, so it is in no log line that quotes the address.
		h.Set("x-goog-api-key", c.Key)
	case c.Endpoint == "" && c.Key == "":
		return "", nil, ErrNoKey
	}
	return u.String(), h, nil
}

func (g *gemini) setup(c Config) []any {
	model := c.Model
	if model == "" {
		model = geminiModel
	}
	if !strings.HasPrefix(model, "models/") {
		model = "models/" + model
	}
	voice := c.Voice
	if voice == "" {
		voice = geminiVoice
	}
	var decls []map[string]any
	g.quiet = map[string]bool{}
	for _, f := range c.Functions {
		// The model waits for the answer. Left to go on meanwhile, as it is by default, it talks before a
		// slow call, a web search, has said anything.
		d := map[string]any{"name": f.Name, "description": f.Description, "behavior": "BLOCKING"}
		if f.Quiet {
			// The model goes on speaking while the call stands, which lets it be left unanswered.
			g.quiet[f.Name] = true
			d["behavior"] = "NON_BLOCKING"
		}
		if p := geminiParameters(f.Parameters); p != nil {
			d["parameters"] = p
		}
		decls = append(decls, d)
	}
	setup := map[string]any{
		"model": model,
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			"speechConfig": map[string]any{
				"voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": voice}},
			},
		},
		"systemInstruction": map[string]any{"parts": []any{map[string]any{"text": c.Instructions}}},
		// The device says when somebody has finished.
		"realtimeInputConfig":      map[string]any{"automaticActivityDetection": map[string]any{"disabled": true}},
		"inputAudioTranscription":  map[string]any{},
		"outputAudioTranscription": map[string]any{},
	}
	// No Google Search of Google's own: a free key has none on this model. The web is looked up by a
	// function of the device's, which asks the 2.5 model (Ask), and so falls under the lockout as any
	// other reading of the web does.
	if len(decls) > 0 {
		setup["tools"] = []any{map[string]any{"functionDeclarations": decls}}
	}
	return []any{
		map[string]any{"setup": setup},
		map[string]any{"realtimeInput": map[string]any{"activityStart": map[string]any{}}},
	}
}

func (g *gemini) audio(pcm16k []int16) []any {
	var out []any
	if g.ended {
		g.ended = false
		out = append(out, map[string]any{"realtimeInput": map[string]any{"activityStart": map[string]any{}}})
	}
	return append(out, map[string]any{"realtimeInput": map[string]any{
		"audio": map[string]any{"data": pcmBase64(pcm16k), "mimeType": "audio/pcm;rate=16000"},
	}})
}

func (g *gemini) endOfSpeech() []any {
	g.ended = true
	return []any{map[string]any{"realtimeInput": map[string]any{"activityEnd": map[string]any{}}}}
}

// goOn is nothing: Gemini goes on by itself once a call is answered.
func (g *gemini) goOn() []any { return nil }

// ready is the setupComplete that answers the setup: until then nothing else is sent.
func (g *gemini) ready(msg []byte) bool {
	var m struct {
		SetupComplete *struct{} `json:"setupComplete"`
	}
	return json.Unmarshal(msg, &m) == nil && m.SetupComplete != nil
}

func (g *gemini) readyFirst() bool { return false }

func (g *gemini) toolResult(callID, name, output string) []any {
	response := map[string]any{"result": output}
	if g.quiet[name] {
		// Mid-sentence it is not answered at all: any answer, one asked to be "SILENT" too, had the
		// model say its sentence again.
		if g.talking.Load() {
			return nil
		}
		// Nothing said yet, the model still has its answer to give.
		response["scheduling"] = "WHEN_IDLE"
	}
	return []any{map[string]any{"toolResponse": map[string]any{"functionResponses": []any{
		map[string]any{"id": callID, "name": name, "response": response},
	}}}}
}

// hear keeps a piece of what was heard. Gemini sends the words as they are made out, a few letters at a
// time ("Ho", "w", " are"), and can go on after its answer has begun: they are said as one Heard at the
// end of the turn (flush), so nothing takes a piece for the whole question.
// Each piece is also told at once, as everything heard so far, for a screen to show.
func (g *gemini) hear(s string, emit func(Event)) {
	if g.heard == nil || s == "" {
		return
	}
	g.heard.WriteString(s)
	if text := strings.TrimSpace(g.heard.String()); text != "" {
		emit(Event{Kind: Hearing, Text: text})
	}
}

// flush says what was heard so far, if anything, as one Heard.
func (g *gemini) flush(emit func(Event)) {
	if g.heard == nil || g.heard.Len() == 0 {
		return
	}
	text := strings.TrimSpace(g.heard.String())
	g.heard.Reset()
	if text != "" {
		emit(Event{Kind: Heard, Text: text})
	}
}

func (g *gemini) read(msg []byte, emit func(Event)) {
	var m struct {
		ServerContent *struct {
			ModelTurn *struct {
				Parts []struct {
					InlineData *struct {
						MimeType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"modelTurn"`
			TurnComplete        bool                   `json:"turnComplete"`
			Interrupted         bool                   `json:"interrupted"`
			InputTranscription  *struct{ Text string } `json:"inputTranscription"`
			OutputTranscription *struct{ Text string } `json:"outputTranscription"`
		} `json:"serverContent"`
		ToolCall *struct {
			FunctionCalls []struct {
				ID   string          `json:"id"`
				Name string          `json:"name"`
				Args json.RawMessage `json:"args"`
			} `json:"functionCalls"`
		} `json:"toolCall"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(msg, &m) != nil {
		return
	}
	if m.Error != nil {
		emit(Event{Kind: Failed, Err: errors.New("realtime: " + m.Error.Message)})
		return
	}
	if sc := m.ServerContent; sc != nil {
		if sc.InputTranscription != nil {
			g.hear(sc.InputTranscription.Text, emit)
		}
		if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" {
			g.called = false
			g.talking.Store(true)
			emit(Event{Kind: Saying, Text: sc.OutputTranscription.Text})
		}
		if sc.ModelTurn != nil {
			for _, p := range sc.ModelTurn.Parts {
				if p.InlineData == nil || !strings.HasPrefix(p.InlineData.MimeType, "audio/pcm") {
					continue
				}
				if pcm := pcmFrom(p.InlineData.Data); len(pcm) > 0 {
					g.called = false
					g.talking.Store(true)
					emit(Event{Kind: Audio, PCM: pcm, Rate: rateOf(p.InlineData.MimeType)})
				}
			}
		}
	}
	if tc := m.ToolCall; tc != nil && len(tc.FunctionCalls) > 0 {
		for _, f := range tc.FunctionCalls {
			// A quiet call made while speaking is not waited on: the turn ends as the speech does.
			if !g.quiet[f.Name] || !g.talking.Load() {
				g.called = true
			}
			args := string(f.Args)
			if args == "" || args == "null" {
				args = "{}"
			}
			emit(Event{Kind: Call, CallID: f.ID, Name: f.Name, Args: args})
		}
	}
	if sc := m.ServerContent; sc != nil {
		if sc.Interrupted {
			g.called = false
			g.flush(emit)
			emit(Event{Kind: Interrupt})
		}
		if sc.TurnComplete {
			// A turn segment that called functions is yielding for toolResponse, not ending the answer.
			if g.called {
				g.called = false
				emit(Event{Kind: Calls})
			} else {
				g.flush(emit)
				g.talking.Store(false)
				emit(Event{Kind: Done})
			}
		}
	}
}

// rateOf is the rate an audio type says, as in audio/pcm;rate=24000; Gemini's own when it says none.
func rateOf(mime string) int {
	if i := strings.Index(mime, "rate="); i >= 0 {
		if r, err := strconv.Atoi(mime[i+5:]); err == nil && r > 0 && r <= 48000 {
			return r
		}
	}
	return geminiRate
}
