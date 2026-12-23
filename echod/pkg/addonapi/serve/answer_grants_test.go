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
		r.advance(time.Second) // answer.call's own rate
		return c.AnswerCall(ctx(t), addonapi.AnswerCall{Ask: ask, Entity: "light.example", Action: "turn_on"})
	}
	answer := func(ask uint64) {
		r.s.Answer(addonapi.AnswerEntities{Ask: ask, Entities: []string{"light.example"}})
	}
	// Each surface: its page or card set anew, and a tap on its button or chip.
	for _, on := range []string{addonapi.OnPage, addonapi.OnCard} {
		button := func(label string) addonapi.Block {
			if on == addonapi.OnCard {
				return addonapi.Chip("next", label, "")
			}
			return addonapi.Button("next", label, "")
		}
		set := func() {
			scene := addonapi.Column(addonapi.Block{Type: addonapi.BlockText, ID: "step", Text: "Step 1"}, addonapi.Row(button("Next")))
			if err := c.SetScene(ctx(t), on, scene); err != nil {
				t.Fatal(err)
			}
			r.s.Shown("meals", on, true)
		}
		tap := func() {
			if !touch(r, "meals", on, "next") {
				t.Fatalf("%s: the tap was not sent", on)
			}
		}
		patch := func(id string, b addonapi.Block) {
			if err := c.PatchScene(ctx(t), on, id, b); err != nil {
				t.Fatal(err)
			}
		}
		refused := func(what string, asks ...uint64) {
			before := ran
			for _, ask := range asks {
				if err := call(ask); code(err) != addonapi.CodeBusy || ran != before {
					t.Errorf("%s: %s, ask %d: %v, ran %d", on, what, ask, err, ran-before)
				}
			}
		}
		runs := func(what string, ask uint64) {
			before := ran
			if err := call(ask); err != nil || ran != before+1 {
				t.Errorf("%s: %s, ask %d: %v, ran %d", on, what, ask, err, ran-before)
			}
		}

		answer(1)
		set()
		tap()
		runs("a tap on what was set for the answer", 1)
		answer(2)
		refused("a tap of answer 1", 1, 2)
		tap()
		refused("a tap on what is still drawn for answer 1", 1, 2)
		set()
		tap()
		refused("a tap on what was set for answer 2", 1)
		runs("a tap on what was set for answer 2", 2)

		answer(3)
		patch("step", addonapi.Text("Step 2"))
		tap()
		refused("a patch of another block", 3)
		patch("next", button("Again"))
		tap()
		runs("a patch of the button", 3)
	}

	// A toggle changed is as a button tapped.
	toggle := addonapi.Column(addonapi.Toggle("warm", "Keep warm", false))
	set := func() {
		if err := c.SetScene(ctx(t), addonapi.OnPage, toggle); err != nil {
			t.Fatal(err)
		}
		r.s.Shown("meals", addonapi.OnPage, true)
	}
	flip := func() {
		sc, _ := r.s.Scene("meals", addonapi.OnPage)
		if !r.s.Change("meals", addonapi.OnPage, "warm", sc.Rev, true) {
			t.Fatal("the toggle was not sent")
		}
	}
	answer(4)
	set()
	answer(5)
	flip()
	before := ran
	if err := call(5); code(err) != addonapi.CodeBusy || ran != before {
		t.Errorf("a toggle still drawn for the answer before: %v", err)
	}
	set()
	flip()
	if err := call(5); err != nil || ran != before+1 {
		t.Errorf("a toggle set for the answer: %v", err)
	}
}

// A patch still waiting on a home face when an answer comes was sent for what was there before: its
// block takes no touch for the answer.
func TestAWaitingFacePatchIsNotDrawnForAnAnswer(t *testing.T) {
	oldEvery := facePatchEvery
	facePatchEvery = 10 * time.Second
	t.Cleanup(func() { facePatchEvery = oldEvery })

	r, c := answerRig(t, addonapi.CapScreen, addonapi.CapVoiceEvents, addonapi.CapAnswerEntities, addonapi.CapAnswerControl, addonapi.CapScreenFace)
	r.s.AnswerControl = func(context.Context, addonapi.AnswerCall) error { return nil }
	r.s.SetFaceState("meals", true, addonapi.FaceReasonShown)
	for _, label := range []string{"Now", "Waiting"} {
		if err := c.PatchScene(ctx(t), addonapi.OnPage, "next", addonapi.Button("next", label, "")); err != nil {
			t.Fatal(err)
		}
	}
	r.s.Answer(addonapi.AnswerEntities{Ask: 1, Entities: []string{"light.example"}})
	r.s.mu.Lock()
	a := r.s.addons["meals"]
	r.s.mu.Unlock()
	r.s.flushFacePatch(a) // as its timer would
	if !touch(r, "meals", addonapi.OnPage, "next") {
		t.Fatal("the tap was not sent")
	}
	err := c.AnswerCall(ctx(t), addonapi.AnswerCall{Ask: 1, Entity: "light.example", Action: "turn_on"})
	if code(err) != addonapi.CodeBusy {
		t.Errorf("a tap on a patch sent before the answer: %v", err)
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
