package serve

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// stubTalk is a speaker that holds 200 ms at 16 kHz and plays none of it by itself.
type stubTalk struct {
	mu     sync.Mutex
	held   int
	total  int
	states []string
	room   chan struct{}
	done   chan string
}

func newStubTalk() *stubTalk {
	return &stubTalk{room: make(chan struct{}, 1), done: make(chan string, 4)}
}

func (k *stubTalk) Play(ctx context.Context, s []int16, _ int, _ bool) error {
	for {
		k.mu.Lock()
		if k.held < 3200 {
			k.held += len(s)
			k.total += len(s)
			k.mu.Unlock()
			return nil
		}
		k.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-k.room:
		}
	}
}
func (k *stubTalk) Flush() (time.Duration, time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	n := k.held
	k.held = 0
	return 40 * time.Millisecond, time.Duration(n) * time.Second / 16000
}
func (k *stubTalk) Status() (time.Duration, time.Duration) {
	return 10 * time.Millisecond, 20 * time.Millisecond
}
func (k *stubTalk) State(s string) { k.mu.Lock(); k.states = append(k.states, s); k.mu.Unlock() }
func (k *stubTalk) Done(r string)  { k.done <- r }
func (k *stubTalk) got() int       { k.mu.Lock(); defer k.mu.Unlock(); return k.total }

type talkRig struct {
	*rig
	c    *addonapi.Client
	sink *stubTalk
}

func newTalkRig(t *testing.T) *talkRig {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := &talkRig{rig: newRig(t, micGrant("talker", addonapi.CapTalk)), sink: newStubTalk()}
	t.Cleanup(func() { r.s.Close("talker") })
	r.c = r.dial()
	return r
}

func (r *talkRig) open() (*TalkTurn, addonapi.TalkStart) {
	r.t.Helper()
	if err := r.c.TalkReady(ctx(r.t), true, ""); err != nil {
		r.t.Fatal(err)
	}
	turn, err := r.s.OpenTalk("talker", addonapi.TalkStart{Language: "en-US", Seconds: 300}, r.sink)
	if err != nil {
		r.t.Fatal(err)
	}
	for {
		select {
		case e := <-r.c.Events():
			if st, ok := addonapi.TalkStartOf(e); ok {
				return turn, st
			}
		case <-time.After(3 * time.Second):
			r.t.Fatal("no talk.start")
		}
	}
}

func (r *talkRig) join(st addonapi.TalkStart) *addonapi.Talk {
	r.t.Helper()
	tk, err := r.c.DialTalk(ctx(r.t), st, filepath.Dir(r.path))
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { tk.Close() })
	return tk
}

func (r *talkRig) ended(want string) {
	r.t.Helper()
	for {
		select {
		case e := <-r.c.Events():
			if en, ok := addonapi.TalkEndedOf(e); ok {
				if en.Reason != want {
					r.t.Errorf("ended %q, want %q", en.Reason, want)
				}
				return
			}
		case <-time.After(5 * time.Second):
			r.t.Fatalf("no talk.ended, want %q", want)
		}
	}
}

func (r *talkRig) finished(want string) {
	r.t.Helper()
	select {
	case got := <-r.sink.done:
		if got != want {
			r.t.Errorf("done %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		r.t.Fatalf("the sink was not told, want %q", want)
	}
}

func soon(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

func TestTalkHearsAndSpeaks(t *testing.T) {
	r := newTalkRig(t)
	if _, err := r.s.OpenTalk("talker", addonapi.TalkStart{}, r.sink); !errors.Is(err, ErrTalkNotReady) {
		t.Fatalf("opened before it was ready: %v", err)
	}
	turn, st := r.open()
	if _, err := r.s.OpenTalk("talker", addonapi.TalkStart{}, r.sink); !errors.Is(err, ErrTalkBusy) {
		t.Errorf("a second turn: %v", err)
	}
	turn.Hear(makeFrame(1), 0) // before it has joined
	tk := r.join(st)
	turn.Hear(makeFrame(2), addonapi.TalkFlagNearKnown|addonapi.TalkFlagNearSpeech)
	for i := range 2 {
		f, err := tk.Hear(nil)
		if err != nil || f.Seq != uint64(i+1) || f.Samples[0] != int16(i+1) {
			t.Fatalf("frame %d: %+v, %v", i, f, err)
		}
		if near, _ := f.NearSpeech(); near != (i == 1) {
			t.Errorf("frame %d: near %v", i, near)
		}
	}
	soon(t, "the socket is still there", func() bool {
		_, err := os.Stat(filepath.Join(filepath.Dir(r.path), st.Socket))
		return os.IsNotExist(err)
	})
	if got, err := tk.State(ctx(t), addonapi.TalkSpeaking); err != nil || got.BufferedMS != 20 || got.PlayedMS != 10 {
		t.Errorf("state: %+v, %v", got, err)
	}
	if _, err := tk.State(ctx(t), "singing"); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Errorf("an unknown state: %v", err)
	}
	if err := tk.Say(make([]int16, 1600), 16000, true); err != nil {
		t.Fatal(err)
	}
	if err := tk.End(ctx(t), "bye"); err != nil {
		t.Fatal(err)
	}
	r.finished(addonapi.TalkEndDone)
	if r.sink.got() != 1600 {
		t.Errorf("%d samples played, want all 1600 said before the end", r.sink.got())
	}
	turn.Hear(makeFrame(3), 0)
	turn.End(addonapi.TalkEndDone)
	turn.End(addonapi.TalkEndStopped)
	r.ended(addonapi.TalkEndDone)
	if f, err := tk.Hear(nil); !errors.Is(err, io.EOF) {
		t.Errorf("heard after talk.end: %+v, %v", f.Seq, err)
	}
	if _, next := r.open(); next.Turn != st.Turn+1 || next.Socket == st.Socket {
		t.Errorf("the next turn is %+v", next)
	}
}

// A flush gets through while the speaker has all it can hold and the add-on waits to send more.
func TestTalkFlushWhileFull(t *testing.T) {
	r := newTalkRig(t)
	_, st := r.open()
	tk := r.join(st)
	said := make(chan error, 1)
	go func() { said <- tk.Say(make([]int16, 40*addonapi.TalkMaxSamples), 16000, true) }()
	soon(t, "nothing was played", func() bool { return r.sink.got() > 0 })
	out, err := tk.Flush(ctx(t))
	if err != nil || out.Epoch != 1 || out.PlayedMS != 40 || out.DroppedMS != 300 {
		t.Fatalf("flushed %+v, %v", out, err)
	}
	select {
	case err := <-said:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the add-on still waits to send")
	}
	before := r.sink.got()
	if err := tk.Say(make([]int16, 100), 24000, true); err != nil { // another rate, in a new epoch
		t.Fatal(err)
	}
	soon(t, "nothing played after the flush", func() bool { return r.sink.got() == before+100 })
}

func TestTalkFailures(t *testing.T) {
	join, last := talkJoin, talkLast
	talkJoin, talkLast = 300*time.Millisecond, 50*time.Millisecond
	defer func() { talkJoin, talkLast = join, last }()
	for name, do := range map[string]func(*talkRig, addonapi.TalkStart){
		"never joins": func(*talkRig, addonapi.TalkStart) {},
		"hangs up":    func(r *talkRig, st addonapi.TalkStart) { r.join(st).Close() },
		"says so":     func(r *talkRig, st addonapi.TalkStart) { _ = r.join(st).Fail(ctx(t), "no key") },
		"changes the rate": func(r *talkRig, st addonapi.TalkStart) {
			tk := r.join(st)
			_ = tk.Say([]int16{1}, 16000, false)
			_ = tk.Say([]int16{1}, 24000, false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTalkRig(t)
			_, st := r.open()
			do(r, st)
			r.finished(addonapi.TalkEndError)
			r.ended(addonapi.TalkEndError)
			if ok, _ := r.s.TalkReady("talker"); !ok {
				t.Error("no turn after it")
			}
		})
	}
}

func TestTalkEndsWithTheAddonAndTheMute(t *testing.T) {
	r := newTalkRig(t)
	turn, st := r.open()
	tk := r.join(st)
	r.s.MicMuted(true)
	turn.Hear(makeFrame(1), 0)
	turn.End(addonapi.TalkEndMuted)
	r.ended(addonapi.TalkEndMuted)
	if _, err := tk.Hear(nil); !errors.Is(err, io.EOF) {
		t.Errorf("heard while muted: %v", err)
	}
	if _, err := r.s.OpenTalk("talker", addonapi.TalkStart{}, r.sink); !errors.Is(err, ErrTalkNotReady) {
		t.Errorf("opened while muted: %v", err)
	}
	r.s.MicMuted(false)
	r.open()
	r.c.Close()
	r.finished(addonapi.TalkEndError)
	if ok, _ := r.s.TalkReady("talker"); ok {
		t.Error("still ready with no connection")
	}
}

func TestTalkNeedsItsCapability(t *testing.T) {
	r := newRig(t, micGrant("plain", addonapi.CapTimers))
	t.Cleanup(func() { r.s.Close("plain") })
	if err := r.dial().TalkReady(ctx(t), true, ""); addonapi.CodeOf(err) != addonapi.CodeDenied {
		t.Errorf("ready without talk: %v", err)
	}
	if _, err := r.s.OpenTalk("plain", addonapi.TalkStart{}, newStubTalk()); !errors.Is(err, ErrTalkNotReady) {
		t.Errorf("a turn without talk: %v", err)
	}
}

// A turn whose add-on goes while its socket is being made never was: nobody is told of it.
func TestTalkTheAddonGoesWhileATurnOpens(t *testing.T) {
	r := newTalkRig(t)
	if err := r.c.TalkReady(ctx(t), true, ""); err != nil {
		t.Fatal(err)
	}
	var sock string
	r.s.Chown = func(p string, _ int) error {
		sock = p
		r.c.Close()
		soon(t, "it is still ready", func() bool { ok, _ := r.s.TalkReady("talker"); return !ok })
		return nil
	}
	if _, err := r.s.OpenTalk("talker", addonapi.TalkStart{}, r.sink); !errors.Is(err, ErrTalkNotReady) {
		t.Fatalf("opened: %v", err)
	}
	if len(r.sink.done) != 0 {
		t.Error("the sink was told of a turn that never opened")
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Errorf("the socket is still there: %v", err)
	}
}

// What waits to be sent when the microphones are muted, or a call starts, is never sent.
func TestTalkMuteAndDrainDropWhatWaits(t *testing.T) {
	r := newTalkRig(t)
	turn, st := r.open()
	turn.Hear(makeFrame(1), 0)
	r.s.MicMuted(true)
	r.s.MicMuted(false)
	turn.Hear(makeFrame(2), 0)
	r.s.MicDrain()
	turn.Hear(makeFrame(3), 0)
	if f, err := r.join(st).Hear(nil); err != nil || f.Samples[0] != 3 {
		t.Errorf("heard frame %d, %v", f.Samples[0], err)
	}
}

// An add-on that connects, speaks and ends at once is heard, though the device sees the connection last.
func TestTalkEndOvertakesTheConnection(t *testing.T) {
	r := newTalkRig(t)
	_, st := r.open()
	asked := make(chan struct{})
	r.mu.Lock()
	peer := r.peer
	r.peer = func(c net.Conn) (uint32, error) { <-asked; return peer(c) }
	r.mu.Unlock()
	tk := r.join(st)
	if err := tk.Say(make([]int16, 800), 16000, true); err != nil {
		t.Fatal(err)
	}
	if err := tk.End(ctx(t), ""); err != nil {
		t.Fatal(err)
	}
	close(asked)
	r.finished(addonapi.TalkEndDone)
	if r.sink.got() != 800 {
		t.Errorf("%d samples played, want 800", r.sink.got())
	}
	if _, err := tk.State(ctx(t), addonapi.TalkThinking); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Errorf("a state after the end: %v", err)
	}
}
