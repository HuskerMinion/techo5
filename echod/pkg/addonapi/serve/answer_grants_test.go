package serve

import (
	"context"
	"testing"
	"time"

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

// A touch counts for the answer it was made on, and for no other, also one about the same entities.
func TestATouchIsNotForAnotherAnswer(t *testing.T) {
	r, c := answerRig(t, addonapi.CapScreen, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities, addonapi.CapAnswerControl)
	ran := 0
	r.s.AnswerControl = func(context.Context, addonapi.AnswerCall) error { ran++; return nil }
	call := func(ask uint64) error {
		return c.AnswerCall(ctx(t), addonapi.AnswerCall{Ask: ask, Entity: "light.example", Action: "turn_on"})
	}
	answer := func(ask uint64) {
		r.s.Answer(addonapi.AnswerEntities{Ask: ask, Entities: []string{"light.example"}})
	}
	answer(1)
	r.s.touched("meals")
	answer(2)
	for _, ask := range []uint64{1, 2} {
		if err := call(ask); code(err) != addonapi.CodeBusy || ran != 0 {
			t.Errorf("a touch of answer 1, ask %d: %v, ran %d", ask, err, ran)
		}
	}
	r.s.touched("meals")
	if err := call(1); code(err) != addonapi.CodeBusy || ran != 0 {
		t.Errorf("a touch of answer 2, ask 1: %v, ran %d", err, ran)
	}
	if err := call(2); err != nil || ran != 1 {
		t.Errorf("a touch of answer 2, ask 2: %v, ran %d", err, ran)
	}
}

// An answer brings back no command for screen.hold: only one given in the turn itself is still good.
func TestAnAnswerKeepsNoOldCommandForAHold(t *testing.T) {
	a := addonapi.AnswerEntities{Ask: 1, Voice: true, Entities: []string{"light.example"}}
	later := addonapi.ScreenOpenWindow + time.Second
	for _, c := range []struct {
		name            string
		inTurn, turnEnd bool
		want            bool
	}{
		{"a command before the turn", false, false, false},
		{"a command before the turn, once it ended", false, true, false},
		{"a command in the turn", true, false, true},
		{"a command in the turn, once it ended", true, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, client := answerRig(t, addonapi.CapScreen, addonapi.CapScreenHold, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities)
			if !c.inTurn {
				r.s.homeAsked("meals")
				r.advance(later)
			}
			r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceThinking})
			if c.inTurn {
				r.s.homeAsked("meals")
				r.advance(later)
			}
			r.s.Answer(a)
			if c.turnEnd {
				r.s.Voice(addonapi.VoiceEvent{State: addonapi.VoiceIdle})
			}
			err := client.HoldScreen(ctx(t))
			if c.want && err != nil {
				t.Errorf("screen.hold: %v", err)
			}
			if !c.want && code(err) != addonapi.CodeBusy {
				t.Errorf("screen.hold: %v, want busy", err)
			}
		})
	}
}
