package voice

import (
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
)

// saying is a piece of an answer's audio, tenths of a second long, with what had been heard by then.
func saying(heard string, tenths int) realtime.Event {
	return realtime.Event{Kind: realtime.Audio, Text: heard, PCM: make([]int16, 2400*tenths), Rate: 24000}
}

// answered is what the conversation is told of a turn in which evs happened, up to the turn's end: the events,
// what was heard, and how much of the answer is spoken, in tenths of a second.
func answered(t *testing.T, g *rtRig, s *fakeSession, evs ...realtime.Event) (kinds []eventKind, heard []string, tenths int) {
	t.Helper()
	g.mu.Lock()
	g.posted = nil
	g.mu.Unlock()
	for _, e := range evs {
		s.events <- e
	}
	ends := func(e event) bool { return e.kind == evStopped || e.kind == evRunEnd }
	waitUntilT(t, func() bool { g.mu.Lock(); defer g.mu.Unlock(); return slices.ContainsFunc(g.posted, ends) })
	g.mu.Lock()
	defer g.mu.Unlock()
	rate, bytes := 0, 0
	for _, e := range g.posted {
		kinds = append(kinds, e.kind)
		switch e.kind {
		case evHeard:
			heard = append(heard, e.text)
		case evStreamAudio:
			rate, bytes = e.rate, bytes+len(e.audio)
		}
	}
	if rate > 0 {
		tenths = (bytes/2*10 + rate/2) / rate
	}
	return kinds, heard, tenths
}

func openTurn(t *testing.T) (*rtRig, *fakeSession) {
	t.Helper()
	g := newRTRig(t)
	_ = g.r.Start("Hey Luna")
	s := g.waitDial(t)
	waitUntilT(t, func() bool { g.r.mu.Lock(); defer g.r.mu.Unlock(); return g.r.turn != nil })
	return g, s
}

// What realtime voice says to only a stop is not spoken, and the conversation is over, whenever the words come:
// as they are made out (Gemini) or whole (OpenAI), with a short answer or a long one.
func TestOnlyAStopIsNotAnswered(t *testing.T) {
	done := realtime.Event{Kind: realtime.Done}
	whole := func(s string) realtime.Event { return realtime.Event{Kind: realtime.Heard, Text: s} }
	for name, c := range map[string]struct {
		evs    []realtime.Event
		heard  string
		tenths int // spoken before it was known
	}{
		"a short answer":          {[]realtime.Event{saying("Aus.", 3), saying("Aus.", 3), whole("Aus."), done}, "Aus.", 0},
		"a long answer":           {[]realtime.Event{saying("Hey Luna, aus", 6), saying("Hey Luna, aus", 6)}, "Hey Luna, aus", 0},
		"the words whole":         {[]realtime.Event{whole("Stop"), saying("", 1)}, "Stop", 0},
		"the words late":          {[]realtime.Event{saying("", 2), saying("Stopp", 6), saying("Stopp", 6)}, "Stopp", 2},
		"the words late, whole":   {[]realtime.Event{saying("", 2), whole("Stop."), saying("", 1)}, "Stop.", 2},
		"what was said before it": {[]realtime.Event{saying("Gestartet. Hey Luna aus", 11)}, "Gestartet. Hey Luna aus", 0},
	} {
		g, s := openTurn(t)
		kinds, heard, tenths := answered(t, g, s, c.evs...)
		if kinds[len(kinds)-1] != evStopped || !slices.Equal(heard, []string{c.heard}) || tenths != c.tenths {
			t.Errorf("%s: told %v, heard %q, %d tenths of a second spoken", name, kinds, heard, tenths)
		}
	}
}

// Words that go on after a stop make it a request: all of its answer is spoken, what was held first.
func TestAStopThatGoesOnIsAnswered(t *testing.T) {
	done := realtime.Event{Kind: realtime.Done}
	whole := realtime.Event{Kind: realtime.Heard, Text: "Aus welchem Land kommst du?"}
	for name, evs := range map[string][]realtime.Event{
		"while it is held":   {saying("Aus", 4), saying("Aus", 4), saying("Aus welchem", 4), whole, done},
		"as the answer ends": {saying("Aus", 4), saying("Aus", 4), saying("Aus", 1), whole, done},
	} {
		want := 0
		for _, e := range evs {
			want += len(e.PCM) / 2400
		}
		g, s := openTurn(t)
		if kinds, _, tenths := answered(t, g, s, evs...); tenths != want || kinds[len(kinds)-1] != evRunEnd {
			t.Errorf("%s: told %v, %d tenths of a second spoken, want %d", name, kinds, tenths, want)
		}
	}
}

// A stop of something with a short name is a request: its answer is spoken, as the words come or whole.
func TestAStopOfSomethingShortIsAnswered(t *testing.T) {
	done := realtime.Event{Kind: realtime.Done}
	for _, text := range []string{"TV off", "AC off", "TV aus", "PC ausschalten"} {
		whole := realtime.Event{Kind: realtime.Heard, Text: text}
		for _, evs := range [][]realtime.Event{
			{saying(text, 6), saying(text, 6), whole, done},
			{whole, saying("", 12), done},
		} {
			g, s := openTurn(t)
			if kinds, _, tenths := answered(t, g, s, evs...); tenths != 12 || kinds[len(kinds)-1] != evRunEnd {
				t.Errorf("%q: told %v, %d tenths of a second spoken, want 12", text, kinds, tenths)
			}
		}
	}
}

// A stop is not answered after a tool call either, where an answer said again is held back (realtime_repeat.go),
// and one that goes on as a request is, with what was held in its order.
func TestAStopAfterAnAnswerAndACall(t *testing.T) {
	words := func(s string) realtime.Event { return realtime.Event{Kind: realtime.Saying, Text: s} }
	call := realtime.Event{Kind: realtime.Call, CallID: "1", Name: "set_timer", Args: "{}"}
	calls, done := realtime.Event{Kind: realtime.Calls}, realtime.Event{Kind: realtime.Done}
	for name, c := range map[string]struct {
		evs    []realtime.Event
		ends   eventKind
		tenths int
	}{
		"a stop": {[]realtime.Event{words("It is off."), saying("", 2), call, calls,
			words("It is off."), saying("Aus", 5), saying("Aus", 6)}, evStopped, 2},
		"one that goes on": {[]realtime.Event{words("It is off."), saying("", 2), call, calls,
			saying("", 3), saying("Aus", 4), saying("Aus welchem Land", 4), words("From here."), done}, evRunEnd, 13},
	} {
		g, s := openTurn(t)
		if kinds, _, tenths := answered(t, g, s, c.evs...); kinds[len(kinds)-1] != c.ends || tenths != c.tenths {
			t.Errorf("%s: told %v, %d tenths of a second spoken, want %d", name, kinds, tenths, c.tenths)
		}
	}
}

// What the model does about a stop, before it speaks, is done: it may be for the music.
func TestWhatAStopIsForIsDone(t *testing.T) {
	g, s := openTurn(t)
	kinds, _, tenths := answered(t, g, s,
		realtime.Event{Kind: realtime.Call, CallID: "1", Name: "set_timer", Args: "{}"},
		realtime.Event{Kind: realtime.Calls}, saying("Stopp", 12))
	if len(g.gate.ran) != 1 || kinds[len(kinds)-1] != evStopped || tenths != 0 {
		t.Errorf("ran %q, told %v, %d tenths of a second spoken", g.gate.ran, kinds, tenths)
	}
}

// A follow-up in the same session is judged by its own words, and not before they are all there: that the
// question before it was heard whole says nothing of them.
func TestAFollowUpIsJudgedByItsOwnWords(t *testing.T) {
	done := realtime.Event{Kind: realtime.Done}
	for name, c := range map[string]struct {
		evs    []realtime.Event
		ends   eventKind
		tenths int
	}{
		"a stop":              {[]realtime.Event{saying("aus M.", 5), done}, evStopped, 0},
		"one that goes on":    {[]realtime.Event{saying("Aus", 4), saying("Aus welchem Land", 4), done}, evRunEnd, 8},
		"words not there yet": {[]realtime.Event{saying("", 5), done}, evRunEnd, 5},
	} {
		g, s := openTurn(t)
		kinds, _, tenths := answered(t, g, s, saying("What time", 5),
			realtime.Event{Kind: realtime.Heard, Text: "What time is it?"}, done)
		if tenths != 5 || kinds[len(kinds)-1] != evRunEnd {
			t.Fatalf("the question: told %v, %d tenths of a second spoken", kinds, tenths)
		}
		if kinds, _, tenths := answered(t, g, s, c.evs...); kinds[len(kinds)-1] != c.ends || tenths != c.tenths {
			t.Errorf("%s: told %v, %d tenths of a second spoken", name, kinds, tenths)
		}
	}
}

// A stop whose words come after its answer (OpenAI) is of the exchange that is over: the follow-up is answered, and a
// stop in the follow-up itself is still one.
func TestALateStopIsNotTheFollowUps(t *testing.T) {
	done := realtime.Event{Kind: realtime.Done}
	whole := func(s string) realtime.Event { return realtime.Event{Kind: realtime.Heard, Text: s} }
	for name, c := range map[string]struct {
		evs    []realtime.Event
		ends   eventKind
		tenths int
	}{
		"words before the answer": {[]realtime.Event{whole("What time is it?"), saying("", 12), done}, evRunEnd, 12},
		"words after the answer":  {[]realtime.Event{saying("", 12), done}, evRunEnd, 12},
		"a stop":                  {[]realtime.Event{whole("Stop."), saying("", 12)}, evStopped, 0},
	} {
		g, s := openTurn(t)
		_ = g.r.End()
		if kinds, _, tenths := answered(t, g, s, saying("", 5), done); tenths != 5 || kinds[len(kinds)-1] != evRunEnd {
			t.Fatalf("the first answer: told %v, %d tenths of a second spoken", kinds, tenths)
		}
		s.events <- whole("Stop.")
		g.waitPosted(t, evHeard)
		_ = g.r.End()
		if kinds, _, tenths := answered(t, g, s, c.evs...); kinds[len(kinds)-1] != c.ends || tenths != c.tenths {
			t.Errorf("%s: told %v, %d tenths of a second spoken, want %d", name, kinds, tenths, c.tenths)
		}
	}
}

// Told of a stop, the conversation is over at once, with nothing left to listen for, whether it had begun to
// speak or not.
func TestAStopToRealtimeVoiceEndsTheTurn(t *testing.T) {
	for _, speaking := range []bool{false, true} {
		c := thinkingTurn(t)
		c.be = c.realtime
		c.followUp = true
		if speaking {
			c.handle(event{kind: evStreamAudio, audio: make([]byte, 3200), rate: 16000})
			if c.phase != phaseReplying || !c.sound.Busy() {
				t.Fatalf("not replying: %v, speaker taken %v", c.phase, c.sound.Busy())
			}
		}
		c.handle(event{kind: evReplyProgress, text: "What should I turn off?"})
		c.handle(event{kind: evHeard, text: "Aus."})
		c.handle(event{kind: evStopped})
		if c.shown.Reply != "" {
			t.Errorf("speaking %v: %q is left on the screen", speaking, c.shown.Reply)
		}
		if c.phase != phaseIdle || c.pending != nil {
			t.Errorf("speaking %v: %v, pending %+v", speaking, c.phase, c.pending)
		}
		if c.sound.Busy() {
			t.Errorf("speaking %v: the speaker is still taken", speaking)
		}
		c.handle(event{kind: evStopped}) // one that comes late has nothing to end
	}
}
