package serve

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The screen.open an answer allows opens an answer's page; one that a command or a tap allows, after an
// answer or once the answer's was used, opens an ordinary one.
func TestScreenOpenSaysItIsForAnAnswer(t *testing.T) {
	a := addonapi.AnswerEntities{Ask: 1, Voice: true, Entities: []string{"light.example"}}
	for _, c := range []struct {
		name  string
		after func(s *Server)
		want  string
	}{
		{"answer", func(*Server) {}, "open-answer meals"},
		// An automation's answer is no part of a conversation going on, which keeps its picture.
		{"an automation's answer", func(s *Server) { s.Answer(addonapi.AnswerEntities{Ask: 2, Entities: a.Entities}) }, "open meals"},
		{"command", func(s *Server) { s.homeAsked("meals") }, "open meals"},
		{"text", func(s *Server) { s.textAsked("meals") }, "open meals"},
		{"the assistant's command", func(s *Server) { s.assistantAsked("meals") }, "open meals"},
		{"tap", func(s *Server) { s.Asked("meals") }, "open meals"},
		{"left, then a tap", func(s *Server) { s.Left("meals"); s.Asked("meals") }, "open meals"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, client := answerRig(t, addonapi.CapScreen, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
			k := &sink{}
			r.s.SetScreen(k)
			r.s.Answer(a)
			c.after(r.s)
			if err := client.OpenScreen(ctx(t)); err != nil {
				t.Fatal(err)
			}
			for _, call := range []string{"open meals", "open-answer meals"} {
				want := 0
				if call == c.want {
					want = 1
				}
				if got := k.count(call); got != want {
					t.Errorf("%q: %d, want %d", call, got, want)
				}
			}
		})
	}

	// The answer is used up by the open it allowed.
	r, client := answerRig(t, addonapi.CapScreen, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	k := &sink{}
	r.s.SetScreen(k)
	r.s.Answer(a)
	if err := client.OpenScreen(ctx(t)); err != nil {
		t.Fatal(err)
	}
	r.s.mu.Lock()
	left := r.s.addons["meals"].screen.answerAsked
	r.s.mu.Unlock()
	if left {
		t.Error("the answer is still noted after its page was opened")
	}
}
