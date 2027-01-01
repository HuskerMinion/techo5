package addonapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// The stdio transport: the same client, the same frames, over a pair of pipes instead of a socket
// (the Panel's host bridges a wasm module's standard input and output this way).

// daemonOver is a daemon in miniature on one end of a pair of pipes: it answers hello and timer.list
// and closes when the add-on hangs up. It answers what the real serve.Server answers, frame for
// frame, so what the client rides is checked here and what answers it is checked in serve.
func daemonOver(t *testing.T, from io.Reader, to io.Writer) chan error {
	done := make(chan error, 1)
	go func() {
		answer := func(v any) error {
			b, err := Marshal(v)
			if err != nil {
				return err
			}
			return WriteFrame(to, b)
		}
		var req Request
		b, _, err := ReadFrame(from, MaxMessage)
		if err != nil {
			done <- err
			return
		}
		if err := Unmarshal(b, &req); err != nil {
			done <- err
			return
		}
		if req.Op != OpHello {
			done <- errf("the first request was %q, not hello", req.Op)
			return
		}
		welcome := Welcome{API: Version, Addon: "pipe", Capabilities: []string{CapTimers},
			Device: Device{Family: "panel", Language: "en"}}
		raw, err := Marshal(welcome)
		if err != nil {
			done <- err
			return
		}
		if err := answer(Response{ID: req.ID, OK: true, Result: raw}); err != nil {
			done <- err
			return
		}
		b, _, err = ReadFrame(from, MaxMessage)
		if err != nil {
			done <- nil // the add-on hung up without asking anything: fine
			return
		}
		if err := Unmarshal(b, &req); err != nil {
			done <- err
			return
		}
		if req.Op != OpTimerList {
			done <- errf("the second request was %q, not timer.list", req.Op)
			return
		}
		raw, err = Marshal(Timers{Timers: []Timer{{ID: "t1", Name: "tea", Left: 60, Total: 60, Running: true}}})
		if err != nil {
			done <- err
			return
		}
		done <- answer(Response{ID: req.ID, OK: true, Result: raw})
	}()
	return done
}

func errf(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}

// pipeRW is one end of a pair of pipes as one stream that closes both: what the client's Close ends,
// the way a module's exit ends its host's pipes.
type pipeRW struct {
	io.Reader
	io.Writer
}

func (p pipeRW) Close() error {
	if c, ok := p.Reader.(io.Closer); ok {
		_ = c.Close()
	}
	if c, ok := p.Writer.(io.Closer); ok {
		_ = c.Close()
	}
	return nil
}

func TestNewRW(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// The add-on reads from aR and writes to bW; the daemon reads from bR and writes to aW.
	aR, aW := io.Pipe()
	bR, bW := io.Pipe()
	daemon := daemonOver(t, bR, aW)

	c, err := NewRW(ctx, pipeRW{aR, bW})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if w := c.Welcome(); w.API != Version || w.Addon != "pipe" || w.Device.Family != "panel" {
		t.Errorf("welcome: %+v", w)
	}
	timers, err := c.Timers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(timers) != 1 || timers[0].ID != "t1" || !timers[0].Running {
		t.Errorf("timers: %+v", timers)
	}
	c.Close()
	if err := <-daemon; err != nil {
		t.Errorf("the daemon end: %v", err)
	}
	<-c.Done()
	if c.Err() == nil {
		t.Error("the connection ended and Err says nothing")
	}
}

// The frames are the socket's: a 4-byte length and that many bytes of JSON, read strictly.
func TestNewRWStrict(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	aR, aW := io.Pipe()
	bR, bW := io.Pipe()
	go func() { // answer hello with a frame the strict reader must refuse
		if _, _, err := ReadFrame(bR, MaxMessage); err != nil {
			return
		}
		_ = WriteFrame(aW, []byte(`{"id":1,"ok":true,"result":{"api":1,"addon":"p","capabilities":null,"device":{"family":"panel","language":"en"}},"bogus":1}`))
	}()
	c, err := NewRW(ctx, pipeRW{aR, bW})
	if err == nil {
		c.Close()
		t.Fatal("a welcome with a key the client does not know was read")
	}
}

// Dial with TECHO5_ADDON_STDIO=1 and no socket rides the process's own standard input and output.
func TestDialStdio(t *testing.T) {
	oldIn, oldOut, oldAPI, oldStdio := os.Stdin, os.Stdout, os.Getenv(EnvSocket), os.Getenv(EnvStdio)
	defer func() {
		os.Stdin, os.Stdout = oldIn, oldOut
		_ = os.Setenv(EnvSocket, oldAPI)
		_ = os.Setenv(EnvStdio, oldStdio)
	}()
	_ = os.Unsetenv(EnvSocket)
	t.Setenv(EnvStdio, "1")

	inR, inW, err := os.Pipe() // the daemon writes inW; the add-on reads os.Stdin
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe() // the add-on writes os.Stdout; the daemon reads outR
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin, os.Stdout = inR, outW

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	daemon := daemonOver(t, outR, inW)

	c, err := Dial(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if w := c.Welcome(); w.API != Version || w.Addon != "pipe" {
		t.Errorf("welcome: %+v", w)
	}
	c.Close()
	if err := <-daemon; err != nil {
		t.Errorf("the daemon end: %v", err)
	}
}

// With no socket named and no stdio asked for, Dial still says what is missing.
func TestDialNoTransport(t *testing.T) {
	oldAPI, oldStdio := os.Getenv(EnvSocket), os.Getenv(EnvStdio)
	defer func() {
		_ = os.Setenv(EnvSocket, oldAPI)
		_ = os.Setenv(EnvStdio, oldStdio)
	}()
	_ = os.Unsetenv(EnvSocket)
	_ = os.Unsetenv(EnvStdio)
	if _, err := Dial(context.Background(), ""); err == nil {
		t.Fatal("Dial with nothing to dial succeeded")
	}
}

// A write deadline on a stream is a real one: a module that stops reading does not get to hang the
// writer for ever, where a socket's write deadline would have dropped it. The write ends with the
// same error a socket gives.
func TestPipeConnWriteDeadline(t *testing.T) {
	read, write := io.Pipe() // the module's end: open, and never read
	conn := PipeConn(pipeRW{read, write})
	if err := conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	n, err := conn.Write(make([]byte, 4096))
	if err == nil {
		conn.Close()
		t.Fatalf("a write nobody read finished anyway: %d bytes", n)
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the deadline said %v, want os.ErrDeadlineExceeded", err)
	}
	if d := time.Since(start); d < 50*time.Millisecond || d > 5*time.Second {
		t.Errorf("the write ended after %v, not after its 100ms deadline", d)
	}
	// Closing the stream is what ends the write left in place.
	conn.Close()
}

// A write that is read within its deadline rides it untouched.
func TestPipeConnWriteWithin(t *testing.T) {
	read, write := io.Pipe()
	conn := PipeConn(pipeRW{read, write})
	go func() { _, _ = io.CopyN(io.Discard, read, 4096) }()
	if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := conn.Write(make([]byte, 4096)); err != nil || n != 4096 {
		t.Errorf("write within the deadline: %d bytes, %v", n, err)
	}
	conn.Close()
}

// A read deadline on a stream is a real one too: a module that stops mid-frame does not get to hold
// its session open for ever, where a socket's read deadline would have dropped it. The read ends
// with the same error a socket gives.
func TestPipeConnReadDeadline(t *testing.T) {
	read, write := io.Pipe() // the module's end: open, and never written to
	conn := PipeConn(pipeRW{read, write})
	if err := conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	n, err := conn.Read(make([]byte, 4096))
	if err == nil {
		conn.Close()
		t.Fatalf("a read nobody fed finished anyway: %d bytes", n)
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the deadline said %v, want os.ErrDeadlineExceeded", err)
	}
	if d := time.Since(start); d < 50*time.Millisecond || d > 5*time.Second {
		t.Errorf("the read ended after %v, not after its 100ms deadline", d)
	}
	// Closing the stream is what ends the read left waiting on it.
	conn.Close()
}

// A read that arrives within its deadline rides it untouched.
func TestPipeConnReadWithin(t *testing.T) {
	read, write := io.Pipe()
	conn := PipeConn(pipeRW{read, write})
	go func() { _, _ = io.Copy(write, strings.NewReader("hello")) }()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("hello"))
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "hello" {
		t.Errorf("read within the deadline: %q, %v", buf, err)
	}
	conn.Close()
}

// A read that times out waits on a buffer of its own, not the caller's: the deadline hands b back
// to the caller, and the late bytes that land after it — the abandoned read still waiting on a
// stream whose close wakes nothing already in progress — fill the private buffer and no one
// else's. The caller reuses b the way callers do, and what it wrote there stays what it wrote.
func TestPipeConnReadDeadlineLeavesCallersBuffer(t *testing.T) {
	read, write := io.Pipe() // the module's end: open, and never written to
	conn := PipeConn(pipeRW{read, write})
	if err := conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	if _, err := conn.Read(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		conn.Close()
		t.Fatalf("a read nobody fed: %v, want os.ErrDeadlineExceeded", err)
	}
	// The caller takes b back and puts its own words in it; the abandoned read is still there.
	copy(buf, []byte("mine"))
	// The peer writes late: io.Pipe hands the bytes over when the waiting read takes them, so
	// by the time this returns the late write has landed — in the abandoned read's own buffer.
	if _, err := write.Write([]byte("late")); err != nil {
		conn.Close()
		t.Fatalf("the late write: %v", err)
	}
	time.Sleep(50 * time.Millisecond) // let the abandoned read have its say, whatever it says
	if string(buf[:4]) != "mine" {
		conn.Close()
		t.Fatalf("a late write landed in the caller's reused buffer: %q, want %q", buf[:4], "mine")
	}
	conn.Close()
}

// A write timeout is terminal: the frame left waiting cannot land after it, because the timeout
// closes the stream — the abandoned write unblocks on the close and its bytes reach no reader, and
// a later write finds the stream dead rather than a race to win.
func TestPipeConnWriteDeadlineTerminal(t *testing.T) {
	read, write := io.Pipe() // the module's end: open, and never read
	conn := PipeConn(pipeRW{read, write})
	if err := conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(bytes.Repeat([]byte("one"), 100)); !errors.Is(err, os.ErrDeadlineExceeded) {
		conn.Close()
		t.Fatalf("the write nobody read: %v, want os.ErrDeadlineExceeded", err)
	}
	// The timeout closed the stream: a module that arrives late to read finds it ended, not the
	// frame left waiting — and a second write, deadline cleared so it rides for real, fails on
	// the close instead of landing beside the abandoned frame.
	if _, err := io.ReadFull(read, make([]byte, 1)); !errors.Is(err, io.ErrClosedPipe) {
		conn.Close()
		t.Errorf("a late reader found: %v, want the closed stream", err)
	}
	if err := conn.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("|two")); !errors.Is(err, io.ErrClosedPipe) {
		conn.Close()
		t.Errorf("a write after the timeout: %v, want the closed stream", err)
	}
}

// A Call whose write times out ends the connection: the daemon that stopped reading never sees the
// frame left waiting — it cannot land after the next Call, because the timeout closed the stream —
// and the next Call, and every one after, finds a dead connection.
func TestCallWriteTimeoutIsTerminal(t *testing.T) {
	was := callWriteWithin
	callWriteWithin = 100 * time.Millisecond
	t.Cleanup(func() { callWriteWithin = was })

	aR, aW := io.Pipe() // the add-on reads aR and writes bW; the daemon is the other pair
	bR, bW := io.Pipe()
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() { // a daemon in miniature that answers hello and then stops reading
		b, _, err := ReadFrame(bR, MaxMessage)
		if err != nil {
			return
		}
		var req Request
		if err := Unmarshal(b, &req); err != nil {
			return
		}
		raw, err := Marshal(Welcome{API: Version, Addon: "pipe", Device: Device{Family: "panel", Language: "en"}})
		if err != nil {
			return
		}
		b, err = Marshal(Response{ID: req.ID, OK: true, Result: raw})
		if err != nil {
			return
		}
		if err := WriteFrame(aW, b); err != nil {
			return
		}
		<-stop // the daemon has stopped reading: what the add-on writes next waits for ever
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := NewRW(ctx, pipeRW{aR, bW})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// The daemon has stopped reading: the Call's write waits, its deadline ends it — and with it,
	// the stream, so the frame left waiting dies there and cannot land after the next Call.
	if err := c.Call(ctx, OpTimerList, nil, nil); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a Call whose write nobody reads: %v, want os.ErrDeadlineExceeded", err)
	}
	// The connection is dead: the next Call finds it so, and Done says the same.
	if err := c.Call(ctx, OpTimerList, nil, nil); err == nil {
		t.Fatal("a Call after the write timeout succeeded")
	}
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the connection outlived its write timeout")
	}
	if c.Err() == nil {
		t.Error("the connection is dead but Err says nothing")
	}
}

// An oversized Call is refused before anything is written: the stream is untouched, so that call
// alone comes back — the client stays up, a Call already waiting rides on, and later ones work.
func TestCallOversizedLeavesClientUsable(t *testing.T) {
	aR, aW := io.Pipe() // the add-on reads aR and writes bW; the daemon is the other pair
	bR, bW := io.Pipe()
	held := make(chan struct{}) // the small Call's answer goes out when release is called
	release := sync.OnceFunc(func() { close(held) })
	t.Cleanup(release)
	go func() { // a daemon in miniature: hello, then the next answer held until release
		b, _, err := ReadFrame(bR, MaxMessage)
		if err != nil {
			return
		}
		var req Request
		if err := Unmarshal(b, &req); err != nil {
			return
		}
		raw, err := Marshal(Welcome{API: Version, Addon: "pipe", Device: Device{Family: "panel", Language: "en"}})
		if err != nil {
			return
		}
		b, err = Marshal(Response{ID: req.ID, OK: true, Result: raw})
		if err != nil {
			return
		}
		if err := WriteFrame(aW, b); err != nil {
			return
		}
		// The small Call: read, and its answer held until told.
		if b, _, err = ReadFrame(bR, MaxMessage); err != nil {
			return
		}
		if err := Unmarshal(b, &req); err != nil {
			return
		}
		<-held
		if raw, err = Marshal(Timers{Timers: []Timer{{ID: "t1", Name: "tea", Left: 60, Total: 60, Running: true}}}); err != nil {
			return
		}
		if b, err = Marshal(Response{ID: req.ID, OK: true, Result: raw}); err != nil {
			return
		}
		if err := WriteFrame(aW, b); err != nil {
			return
		}
		// And one more answer after it: the client kept working past the oversized Call.
		if b, _, err = ReadFrame(bR, MaxMessage); err != nil {
			return
		}
		if err := Unmarshal(b, &req); err != nil {
			return
		}
		if b, err = Marshal(Response{ID: req.ID, OK: true, Result: raw}); err != nil {
			return
		}
		_ = WriteFrame(aW, b)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := NewRW(ctx, pipeRW{aR, bW})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// A small Call already waiting when the oversized one comes: it must survive it.
	waiting := make(chan error, 1)
	go func() { _, err := c.Timers(context.Background()); waiting <- err }()
	queued := false
	for deadline := time.Now().Add(5 * time.Second); !queued && time.Now().Before(deadline); {
		c.mu.Lock()
		queued = len(c.pending) > 0
		c.mu.Unlock()
		if !queued {
			time.Sleep(time.Millisecond)
		}
	}
	if !queued {
		t.Fatal("the small Call never got as far as waiting")
	}

	// More than MaxImageMessage: refused on the spot, with nothing written.
	if err := c.Call(ctx, OpSpeak, Speak{Text: strings.Repeat("x", MaxImageMessage+1)}, nil); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("an oversized Call: %v, want ErrTooLarge", err)
	}
	// The client is untouched: still up, Err says nothing, and the waiting Call is still waiting.
	select {
	case <-c.Done():
		t.Fatal("an oversized Call ended the client")
	default:
	}
	if err := c.Err(); err != nil {
		t.Errorf("Err after an oversized Call: %v, want nil", err)
	}
	select {
	case err := <-waiting:
		release()
		t.Fatalf("the Call left waiting came back with %v: the oversized Call ended the client's state", err)
	case <-time.After(50 * time.Millisecond):
	}
	// The waiting Call rides on, and the client keeps working after the oversized one.
	release()
	if err := <-waiting; err != nil {
		t.Fatalf("the Call left waiting: %v", err)
	}
	if timers, err := c.Timers(ctx); err != nil || len(timers) != 1 || timers[0].ID != "t1" {
		t.Errorf("a Call after the oversized one: %+v, %v", timers, err)
	}
}

// hangupAfterHello is a daemon that answers hello, sends the raw frames it is given and hangs
// up: the other end answering, writing one last event and closing straight away, which is the
// moment the dispatcher used to lose an event to a select that could pick Done over a send that
// was ready. The channel it answers closes when the daemon is done: every frame is with the
// client by then, which is what a test waiting on the client's side of them waits for.
func hangupAfterHello(t *testing.T, from io.Reader, to *io.PipeWriter, frames ...string) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		b, _, err := ReadFrame(from, MaxMessage)
		if err != nil {
			return
		}
		var req Request
		if err := Unmarshal(b, &req); err != nil {
			return
		}
		raw, err := Marshal(Welcome{API: Version, Addon: "pipe", Device: Device{Family: "panel", Language: "en"}})
		if err != nil {
			return
		}
		if b, err = Marshal(Response{ID: req.ID, OK: true, Result: raw}); err != nil {
			return
		}
		if err := WriteFrame(to, b); err != nil {
			return
		}
		for _, f := range frames {
			if err := WriteFrame(to, []byte(f)); err != nil {
				return
			}
		}
		to.Close()
	}()
	return done
}

// The last event before a normal EOF lands: the other end answers the hello, writes one last
// event and closes straight away, so the read loop hands the frame to the dispatcher and ends
// the client almost as one. A send that weighed itself against Done could lose that event to
// the end it was racing — missing about twice in a thousand runs, Events empty and all — and an
// add-on that waits for Done and then drains Events is exactly the reader that would never see
// it. The loop is long because the window is narrow.
func TestLastEventBeforeEOF(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for i := 0; i < 1000; i++ {
		aR, aW := io.Pipe() // the add-on reads aR and writes bW; the daemon is the other pair
		bR, bW := io.Pipe()
		hangupAfterHello(t, bR, aW, `{"event":"last","data":{}}`)
		c, err := NewRW(ctx, pipeRW{aR, bW})
		if err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		select {
		case <-c.Done():
		case <-time.After(10 * time.Second):
			c.Close()
			t.Fatalf("iteration %d: the client never ended on the hang-up", i)
		}
		// Events ends with the client, and what it held is still to be had: the last event
		// included, which is what used to go missing.
		seen := false
	drain:
		for {
			select {
			case ev, open := <-c.Events():
				if !open {
					break drain
				}
				if ev.Event == "last" {
					seen = true
				}
			case <-time.After(10 * time.Second):
				c.Close()
				t.Fatalf("iteration %d: Events stayed open after the end", i)
			}
		}
		if !seen {
			c.Close()
			t.Fatalf("iteration %d: the last event before the EOF was lost", i)
		}
		c.Close()
	}
}

// The same race on a typed watch: the handover and the end are still almost one, and the send to
// the watcher's channel weighed itself against Done the same way. The daemon holds its event
// until the watch is open, so what is tested is the end racing the send, not the watch racing
// the event.
func TestLastEventBeforeEOFOnWatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for i := 0; i < 1000; i++ {
		aR, aW := io.Pipe() // the add-on reads aR and writes bW; the daemon is the other pair
		bR, bW := io.Pipe()
		send := make(chan struct{})
		go func() { // a daemon that answers hello and waits its turn to speak
			b, _, err := ReadFrame(bR, MaxMessage)
			if err != nil {
				return
			}
			var req Request
			if err := Unmarshal(b, &req); err != nil {
				return
			}
			raw, err := Marshal(Welcome{API: Version, Addon: "pipe", Device: Device{Family: "panel", Language: "en"}})
			if err != nil {
				return
			}
			if b, err = Marshal(Response{ID: req.ID, OK: true, Result: raw}); err != nil {
				return
			}
			if err := WriteFrame(aW, b); err != nil {
				return
			}
			<-send
			if err := WriteFrame(aW, []byte(`{"event":"media.state","data":{"state":"playing"}}`)); err != nil {
				return
			}
			aW.Close()
		}()
		c, err := NewRW(ctx, pipeRW{aR, bW})
		if err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		media := c.WatchMedia() // open before the event is sent, so the watch is not the race
		close(send)
		select {
		case <-c.Done():
		case <-time.After(10 * time.Second):
			c.Close()
			t.Fatalf("iteration %d: the client never ended on the hang-up", i)
		}
		// The watch closes with the client, and the last state is in what it held.
		got := 0
		var state string
	drain:
		for {
			select {
			case st, open := <-media:
				if !open {
					break drain
				}
				got++
				state = st.State
			case <-time.After(10 * time.Second):
				c.Close()
				t.Fatalf("iteration %d: the watch stayed open after the end", i)
			}
		}
		if got != 1 || state != MediaPlaying {
			c.Close()
			t.Fatalf("iteration %d: the last event before the EOF was lost: %d states, last %q, want one %q", i, got, state, MediaPlaying)
		}
		c.Close()
	}
}

// And the other side of it: a full queue cannot hold the client past its end, either way the end
// comes. One event past full, the hang-up is read: the dispatcher fills its buffer, waits on the
// last send — and ends with the client, closing Events over what it holds rather than waiting for
// a reader that never comes. Two past full, the hang-up is behind both waits — the dispatcher on
// the 65th send, the read loop on the 66th handover, the end of the stream unread under them all
// — and the client cannot end itself from the stream then. Close ends it all the same: Done and
// Events close wherever its loops happen to be stuck, and the queue, full or not, has nothing to
// say about it.
func TestFullEventQueueYieldsToDone(t *testing.T) {
	frames := func(n int) []string {
		var fs []string
		for i := 0; i < n; i++ {
			fs = append(fs, fmt.Sprintf(`{"event":"e%d","data":{}}`, i))
		}
		return fs
	}
	// drain empties Events after the client ended and counts what it held; Events is the
	// dispatcher's to close as it ends, so staying open is the bug, not an empty read.
	drain := func(c *Client) int {
		t.Helper()
		got := 0
		for {
			select {
			case _, open := <-c.Events():
				if !open {
					return got
				}
				got++
			case <-time.After(10 * time.Second):
				t.Fatal("Events stayed open: the dispatcher waited on a full queue past the end")
			}
		}
	}
	t.Run("one past full ends on the hang-up", func(t *testing.T) {
		aR, aW := io.Pipe() // the add-on reads aR and writes bW; the daemon is the other pair
		bR, bW := io.Pipe()
		hangupAfterHello(t, bR, aW, frames(eventsQueue+1)...)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		c, err := NewRW(ctx, pipeRW{aR, bW})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		select {
		case <-c.Done():
		case <-time.After(10 * time.Second):
			t.Fatal("the client outlived the hang-up with its event queue full")
		}
		// The full queue rode; the one that did not fit gave way to the end — or landed, if
		// the drain got there before the dispatcher gave way, which is its own good news.
		if got := drain(c); got < eventsQueue {
			t.Errorf("Events held %d of the %d events sent, want the queue full", got, eventsQueue+1)
		}
	})
	t.Run("two past full ends on Close", func(t *testing.T) {
		aR, aW := io.Pipe() // the add-on reads aR and writes bW; the daemon is the other pair
		bR, bW := io.Pipe()
		wrote := hangupAfterHello(t, bR, aW, frames(eventsQueue+2)...)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		c, err := NewRW(ctx, pipeRW{aR, bW})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		<-wrote // every frame is with the client by now: the dispatcher waits on the 65th send,
		// the read loop on the 66th handover, and the hang-up waits unread behind them both.
		select {
		case <-c.Done():
			t.Fatal("the client ended with the hang-up unread behind a full queue and a blocked handover")
		case <-time.After(100 * time.Millisecond):
		}
		// The end cannot come from the stream — it is stuck behind the queue — so Close says
		// it, and the client ends wherever its loops are stuck.
		c.Close()
		select {
		case <-c.Done():
		case <-time.After(10 * time.Second):
			t.Fatal("the client outlived Close with its event queue full")
		}
		if got := drain(c); got < eventsQueue {
			t.Errorf("Events held %d of the %d events sent, want the queue full", got, eventsQueue+2)
		}
	})
}
