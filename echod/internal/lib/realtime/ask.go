package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// One written question to Gemini's 2.5 Live model, beside the voice session: what it is asked to look up
// on the web (its Google Search is free on a key, where the newer models' is not), or to sum up. The
// model only speaks, so the answer read here is the transcript of its speech; the audio is dropped.

const askModel = "models/gemini-2.5-flash-native-audio-latest"

// mostAsked bounds an answer, in bytes.
const mostAsked = 8 << 10

// Ask puts question to the model under instructions, with Google Search when search is set, and answers
// what it said. Of c only the key and the endpoint are used.
func Ask(ctx context.Context, c Config, instructions, question string, search bool) (string, error) {
	addr, header, err := (&gemini{}).address(c)
	if err != nil {
		return "", err
	}
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, addr, header)
	if err != nil {
		return "", fmt.Errorf("realtime: ask: %w", err)
	}
	defer conn.Close()
	// A read in progress ends when the caller gives up.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	conn.SetReadLimit(4 << 20)
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetWriteDeadline(deadline)
	}

	setup := map[string]any{
		"model": askModel,
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			// No thinking aloud to itself: it takes longer, and a turn could end with thoughts and nothing said.
			"thinkingConfig": map[string]any{"thinkingBudget": 0},
		},
		"systemInstruction":        map[string]any{"parts": []any{map[string]any{"text": instructions}}},
		"outputAudioTranscription": map[string]any{},
	}
	if search {
		setup["tools"] = []any{map[string]any{"googleSearch": map[string]any{}}}
	}
	if err := conn.WriteJSON(map[string]any{"setup": setup}); err != nil {
		return "", fmt.Errorf("realtime: ask: %w", err)
	}

	var said strings.Builder
	start := time.Now()
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return "", fmt.Errorf("realtime: ask: after %s: %w", time.Since(start).Round(time.Second), err)
		}
		var m struct {
			SetupComplete *struct{} `json:"setupComplete"`
			ServerContent *struct {
				OutputTranscription *struct{ Text string } `json:"outputTranscription"`
				TurnComplete        bool                   `json:"turnComplete"`
				GenerationComplete  bool                   `json:"generationComplete"`
			} `json:"serverContent"`
		}
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		if m.SetupComplete != nil {
			if err := conn.WriteJSON(map[string]any{"realtimeInput": map[string]any{"text": question}}); err != nil {
				return "", fmt.Errorf("realtime: ask: %w", err)
			}
		}
		sc := m.ServerContent
		if sc == nil {
			continue
		}
		if sc.OutputTranscription != nil && said.Len() < mostAsked {
			said.WriteString(sc.OutputTranscription.Text)
		}
		// The turn completes only once the speech would have played out; what is said is all in by here.
		if sc.GenerationComplete && said.Len() > 0 || sc.TurnComplete {
			if answer := strings.TrimSpace(said.String()); answer != "" {
				return answer, nil
			}
			return "", errors.New("realtime: ask: no answer")
		}
	}
}
