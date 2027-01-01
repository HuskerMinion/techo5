package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Live voice ("talk1", pkg/addonapi/talk.go): the device opens a turn with OpenTalk, hands it the room with
// TalkTurn.Hear, and gets the add-on's voice in its TalkSink. No request of an add-on's opens one.

// TalkSink is the device's side of one turn: the speaker and the ring. Play and Flush are never called at
// once. None is called with a lock of the server's held.
type TalkSink interface {
	// Play takes a piece of the voice, waiting while the speaker has enough. ctx ends when it is not wanted
	// any more, and what Play has not taken by then is dropped.
	Play(ctx context.Context, samples []int16, rate int, last bool) error
	// Flush drops what was taken and not heard, and says how much of the answer was, and how much was not.
	Flush() (played, dropped time.Duration)
	// Status is how much of the answer was heard, and how much is still to come.
	Status() (played, buffered time.Duration)
	// State is what the add-on says it does: one of addonapi.TalkListening, TalkThinking and TalkSpeaking.
	State(state string)
	// Done is the add-on's side being over, once: TalkEndDone, when the device plays what it took and then
	// calls TalkTurn.End, or TalkEndError, when it drops it. Not called for a turn the device ended, but one
	// ended at the same moment may still get it: the device ignores it then.
	Done(reason string)
}

var (
	// talkJoin is how long an add-on has to connect to a turn; talkDrain how long the voice may pause on its
	// way once the turn was ended; talkLast how long talk.end may come after the voice's end.
	talkJoin  = 5 * time.Second
	talkDrain = 5 * time.Second
	talkLast  = 2 * time.Second
	// talkLate is how long a connection made just before talk.end may take to be seen.
	talkLate = 500 * time.Millisecond
)

// talkEarly is how many frames wait for an add-on to connect: what was said right after the wake word, and
// talkJoin of the room after it.
const talkEarly = 300

// maxTalkReason is the most characters of an add-on's reason that are kept, for the log and the setup page.
const maxTalkReason = 80

var (
	// ErrTalkNotReady is a turn asked of an add-on that is not there, or has not said it can take one.
	ErrTalkNotReady = errors.New("serve: the add-on can't take a turn now")
	// ErrTalkBusy is a turn asked of an add-on that has one.
	ErrTalkBusy = errors.New("serve: the add-on is in a turn")
)

// talkState is an add-on's live voice, guarded by the server's mu.
type talkState struct {
	ready  bool
	reason string
	last   uint32 // the last turn's number
	turn   *TalkTurn
}

// TalkTurn is one turn of an add-on's.
type TalkTurn struct {
	s    *Server
	a    *addon
	n    uint32
	path string
	sink TalkSink
	ring *micRing
	last time.Duration // talkLast as it was when the turn opened
	ln   net.Listener
	gone chan struct{} // closed when the turn is over

	// playing is held over the sink's Play and Flush.
	playing sync.Mutex
	// flushing is held over a whole flush, and taken first: of two at once, the later one's voice is not
	// dropped by the earlier.
	flushing sync.Mutex

	// mu is taken before the server's mu, never after it.
	mu     sync.Mutex
	conn   net.Conn
	seq    uint64
	epoch  uint32
	rate   int // this epoch's, once known
	wanted context.Context
	unwant context.CancelFunc // ends wanted, with the epoch
	ending chan struct{}      // closed by talk.end
	asked  bool               // ending is closed
	done   bool               // the sink was told, or need not be
	over   bool
}

// TalkReady is whether the add-on can take a turn now, and if not its reason.
func (s *Server) TalkReady(id string) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.addons[id]
	if a == nil || !a.grant.Has(addonapi.CapTalk) {
		return false, ""
	}
	return a.talk.ready && a.talk.turn == nil, a.talk.reason
}

// OpenTalk opens a turn with an add-on. Only the device calls it, for a person who said the wake word or
// pressed a button. st's Turn and Socket are filled in here.
func (s *Server) OpenTalk(id string, st addonapi.TalkStart, sink TalkSink) (*TalkTurn, error) {
	s.mu.Lock()
	a := s.addons[id]
	if err := s.talkFreeLocked(id, a); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	a.talk.last++
	if a.talk.last == 0 {
		a.talk.last = 1
	}
	st.Turn = a.talk.last
	st.Socket = fmt.Sprintf("talk-%d.sock", st.Turn)
	t := &TalkTurn{s: s, a: a, n: st.Turn, path: filepath.Join(a.dir, st.Socket), sink: sink, ring: newMicRingOf(talkEarly), last: talkLast, ending: make(chan struct{}), gone: make(chan struct{})}
	s.mu.Unlock()

	// The turn is the add-on's only once its socket is there: nothing can end one that never started.
	ln, err := s.openTalkSocket(t.path, a.grant.UID)
	if err != nil {
		return nil, err
	}
	t.ln = ln
	t.listenUntil(talkJoin)
	t.mu.Lock() // until talk.start is sent, so that talk.ended comes after it
	defer t.mu.Unlock()
	s.mu.Lock()
	if err := s.talkFreeLocked(id, a); err != nil { // it went, or the microphones were muted, meanwhile
		s.mu.Unlock()
		_ = ln.Close()
		return nil, err
	}
	t.wanted, t.unwant = context.WithCancel(a.ctx)
	a.talk.turn = t
	s.mu.Unlock()
	go t.accept()
	s.Emit(id, addonapi.EventTalkStart, st)
	return t, nil
}

// talkFreeLocked is why a can't take a turn now, or nil. The caller holds s.mu.
func (s *Server) talkFreeLocked(id string, a *addon) error {
	switch {
	case a == nil || s.addons[id] != a || a.dir == "" || a.ctx.Err() != nil || !a.grant.Has(addonapi.CapTalk) || !a.talk.ready || s.micMuted:
		return ErrTalkNotReady
	case a.talk.turn != nil:
		return ErrTalkBusy
	}
	return nil
}

func (s *Server) openTalkSocket(path string, uid uint32) (net.Listener, error) {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0o600); err == nil {
		err = s.Chown(path, int(uid))
	}
	if err != nil {
		ln.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return ln, nil
}

// listenUntil is how much longer the add-on may take to connect.
func (t *TalkTurn) listenUntil(d time.Duration) {
	if u, ok := t.ln.(*net.UnixListener); ok {
		_ = u.SetDeadline(time.Now().Add(d))
	}
}

// accept takes the turn's one connection. One that comes with talk.end is still read to its end.
func (t *TalkTurn) accept() {
	defer t.ln.Close() // which removes the socket
	for {
		nc, err := t.ln.Accept()
		if err != nil {
			select {
			case <-t.ending: // it never joined, and has nothing to say
				t.tell(addonapi.TalkEndDone)
			default:
				t.fail("never connected")
			}
			return
		}
		uid, err := t.s.PeerUID(nc)
		if err != nil || uid == 0 || uid != t.a.grant.UID || (t.s.Allowed != nil && !t.s.Allowed(uid)) {
			t.s.warn(t.a.grant.ID, "talk refused", "addonapi: a live voice connection was refused", "uid", uid, "err", err)
			nc.Close()
			continue
		}
		if u, ok := nc.(*net.UnixConn); ok {
			_ = u.SetWriteBuffer(addonapi.MicPacketSize) // as serveMicConn
		}
		t.mu.Lock()
		if t.over || t.done {
			t.mu.Unlock()
			nc.Close()
			return
		}
		t.conn = nc
		t.mu.Unlock()
		go t.write(nc)
		go t.read(nc)
		return
	}
}

// Hear is 20 ms of the room (addonapi.MicFrameSamples) for the add-on, with addonapi's MicFlag and TalkFlag
// marks. It never waits: a frame an add-on is too slow for is dropped. One before it has connected is kept,
// as long as there is room.
func (t *TalkTurn) Hear(samples []int16, flags uint16) {
	if len(samples) != addonapi.MicFrameSamples {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.over || t.asked {
		return
	}
	// Held over the push, so that a mute comes before it, or drains it.
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	if t.s.micMuted {
		return
	}
	t.seq++
	t.ring.push(t.seq, flags, samples)
}

func (t *TalkTurn) write(nc net.Conn) {
	var pkt [addonapi.MicPacketSize]byte
	for {
		gen, ok, closed := t.ring.pop(&pkt)
		if closed {
			return
		}
		if !ok {
			<-t.ring.ready
			continue
		}
		_ = nc.SetWriteDeadline(time.Now().Add(micWriteWithin))
		if !t.ring.current(gen) {
			continue
		}
		if _, err := nc.Write(pkt[:]); err != nil {
			select {
			case <-t.ending:
			case <-t.gone:
			case <-time.After(t.last): // an add-on that ends closes its side too
				t.fail("stopped listening")
			}
			return
		}
	}
}

func (t *TalkTurn) read(nc net.Conn) {
	for {
		t.mu.Lock()
		if t.asked {
			_ = nc.SetReadDeadline(time.Now().Add(talkDrain))
		}
		t.mu.Unlock()
		v, err := addonapi.ReadTalkVoice(nc)
		if errors.Is(err, io.EOF) {
			select {
			case <-t.ending:
				t.tell(addonapi.TalkEndDone)
			case <-t.gone:
			case <-time.After(t.last):
				t.fail("hung up")
			}
			return
		}
		if err != nil {
			t.fail(err.Error())
			return
		}
		t.mu.Lock()
		switch {
		case t.over || t.done:
			t.mu.Unlock()
			return
		case v.Epoch < t.epoch:
			t.mu.Unlock()
			continue
		case v.Epoch > t.epoch:
			t.mu.Unlock()
			t.fail("an epoch that was not given out")
			return
		case t.rate != 0 && t.rate != v.Rate:
			t.mu.Unlock()
			t.fail("another rate within an epoch")
			return
		}
		t.rate = v.Rate
		wanted := t.wanted
		t.mu.Unlock()

		t.playing.Lock()
		if wanted.Err() == nil {
			err = t.sink.Play(wanted, v.Samples, v.Rate, v.Last)
		}
		t.playing.Unlock()
		if err != nil && wanted.Err() == nil {
			t.fail(err.Error())
			return
		}
	}
}

// flush drops the voice not heard yet.
func (t *TalkTurn) flush() (addonapi.TalkFlushed, error) {
	t.flushing.Lock()
	defer t.flushing.Unlock()
	t.mu.Lock()
	if t.over || t.done || t.asked {
		t.mu.Unlock()
		return addonapi.TalkFlushed{}, errTurnOver(t.n)
	}
	t.epoch++
	t.rate = 0
	t.unwant() // a Play waiting comes back, and the reader reads on
	t.wanted, t.unwant = context.WithCancel(t.a.ctx)
	out := addonapi.TalkFlushed{Epoch: t.epoch}
	t.mu.Unlock()
	t.playing.Lock()
	defer t.playing.Unlock()
	played, dropped := t.sink.Flush()
	out.PlayedMS, out.DroppedMS = int(played.Milliseconds()), int(dropped.Milliseconds())
	return out, nil
}

// askEnd is talk.end: the room's sound stops now, and the voice on its way is read to its end.
func (t *TalkTurn) askEnd(failed bool, reason string) error {
	t.mu.Lock()
	if t.over || t.done {
		t.mu.Unlock()
		return errTurnOver(t.n)
	}
	if failed {
		t.mu.Unlock()
		t.fail("it said so: " + reason)
		return nil
	}
	if t.asked {
		t.mu.Unlock()
		return nil
	}
	t.asked = true
	close(t.ending)
	if t.conn != nil {
		_ = t.conn.SetReadDeadline(time.Now().Add(talkDrain))
	} else { // it may have connected and not been seen yet
		t.listenUntil(talkLate)
	}
	t.mu.Unlock()
	t.ring.close()
	return nil
}

// tell tells the sink that the add-on's side is over, once.
func (t *TalkTurn) tell(reason string) {
	t.mu.Lock()
	tell := !t.over && !t.done
	t.done = true
	t.mu.Unlock()
	if tell {
		t.sink.Done(reason)
	}
}

// fail ends the turn for something the add-on did.
func (t *TalkTurn) fail(why string) {
	t.mu.Lock()
	tell := !t.over && !t.done
	t.mu.Unlock()
	if !tell {
		return
	}
	t.s.warn(t.a.grant.ID, "talk failed", "addonapi: a live voice turn failed", "turn", t.n, "why", talkReason(why))
	t.tell(addonapi.TalkEndError)
	t.End(addonapi.TalkEndError)
}

// End ends the turn for the device, with one of addonapi's TalkEnd reasons: nothing of the room goes to the
// add-on after it, and nothing more is played. It is safe to call again.
func (t *TalkTurn) End(reason string) {
	if t.finish() {
		t.s.Emit(t.a.grant.ID, addonapi.EventTalkEnded, addonapi.TalkEnded{Turn: t.n, Reason: reason})
	}
}

func (t *TalkTurn) finish() bool {
	t.mu.Lock()
	if t.over {
		t.mu.Unlock()
		return false
	}
	t.over = true
	close(t.gone)
	conn := t.conn
	t.unwant()
	t.mu.Unlock()
	t.ring.close()
	_ = t.ln.Close()
	if conn != nil {
		_ = conn.Close()
	}
	t.s.mu.Lock()
	if t.a.talk.turn == t {
		t.a.talk.turn = nil
	}
	t.s.mu.Unlock()
	return true
}

func errTurnOver(n uint32) error { return bad("turn %d is over", n) }

// talkReason is an add-on's words, cut to something a log line and a page can hold.
func talkReason(s string) string {
	r := []rune(strings.TrimSpace(addonapi.StripHidden(s)))
	return string(r[:min(len(r), maxTalkReason)])
}

func (s *Server) talkOp(c *conn, req addonapi.Request) (any, error) {
	a := c.a
	if req.Op == addonapi.OpTalkReady {
		var r addonapi.TalkReady
		if err := args(req, &r); err != nil {
			return nil, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !a.conns[c] { // it closed meanwhile, and took its word with it
			return nil, addonapi.Errorf(addonapi.CodeUnavailable, "the connection has closed")
		}
		a.talk.ready, a.talk.reason = r.Ready, talkReason(r.Reason)
		return nil, nil
	}

	var st addonapi.TalkState
	var fl addonapi.TalkFlush
	var en addonapi.TalkEnd
	var v any = &st
	n := &st.Turn
	switch req.Op {
	case addonapi.OpTalkFlush:
		v, n = &fl, &fl.Turn
	case addonapi.OpTalkEnd:
		v, n = &en, &en.Turn
	}
	if err := args(req, v); err != nil {
		return nil, err
	}
	s.mu.Lock()
	t := a.talk.turn
	s.mu.Unlock()
	if t == nil || t.n != *n {
		return nil, errTurnOver(*n)
	}
	switch req.Op {
	case addonapi.OpTalkFlush:
		return t.flush()
	case addonapi.OpTalkEnd:
		return nil, t.askEnd(en.Failed, en.Reason)
	}
	switch st.State {
	case addonapi.TalkListening, addonapi.TalkThinking, addonapi.TalkSpeaking:
	default:
		return nil, bad("a turn's state is %s, %s or %s", addonapi.TalkListening, addonapi.TalkThinking, addonapi.TalkSpeaking)
	}
	t.mu.Lock()
	past := t.over || t.done || t.asked
	t.mu.Unlock()
	if past {
		return nil, errTurnOver(t.n)
	}
	t.sink.State(st.State)
	played, buffered := t.sink.Status()
	return addonapi.TalkStated{PlayedMS: int(played.Milliseconds()), BufferedMS: int(buffered.Milliseconds())}, nil
}

// talkDrop ends an add-on's turn when the add-on stops or is removed.
func (s *Server) talkDrop(a *addon) {
	s.mu.Lock()
	t := a.talk.turn
	s.mu.Unlock()
	if t != nil {
		t.fail("the add-on went away")
	}
}
