package voice

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
)

var (
	errQuota = &realtime.Refused{Err: errors.New("websocket: close 1011: You exceeded your current quota")}
	errKey   = errors.New("websocket: close 1007: API key not valid")
	errLost  = errors.New("websocket: close 1006: unexpected EOF")
)

// chosenRig is a rig with a model chosen by name, whose session is what first says: another session, or an
// error. The provider's own model has one of the rig's.
type chosenRig struct {
	*rtRig
	log    *syncBuffer
	mmu    sync.Mutex
	models []string
}

// syncBuffer is a log written and read on different goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}
func (b *syncBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

func newChosenRig(t *testing.T, first func() (rtSession, error)) *chosenRig {
	t.Helper()
	g := &chosenRig{rtRig: newRTRig(t), log: &syncBuffer{}}
	_ = config.Set().Realtime().Set("openai", "", "the-new-one", "", 0)
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(g.log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	own := g.r.dial
	g.r.dial = func(ctx context.Context, c realtime.Config) (rtSession, error) {
		g.mmu.Lock()
		g.models = append(g.models, c.Model)
		g.mmu.Unlock()
		if c.Model != "" {
			return first()
		}
		return own(ctx, c)
	}
	return g
}

func (g *chosenRig) tried(t *testing.T, want ...string) {
	t.Helper()
	g.mmu.Lock()
	defer g.mmu.Unlock()
	if !slices.Equal(g.models, want) {
		t.Errorf("tried %q, want %q", g.models, want)
	}
}

func (g *chosenRig) open(t *testing.T) {
	t.Helper()
	waitUntilT(t, func() bool { g.r.mu.Lock(); defer g.r.mu.Unlock(); return g.r.turn != nil })
}

func (g *chosenRig) errors() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, e := range g.posted {
		if e.kind == evError {
			n++
		}
	}
	return n
}

func (s *fakeSession) has(audio, ended int) func() bool {
	return func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.audio == audio && s.ended == ended }
}

// A chosen model refused as the session opens gives way to the provider's own: what was said meanwhile goes to
// that one, and the log has the name of the model refused and of the one that answered.
func TestARefusedModelGivesWayToTheProvidersOwn(t *testing.T) {
	trying, on := make(chan struct{}), make(chan struct{})
	g := newChosenRig(t, func() (rtSession, error) { close(trying); <-on; return nil, errQuota })
	_ = g.r.Start("")
	<-trying
	_ = g.r.Audio(frame(800))
	close(on)
	s := g.waitDial(t)
	waitUntilT(t, s.has(800, 0))
	g.open(t)
	_ = g.r.Audio(frame(160))
	_ = g.r.End()
	waitUntilT(t, s.has(960, 1))
	if l := g.log.String(); !strings.Contains(l, "refused=the-new-one trying=gpt-realtime") || strings.Contains(l, "answered=") {
		t.Errorf("before the answer, the log says\n%s", l)
	}
	s.events <- realtime.Event{Kind: realtime.Said, Text: "It is noon."}
	s.events <- realtime.Event{Kind: realtime.Done}
	g.waitPosted(t, evRunEnd)
	if l := g.log.String(); strings.Count(l, "answered=gpt-realtime refused=the-new-one") != 1 {
		t.Errorf("after the answer, the log says\n%s", l)
	}
	if g.errors() != 0 {
		t.Error("the turn failed")
	}
	g.tried(t, "the-new-one", "")
}

// A quota can be found used up once the session is open and being spoken to: everything said reaches the other
// session, once, and its end does too.
func TestAModelRefusedOnceTheSessionIsOpen(t *testing.T) {
	for _, late := range []bool{false, true} { // before the end of speech, or after it
		old := newFakeSession()
		g := newChosenRig(t, func() (rtSession, error) { return old, nil })
		_ = g.r.Start("")
		g.open(t)
		_ = g.r.Audio(frame(800))
		if late {
			_ = g.r.End()
		}
		waitUntilT(t, func() bool { old.mu.Lock(); defer old.mu.Unlock(); return old.audio == 800 })
		old.events <- realtime.Event{Kind: realtime.Failed, Err: errQuota}
		s := g.waitDial(t)
		g.open(t)
		if !late {
			_ = g.r.Audio(frame(160))
			_ = g.r.End()
			waitUntilT(t, s.has(960, 1))
		} else {
			waitUntilT(t, s.has(800, 1))
		}
		old.mu.Lock()
		if !old.closed {
			t.Error("the refused session was left open")
		}
		old.mu.Unlock()
		if g.errors() != 0 {
			t.Error("the turn failed")
		}
		g.tried(t, "the-new-one", "")
	}
}

// What was said can be written down before the model is refused: that is no answer yet, so it still goes to the
// other session, and is posted once though both hear it. A follow-up's is posted as always.
func TestAModelRefusedAfterTheQuestionIsHeard(t *testing.T) {
	old := newFakeSession()
	g := newChosenRig(t, func() (rtSession, error) { return old, nil })
	_ = g.r.Start("")
	g.open(t)
	_ = g.r.Audio(frame(800))
	_ = g.r.End()
	old.events <- realtime.Event{Kind: realtime.Heard, Text: "what time is it"}
	g.waitPosted(t, evHeard)
	old.events <- realtime.Event{Kind: realtime.Failed, Err: errQuota}
	s := g.waitDial(t)
	waitUntilT(t, s.has(800, 1))
	s.events <- realtime.Event{Kind: realtime.Heard, Text: "What time is it?"}
	s.events <- realtime.Event{Kind: realtime.Said, Text: "It is noon."}
	s.events <- realtime.Event{Kind: realtime.Done}
	g.waitPosted(t, evRunEnd)
	heard := func() (texts []string) {
		g.mu.Lock()
		defer g.mu.Unlock()
		for _, e := range g.posted {
			if e.kind == evHeard {
				texts = append(texts, e.text)
			}
		}
		return texts
	}
	if got := heard(); !slices.Equal(got, []string{"what time is it"}) {
		t.Errorf("posted as heard: %q", got)
	}
	s.events <- realtime.Event{Kind: realtime.Heard, Text: "and in New York"}
	waitUntilT(t, func() bool { return len(heard()) == 2 })
	if g.errors() != 0 {
		t.Error("the turn failed")
	}
	g.tried(t, "the-new-one", "")
}

// A turn stopped leaves nothing of what was said in memory, whether its session was open or not.
func TestAStoppedTurnKeepsNothingSaid(t *testing.T) {
	for _, opened := range []bool{true, false} {
		trying, on := make(chan struct{}), make(chan struct{})
		g := newChosenRig(t, func() (rtSession, error) { close(trying); <-on; return newFakeSession(), nil })
		_ = g.r.Start("")
		<-trying
		if opened {
			close(on)
			g.open(t)
		}
		_ = g.r.Audio(frame(800))
		_ = g.r.End()
		kept := func() (int, bool) { g.r.mu.Lock(); defer g.r.mu.Unlock(); return len(g.r.preroll), g.r.ended }
		if n, ended := kept(); n != 800 || !ended {
			t.Fatalf("open %v: kept %d samples, ended %v, before the stop", opened, n, ended)
		}
		_ = g.r.Stop()
		if n, ended := kept(); n != 0 || ended {
			t.Errorf("open %v: kept %d samples, ended %v, after the stop", opened, n, ended)
		}
		if !opened {
			close(on)
		}
	}
}

// A bad key and a lost connection fail as they always did, with a model chosen too: nothing else is tried.
func TestOtherFailuresTryNoOtherModel(t *testing.T) {
	for _, err := range []error{errKey, errLost} {
		g := newChosenRig(t, func() (rtSession, error) { return nil, err })
		_ = g.r.Start("")
		g.waitPosted(t, evError)
		g.tried(t, "the-new-one")

		s := newFakeSession()
		g = newChosenRig(t, func() (rtSession, error) { return s, nil })
		_ = g.r.Start("")
		g.open(t)
		_ = g.r.Audio(frame(800))
		s.events <- realtime.Event{Kind: realtime.Failed, Err: err}
		g.waitPosted(t, evError)
		g.tried(t, "the-new-one")
		if strings.Contains(g.log.String(), "refused=") {
			t.Errorf("%v: the log says a model was refused", err)
		}
	}
}

// A model that has begun to answer is not replaced: the other would answer again from the start.
func TestAModelThatAnswersIsNotReplaced(t *testing.T) {
	s := newFakeSession()
	g := newChosenRig(t, func() (rtSession, error) { return s, nil })
	_ = g.r.Start("")
	g.open(t)
	_ = g.r.Audio(frame(800))
	_ = g.r.End()
	s.events <- realtime.Event{Kind: realtime.Saying, Text: "It is"}
	waitUntilT(t, func() bool {
		g.r.mu.Lock()
		defer g.r.mu.Unlock()
		return !g.r.turn.chosen && g.r.preroll == nil && !g.r.ended
	})
	s.events <- realtime.Event{Kind: realtime.Failed, Err: errQuota}
	g.waitPosted(t, evError)
	g.tried(t, "the-new-one")
}

// Where more was said than is kept, no other model is asked: it would answer half of it.
func TestMoreSaidThanIsKeptIsNotAskedAgain(t *testing.T) {
	s := newFakeSession()
	g := newChosenRig(t, func() (rtSession, error) { return s, nil })
	_ = g.r.Start("")
	g.open(t)
	_ = g.r.Audio(frame(realtimePreroll))
	_ = g.r.Audio(frame(320))
	s.events <- realtime.Event{Kind: realtime.Failed, Err: errQuota}
	g.waitPosted(t, evError)
	g.tried(t, "the-new-one")
}

// The provider's own model is tried once, whether it is refused with none chosen, chosen by its name, or
// standing in for another.
func TestTheProvidersOwnModelIsTriedOnce(t *testing.T) {
	for _, c := range []struct {
		chosen string
		want   []string
	}{
		{"", []string{""}},
		{"gpt-realtime", []string{"gpt-realtime"}},
		{"models/gpt-realtime", []string{"models/gpt-realtime"}},
		{"the-new-one", []string{"the-new-one", ""}},
	} {
		g := newChosenRig(t, func() (rtSession, error) { return nil, errQuota })
		_ = config.Set().Realtime().Set("openai", "", c.chosen, "", 0)
		dial := g.r.dial
		g.r.dial = func(ctx context.Context, rc realtime.Config) (rtSession, error) {
			s, err := dial(ctx, rc)
			if s != nil {
				_ = s.Close()
			}
			return nil, errors.Join(err, errQuota)
		}
		_ = g.r.Start("")
		g.waitPosted(t, evError)
		g.tried(t, c.want...)
		if g.errors() != 1 {
			t.Errorf("%q: %d failures", c.chosen, g.errors())
		}
	}
}

// A turn stopped while the chosen model is being refused opens nothing more, and is not said to have failed.
func TestATurnStoppedWhileItsModelIsRefused(t *testing.T) {
	trying, on := make(chan struct{}), make(chan struct{})
	g := newChosenRig(t, func() (rtSession, error) { close(trying); <-on; return nil, errQuota })
	_ = g.r.Start("")
	<-trying
	_ = g.r.Stop()
	close(on)
	time.Sleep(50 * time.Millisecond)
	g.tried(t, "the-new-one")
	if g.errors() != 0 {
		t.Error("a stopped turn failed")
	}
}

// closingSession is a session the provider is closing: writes fail before the reason is read.
type closingSession struct{ *fakeSession }

func (s closingSession) Audio([]int16) error { return errors.New("websocket: close sent") }
func (s closingSession) EndOfSpeech() error  { return errors.New("websocket: close sent") }

// A write that fails as the provider closes a session does not end the turn when the model was refused, and
// does when it was not.
func TestAWriteThatFailsAsTheModelIsRefused(t *testing.T) {
	was := refusedWithin
	refusedWithin = 100 * time.Millisecond
	t.Cleanup(func() { refusedWithin = was })
	for _, c := range []struct {
		err  error
		send func(r *rtBackend) error
		want [2]int
	}{
		{errQuota, func(r *rtBackend) error { return r.Audio(frame(800)) }, [2]int{800, 0}},
		{errQuota, func(r *rtBackend) error { return r.End() }, [2]int{0, 1}},
		{nil, func(r *rtBackend) error { return r.Audio(frame(800)) }, [2]int{}},
	} {
		old := closingSession{newFakeSession()}
		g := newChosenRig(t, func() (rtSession, error) { return old, nil })
		_ = g.r.Start("")
		g.open(t)
		sent := make(chan error, 1)
		go func() { sent <- c.send(g.r) }()
		if c.err == nil {
			if err := <-sent; err == nil {
				t.Error("a write that failed was not said to")
			}
			continue
		}
		time.Sleep(20 * time.Millisecond)
		old.events <- realtime.Event{Kind: realtime.Failed, Err: c.err}
		if err := <-sent; err != nil {
			t.Errorf("the turn would end: %v", err)
		}
		waitUntilT(t, g.waitDial(t).has(c.want[0], c.want[1]))
	}
}

// An answer's event that comes as the next turn starts leaves what that turn has kept so far alone.
func TestALateAnswerLeavesTheNextTurnsSpeechAlone(t *testing.T) {
	old := &rtTurn{chosen: true}
	r := &rtBackend{turn: &rtTurn{chosen: true}, preroll: []int16{1, 2}, ended: true}
	r.answering(old)
	if len(r.preroll) != 2 || !r.ended {
		t.Errorf("kept %d, ended %v", r.preroll, r.ended)
	}
	r.answering(r.turn)
	if r.preroll != nil || r.ended || r.turn.chosen {
		t.Errorf("the turn's own answer: kept %d, ended %v", r.preroll, r.ended)
	}
}
