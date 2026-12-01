package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Provider metadata on a tool call or assistant message (such as Gemini's thought_signature under
// extra_content) comes back unchanged when the message is sent in the next round.
func TestExtraContentRoundTrips(t *testing.T) {
	const (
		msgExtra = `{"google":{"thought_signature":"msg-sig"}}`
		tcExtra  = `{"google":{"thought_signature":"call-sig"}}`
	)
	var round int
	var secondReq struct {
		Messages []struct {
			Role         string          `json:"role"`
			ExtraContent json.RawMessage `json:"extra_content"`
			ToolCalls    []struct {
				ID           string          `json:"id"`
				ExtraContent json.RawMessage `json:"extra_content"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		round++
		if round == 1 {
			w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","extra_content":` + msgExtra + `,"tool_calls":[{"id":"c1","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"weather\"}"},"extra_content":` + tcExtra + `}]}}]}`))
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&secondReq); err != nil {
			t.Errorf("decode round 2: %v", err)
		}
		w.Write([]byte(answer))
	}))
	defer srv.Close()

	c := &Client{Base: srv.URL + "/v1"}
	msgs := []Message{{Role: "user", Content: "check the weather"}}
	m, err := c.Chat(context.Background(), msgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	msgs = append(msgs, m, Message{Role: "tool", ToolCallID: "c1", Name: "web_search", Content: "sunny"})
	if _, err := c.Chat(context.Background(), msgs, nil); err != nil {
		t.Fatal(err)
	}
	if len(secondReq.Messages) != 3 || len(secondReq.Messages[1].ToolCalls) != 1 {
		t.Fatalf("unexpected round 2 messages: %+v", secondReq.Messages)
	}
	if got := string(secondReq.Messages[1].ExtraContent); got != msgExtra {
		t.Errorf("message extra_content = %s, want %s", got, msgExtra)
	}
	if got := string(secondReq.Messages[1].ToolCalls[0].ExtraContent); got != tcExtra {
		t.Errorf("tool_call extra_content = %s, want %s", got, tcExtra)
	}
}

// Servers that do not return extra_content see no extra_content field sent back.
func TestExtraContentOmittedWhenAbsent(t *testing.T) {
	var round int
	var secondRaw map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		round++
		if round == 1 {
			w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"set_timer","arguments":"{\"seconds\":60}"}}]}}]}`))
			return
		}
		json.NewDecoder(r.Body).Decode(&secondRaw)
		w.Write([]byte(answer))
	}))
	defer srv.Close()

	c := &Client{Base: srv.URL + "/v1"}
	msgs := []Message{{Role: "user", Content: "set a timer"}}
	m, err := c.Chat(context.Background(), msgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	msgs = append(msgs, m, Message{Role: "tool", ToolCallID: "c1", Name: "set_timer", Content: "ok"})
	if _, err := c.Chat(context.Background(), msgs, nil); err != nil {
		t.Fatal(err)
	}
	rawMsgs, _ := secondRaw["messages"].([]any)
	asst, _ := rawMsgs[1].(map[string]any)
	if _, ok := asst["extra_content"]; ok {
		t.Errorf("unexpected extra_content on message: %v", asst)
	}
	tcs, _ := asst["tool_calls"].([]any)
	tc, _ := tcs[0].(map[string]any)
	if _, ok := tc["extra_content"]; ok {
		t.Errorf("unexpected extra_content on tool_call: %v", tc)
	}
}

// Servers that serialize extra_content as JSON null have it cleared to nil so omitempty leaves it out on
// the next turn instead of sending extra_content: null back.
func TestExtraContentOmittedWhenNull(t *testing.T) {
	var round int
	var secondRaw map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		round++
		if round == 1 {
			w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","extra_content": null ,"tool_calls":[{"id":"c1","type":"function","function":{"name":"set_timer","arguments":"{\"seconds\":60}"},"extra_content":null}]}}]}`))
			return
		}
		json.NewDecoder(r.Body).Decode(&secondRaw)
		w.Write([]byte(answer))
	}))
	defer srv.Close()

	c := &Client{Base: srv.URL + "/v1"}
	msgs := []Message{{Role: "user", Content: "set a timer"}}
	m, err := c.Chat(context.Background(), msgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.ExtraContent != nil || m.ToolCalls[0].ExtraContent != nil {
		t.Fatalf("null ExtraContent kept: msg=%q tc=%q", m.ExtraContent, m.ToolCalls[0].ExtraContent)
	}
	msgs = append(msgs, m, Message{Role: "tool", ToolCallID: "c1", Name: "set_timer", Content: "ok"})
	if _, err := c.Chat(context.Background(), msgs, nil); err != nil {
		t.Fatal(err)
	}
	rawMsgs, _ := secondRaw["messages"].([]any)
	asst, _ := rawMsgs[1].(map[string]any)
	if _, ok := asst["extra_content"]; ok {
		t.Errorf("unexpected null extra_content on message: %v", asst)
	}
	tcs, _ := asst["tool_calls"].([]any)
	tc, _ := tcs[0].(map[string]any)
	if _, ok := tc["extra_content"]; ok {
		t.Errorf("unexpected null extra_content on tool_call: %v", tc)
	}
}
