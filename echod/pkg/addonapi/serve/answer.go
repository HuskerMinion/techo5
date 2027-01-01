package serve

import (
	"context"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// answers: which Home Assistant entities an answer is about, and their states, told to every add-on
// granted answer.entities. The device decides which ones and what of them may be told (lib/answerfilter);
// here they are only passed on.

// AnswerWanted is whether an add-on granted answer.entities is connected: without one the device need
// not read anything.
func (s *Server) AnswerWanted() bool { return len(s.answerAddons()) > 0 }

// Answer says which entities an answer is about. Somebody asked for them, or an automation did, so each
// add-on told may bring its page up for a moment after (screen.open), as after one of its commands; not
// hold the screen, which only a command of its own allows, nor take the panel. A touch before an answer
// does not count for it, nor one on a block not set or patched since (answer.call).
func (s *Server) Answer(a addonapi.AnswerEntities) {
	if len(a.Entities) > addonapi.MaxAnswerEntities {
		a.Entities = a.Entities[:addonapi.MaxAnswerEntities]
	}
	inVoice := a.Voice && s.voiceActive()
	for _, id := range s.answerAddons() {
		s.mu.Lock()
		x := s.addons[id]
		s.mu.Unlock()
		if x != nil {
			// A patch still waiting on a home face was sent before this answer: it is committed first, so
			// that it does not count as drawn since.
			s.flushFacePatch(x)
		}
		s.mu.Lock()
		if x = s.addons[id]; x != nil {
			x.screen.answer, x.screen.touchedAt = a.Ask, time.Time{}
			x.screen.answerRev = x.screen.rev
			x.screen.askedAt, x.screen.answerAsked, x.screen.answerVoice = s.Now(), true, a.Voice
			x.screen.askedInVoice = x.screen.askedInVoice || inVoice
		}
		s.mu.Unlock()
		s.Emit(id, addonapi.EventAnswerEntities, a)
	}
}

// AnswerState says what state one of an answer's entities is in.
func (s *Server) AnswerState(st addonapi.AnswerState) {
	for _, id := range s.answerAddons() {
		s.Emit(id, addonapi.EventAnswerState, st)
	}
}

// answerOp is answer.call: something done with one of the last answer's entities, only for a person whose
// finger was just on the add-on's page or card, since that answer came.
func (s *Server) answerOp(c *conn, req addonapi.Request) (any, error) {
	var call addonapi.AnswerCall
	if err := args(req, &call); err != nil {
		return nil, err
	}
	if s.AnswerControl == nil {
		return nil, addonapi.Errorf(addonapi.CodeUnavailable, "this device runs no actions for an answer")
	}
	s.mu.Lock()
	at := c.a.screen.touchedAt
	touched := !at.IsZero() && s.Now().Sub(at) <= addonapi.ScreenOpenWindow && call.Ask == c.a.screen.touchedAsk
	s.mu.Unlock()
	if !touched {
		return nil, addonapi.Errorf(addonapi.CodeBusy, "%s is for %v after a touch on the add-on's page or card, and for the answer it was made on", addonapi.OpAnswerCall, addonapi.ScreenOpenWindow)
	}
	return nil, s.haRun(c, req.Op, func(ctx context.Context) error { return s.AnswerControl(ctx, call) })
}

// answerAddons is the add-ons told of answers: granted both capabilities, with a connection that has said
// hello.
func (s *Server) answerAddons() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for id, a := range s.addons {
		if !a.grant.Has(addonapi.CapAnswerEntities) || !a.grant.Has(addonapi.CapVoiceEvents) {
			continue
		}
		for c := range a.conns {
			if c.greeted() {
				out = append(out, id)
				break
			}
		}
	}
	return out
}
