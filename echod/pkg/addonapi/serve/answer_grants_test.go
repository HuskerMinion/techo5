package serve

import (
	"context"
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// An answer asks for no panel, and takes nothing from a tap or a command that still does.
func TestAnAnswerAllowsNoPanel(t *testing.T) {
	a := addonapi.AnswerEntities{Ask: 1, Voice: true, Entities: []string{"light.example"}}
	for _, c := range []struct {
		name  string
		asked func(s *Server)
		want  bool
	}{
		{"an answer alone", func(s *Server) { s.Answer(a) }, false},
		{"a tap, then an answer", func(s *Server) { s.Asked("meals"); s.Answer(a) }, true},
		{"a command, then an answer", func(s *Server) { s.homeAsked("meals"); s.Answer(a) }, true},
		{"a text, then an answer", func(s *Server) { s.textAsked("meals"); s.Answer(a) }, true},
		{"a tap, then an answer and its page", func(s *Server) { s.Asked("meals"); s.Answer(a) }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, everything)
			p := &fakePanel{audioDone: make(chan struct{})}
			r.s.SetScreen(&sink{})
			r.s.SetPanel(p)
			client := r.dial()
			c.asked(r.s)
			if c.name == "a tap, then an answer and its page" {
				// The answer's page is opened on the answer's own leave, not the tap's.
				if err := client.SetScene(ctx(t), addonapi.OnPage, page); err != nil {
					t.Fatal(err)
				}
				if err := client.OpenScreen(ctx(t)); err != nil {
					t.Fatal(err)
				}
			}
			_, err := client.PanelTake(ctx(t))
			if c.want && err != nil {
				t.Errorf("panel.take: %v", err)
			}
			if !c.want && code(err) != addonapi.CodeBusy {
				t.Errorf("panel.take: %v, want busy", err)
			}
			if err == nil {
				_ = client.PanelRelease(context.Background())
			}
		})
	}
}

// Each answer allows one screen.open, which does not count against the add-on's own.
func TestAnAnswersOpenIsNotCounted(t *testing.T) {
	r, c := answerRig(t, addonapi.CapScreen, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
	for i := range addonapi.ScreenOpenBurst + 3 {
		r.s.Answer(addonapi.AnswerEntities{Ask: uint64(i + 1), Entities: []string{"light.example"}})
		if err := c.OpenScreen(ctx(t)); err != nil {
			t.Fatalf("open %d: %v", i+1, err)
		}
	}
	if err := c.OpenScreen(ctx(t)); code(err) != addonapi.CodeBusy {
		t.Errorf("a second open: %v", err)
	}
}

// A touch counts for the answer it was made on, and for no other entities.
func TestATouchIsNotForAnotherAnswer(t *testing.T) {
	r, c := answerRig(t, addonapi.CapScreen, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities, addonapi.CapAnswerControl)
	ran := 0
	r.s.AnswerControl = func(context.Context, addonapi.AnswerCall) error { ran++; return nil }
	call := addonapi.AnswerCall{Ask: 1, Entity: "light.example", Action: "turn_on"}
	answer := func(ids ...string) {
		r.s.Answer(addonapi.AnswerEntities{Ask: 1, Entities: ids})
	}
	answer("light.example", "switch.example")
	r.s.touched("meals")
	answer("switch.example", "light.example")
	if err := c.AnswerCall(ctx(t), call); err != nil || ran != 1 {
		t.Errorf("the same entities: %v, ran %d", err, ran)
	}
	answer("cover.example")
	if err := c.AnswerCall(ctx(t), call); code(err) != addonapi.CodeBusy || ran != 1 {
		t.Errorf("other entities: %v, ran %d", err, ran)
	}
}
