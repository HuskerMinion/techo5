package realtime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// ending is how a provider ends a session: with a close, or by the connection going (no code).
type ending struct {
	first string // a message sent before it
	code  int
	text  string
}

// provider is a server that reads one message (the setup) and ends the session.
func provider(t *testing.T, e ending) string {
	t.Helper()
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_, _, _ = c.ReadMessage()
		if e.first != "" {
			_ = c.WriteMessage(websocket.TextMessage, []byte(e.first))
		}
		if e.code != 0 {
			// A close's reason has room for 123 bytes, and a longer one is cut off there.
			_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(e.code, e.text[:min(len(e.text), 123)]),
				time.Now().Add(time.Second))
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func isRefused(err error) bool {
	var r *Refused
	return errors.As(err, &r)
}

const geminiQuota = "You exceeded your current quota, please check your plan and billing details. For more information " +
	"on this error, head to: https://ai.google.dev/gemini-api/docs/rate-limits."

// Only what refuses the model is a Refused: a bad key, a project shut out, an error of the provider's own and a
// lost connection are not, whatever code they come with.
func TestOnlyARefusedModelIsRefused(t *testing.T) {
	for _, c := range []struct {
		name     string
		provider string
		end      ending
		refused  bool
	}{
		{"retired", Gemini, ending{code: 1008, text: "models/gemini-gone is not found for API version v1beta, or is not " +
			"supported for bidiGenerateContent. Call ListModels to see the list of available models"}, true},
		{"retired, a long name", Gemini, ending{code: 1008, text: "models/gemini-2.5-flash-preview-native-audio-dialog-" +
			"for-a-while is not found for API version v1beta, or is not supported for bidiGenerateContent."}, true},
		{"no live model", Gemini, ending{code: 1007, text: "gemini-text is not supported in the live api."}, true},
		{"quota used up", Gemini, ending{code: 1011, text: geminiQuota}, true},
		{"quota used up, once set up", Gemini, ending{first: `{"setupComplete":{}}`, code: 1011, text: geminiQuota}, true},
		{"bad key", Gemini, ending{code: 1007, text: "API key not valid. Please pass a valid API key."}, false},
		{"shut out", Gemini, ending{code: 1008, text: "Your project has been denied access. Please contact support."}, false},
		{"its own error", Gemini, ending{code: 1011, text: "Internal error encountered."}, false},
		{"its own error, once set up", Gemini, ending{first: `{"setupComplete":{}}`, code: 1011, text: "Internal error encountered."}, false},
		{"lost", Gemini, ending{}, false},
		{"lost, once set up", Gemini, ending{first: `{"setupComplete":{}}`}, false},
		{"retired", OpenAI, ending{first: `{"type":"error","error":{"type":"invalid_request_error","code":"model_not_found",` +
			`"message":"The model does not exist or you do not have access to it."}}`, code: 4004, text: "invalid_request_error.model_not_found"}, true},
		{"retired, said in the close only", OpenAI, ending{code: 4004, text: "invalid_request_error.model_not_found"}, true},
		{"quota used up", OpenAI, ending{first: `{"type":"response.done","response":{"status":"failed","status_details":` +
			`{"error":{"code":"insufficient_quota","message":"no more"}},"output":[]}}`}, true},
		{"bad key", OpenAI, ending{first: `{"type":"error","error":{"type":"invalid_request_error","code":"invalid_api_key",` +
			`"message":"Incorrect API key provided."}}`, code: 3000, text: "invalid_request_error.invalid_api_key"}, false},
		{"lost", OpenAI, ending{}, false},
	} {
		t.Run(c.provider+" "+c.name, func(t *testing.T) {
			s, err := Dial(context.Background(), Config{Provider: c.provider, Endpoint: provider(t, c.end), Model: "chosen"})
			if err == nil {
				defer s.Close()
				evs := collect(t, s, Failed)
				err = evs[len(evs)-1].Err
			}
			if err == nil || isRefused(err) != c.refused {
				t.Fatalf("refused %v, want %v: %v", isRefused(err), c.refused, err)
			}
		})
	}
}

// A provider can answer before there is a session at all.
func TestARefusalInPlaceOfASession(t *testing.T) {
	for _, c := range []struct {
		status  int
		body    string
		refused bool
	}{
		{http.StatusNotFound, `{"error":{"code":"model_not_found","message":"The model does not exist."}}`, true},
		{http.StatusTooManyRequests, `{"error":{"message":"You exceeded your current quota."}}`, true},
		{http.StatusBadRequest, `{"code":"Client specified an invalid argument","error":"Incorrect API key provided."}`, false},
		{http.StatusUnauthorized, "", false},
		{http.StatusUnauthorized, `{"error":{"code":"model_not_found"}}`, false}, // the status decides
		{http.StatusForbidden, `{"error":{"code":"model_not_found"}}`, false},
		{http.StatusInternalServerError, `{"error":{"message":"You exceeded your current quota."}}`, false},
		{http.StatusServiceUnavailable, `{"error":{"code":"insufficient_quota"}}`, false},
		{http.StatusNotFound, "404 page not found", false}, // a relay's address that is wrong
		{http.StatusServiceUnavailable, "", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		_, err := Dial(context.Background(), Config{Provider: XAI, Endpoint: "ws" + strings.TrimPrefix(srv.URL, "http"), Model: "chosen"})
		srv.Close()
		if err == nil || isRefused(err) != c.refused {
			t.Errorf("%d %s: refused %v, want %v: %v", c.status, c.body, isRefused(err), c.refused, err)
		}
	}
	// Nobody there.
	if _, err := Dial(context.Background(), Config{Provider: Gemini, Endpoint: "ws://127.0.0.1:1", Model: "chosen"}); err == nil || isRefused(err) {
		t.Errorf("%v", err)
	}
}

func TestDefaultModel(t *testing.T) {
	for p, want := range map[string]string{OpenAI: "gpt-realtime", XAI: "grok-voice", Gemini: geminiModel, "": ""} {
		if got := DefaultModel(p); got != want {
			t.Errorf("%q: %q, want %q", p, got, want)
		}
	}
}
