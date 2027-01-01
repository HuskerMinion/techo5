package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const answer = `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`

func TestReasoningIsAskedFor(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/v1", Reasoning: "medium"}
	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatal(err)
	}
	if got["reasoning_effort"] != "medium" {
		t.Errorf("reasoning_effort %v", got["reasoning_effort"])
	}
	if k, _ := got["chat_template_kwargs"].(map[string]any); k["reasoning_effort"] != "medium" {
		t.Errorf("chat_template_kwargs %v", got["chat_template_kwargs"])
	}

	c.Reasoning = ""
	got = nil
	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["reasoning_effort"]; ok {
		t.Errorf("asked for reasoning without a setting: %v", got)
	}
}

// A server that refuses the setting is asked again without it, and not asked with it after.
func TestReasoningRefusedIsDropped(t *testing.T) {
	var with, without atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		if _, ok := req["reasoning_effort"]; ok {
			with.Add(1)
			http.Error(w, `{"error":{"message":"Unrecognized request argument supplied: reasoning_effort"}}`, http.StatusBadRequest)
			return
		}
		without.Add(1)
		w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/v1", Reasoning: "medium"}
	for range 2 {
		m, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil)
		if err != nil || m.Content != "ok" {
			t.Fatalf("%v %q", err, m.Content)
		}
	}
	if with.Load() != 1 || without.Load() != 2 {
		t.Errorf("asked with it %d times, without %d", with.Load(), without.Load())
	}
}

// A server error with the setting is asked once more without it, and the setting is still asked for next time.
func TestReasoningServerErrorRetriesWithout(t *testing.T) {
	var with, without atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		if _, ok := req["reasoning_effort"]; ok {
			with.Add(1)
			http.Error(w, `{"error":{"code":500,"message":"The model produced output that does not match the expected format"}}`, http.StatusInternalServerError)
			return
		}
		without.Add(1)
		w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/v1", Reasoning: "medium"}
	for range 2 {
		if m, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil); err != nil || m.Content != "ok" {
			t.Fatalf("%v %q", err, m.Content)
		}
	}
	if with.Load() != 2 || without.Load() != 2 {
		t.Errorf("asked with it %d times, without %d", with.Load(), without.Load())
	}
}

// Any other refusal is the conversation's, and stands.
func TestOtherRefusalsStand(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		http.Error(w, `{"error":{"message":"the request exceeds the available context size"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/v1", Reasoning: "medium"}
	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil); err == nil {
		t.Fatal("no error")
	}
	if n.Load() != 1 {
		t.Errorf("asked %d times", n.Load())
	}
	if _, refused := noReasoning.Load(endpoint(c.Base)); refused {
		t.Error("took a context refusal for a reasoning one")
	}
}

// A model that takes only its default temperature, as OpenAI's reasoning ones do, is asked again without
// one, and not asked with one after; another model of the same server still is. The refusal is not taken
// for one of the reasoning setting.
func TestTemperatureRefusedIsDropped(t *testing.T) {
	for _, reasoning := range []string{"", "medium"} {
		var with, without, reasoned atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req map[string]any
			json.NewDecoder(r.Body).Decode(&req)
			if _, ok := req["temperature"]; ok {
				with.Add(1)
				if req["model"] == "thinker" {
					http.Error(w, `{"error":{"message":"Unsupported value: 'temperature' does not support 0.2 with this model. Only the default (1) value is supported.",`+
						`"type":"invalid_request_error","param":"temperature","code":"unsupported_value"}}`, http.StatusBadRequest)
					return
				}
			} else {
				without.Add(1)
			}
			if req["reasoning_effort"] == "medium" {
				reasoned.Add(1)
			}
			w.Write([]byte(answer))
		}))
		defer srv.Close()
		for _, model := range []string{"thinker", "thinker", "other"} {
			c := &Client{Base: srv.URL + "/v1", Model: model, Reasoning: reasoning}
			if m, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil); err != nil || m.Content != "ok" {
				t.Fatalf("%s, reasoning %q: %v %q", model, reasoning, err, m.Content)
			}
		}
		if with.Load() != 2 || without.Load() != 2 {
			t.Errorf("reasoning %q: asked with it %d times, without %d", reasoning, with.Load(), without.Load())
		}
		if reasoning != "" && reasoned.Load() != 3 {
			t.Errorf("reasoning asked for in %d answers of 3", reasoned.Load())
		}
	}
}

// A refusal of something else with the word in it, a tool's name here, stands, and the model is still
// asked with a temperature.
func TestTemperatureInAnotherRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"Invalid schema for function 'heater_set_temperature'"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/v1", Model: "m"}
	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil); err == nil {
		t.Fatal("no error")
	}
	if _, refused := noTemperature.Load(endpoint(c.Base) + " " + c.Model); refused {
		t.Error("took a tool's refusal for one of the temperature")
	}
}
