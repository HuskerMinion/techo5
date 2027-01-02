package voice

import (
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
)

func earlyCall(id, name, args string) realtime.Event {
	return realtime.Event{Kind: realtime.Call, CallID: id, Name: name, Args: args, Early: true}
}

func (g *rtRig) waitEarly(t *testing.T, n int) {
	t.Helper()
	waitUntilT(t, func() bool {
		g.r.mu.Lock()
		defer g.r.mu.Unlock()
		return g.r.turn != nil && len(g.r.turn.early) == n
	})
}

// order is what a session was sent, without the microphone's pieces.
func (s *fakeSession) order() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(slices.DeleteFunc(slices.Clone(s.sent), func(w string) bool { return w == "audio" }), " ")
}

// A call made while the person is still speaking is not run, Home Assistant's, the device's own or an
// add-on's (#1496). Each is answered as the speech ends, before the answer is asked for, and the call the
// model then makes runs: nothing of the early ones counts for the lockout or is remembered.
func TestACallBeforeTheEndOfSpeechIsNotRun(t *testing.T) {
	g := newRTRig(t)
	s := g.wake(t)
	_ = g.r.Audio(frame(320))
	s.events <- earlyCall("1", "HassTurnOn", `{"name":"lamp"}`)
	s.events <- earlyCall("2", "set_timer", `{}`)
	s.events <- earlyCall("3", "calendar_get_events", `{}`)
	s.events <- realtime.Event{Kind: realtime.Calls}
	g.waitEarly(t, 3)
	if got := s.order(); got != "" {
		t.Fatalf("sent while the person speaks: %s", got)
	}

	_ = g.r.End()
	if got := s.order(); got != "result result result end" {
		t.Fatalf("sent at the end of speech: %s", got)
	}
	g.answer(t, s, heard("switch the new one on"), calls("HassTurnOn", `{"name":"new"}`),
		realtime.Event{Kind: realtime.Calls}, said("It is on."))
	results, _, _ := s.snapshot()
	if len(results) != 4 {
		t.Fatalf("results: %q", results)
	}
	for _, out := range results[:3] {
		if !strings.HasSuffix(out, "="+tooEarly) {
			t.Errorf("an early call was answered %q", out)
		}
	}
	if results[3] != "HassTurnOn=done HassTurnOn" {
		t.Errorf("the call after the end of speech: %q", results[3])
	}
	s.mu.Lock()
	if s.goOns != 1 {
		t.Errorf("asked to go on %d times, want once", s.goOns)
	}
	s.mu.Unlock()
	g.end()
	if note := toldAtOpen(t, g.wake(t)); strings.Contains(note, "lamp") || !strings.Contains(note, "new") {
		t.Errorf("remembered: %s", note)
	}
}

// One that was made too early and is only reached once the person has finished is answered at once.
func TestAnEarlyCallReachedAfterTheEndOfSpeech(t *testing.T) {
	g := newRTRig(t)
	s := g.wake(t)
	_ = g.r.End()
	s.events <- earlyCall("1", "HassTurnOn", `{}`)
	s.events <- realtime.Event{Kind: realtime.Calls}
	g.answer(t, s, said("Which one?"))
	s.mu.Lock()
	goOns := s.goOns
	s.mu.Unlock()
	if s.order() != "end result" || goOns != 0 {
		t.Fatalf("sent %q, asked to go on %d times: the end of speech asks for the answer", s.order(), goOns)
	}
	if results, _, _ := s.snapshot(); results[0] != "HassTurnOn="+tooEarly {
		t.Fatalf("answered %q", results)
	}
}

// The same when all of the speech came before the session was open.
func TestAnEarlyCallInASessionOpenedLate(t *testing.T) {
	g := newRTRig(t)
	_ = g.r.Start("")
	_ = g.r.End()
	s := g.waitDial(t)
	g.opened(t, s)
	s.events <- earlyCall("1", "HassTurnOn", `{}`)
	waitUntilT(t, func() bool { return strings.Contains(s.order(), "result") })
}

// In a follow-up the person is speaking again: a call made then waits for its own end of speech.
func TestAnEarlyCallInAFollowUp(t *testing.T) {
	g := newRTRig(t)
	s := g.wake(t)
	_ = g.r.End()
	g.answer(t, s, said("Which one?"))
	if err := g.r.resume(g.r.generation()); err != nil {
		t.Fatal(err)
	}
	s.events <- earlyCall("1", "HassTurnOn", `{}`)
	g.waitEarly(t, 1)
	if got := s.order(); got != "end" {
		t.Fatalf("sent while the person speaks: %s", got)
	}
	_ = g.r.End()
	if got := s.order(); got != "end result end" {
		t.Fatalf("sent: %s", got)
	}
}

// A chosen model that calls something before the end of speech can still be refused: the session with the
// provider's own then has all that was said, and nothing of the call.
func TestAnEarlyCallOfAModelThenRefused(t *testing.T) {
	first := newFakeSession()
	g := newChosenRig(t, func() (rtSession, error) { return first, nil })
	_ = g.r.Start("")
	g.opened(t, first)
	_ = g.r.Audio(frame(320))
	first.events <- earlyCall("1", "HassTurnOn", `{}`)
	first.events <- realtime.Event{Kind: realtime.Calls}
	g.waitEarly(t, 1)
	_ = g.r.End()
	first.events <- realtime.Event{Kind: realtime.Failed, Err: errQuota}
	var own *fakeSession
	waitUntilT(t, func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		if n := len(g.sess); n > 0 && g.sess[n-1] != first {
			own = g.sess[n-1]
		}
		return own != nil
	})
	waitUntilT(t, own.has(320, 1))
	if got := own.order(); got != "end" {
		t.Errorf("the second session was sent %q", got)
	}
	g.tried(t, "the-new-one", "")
}
