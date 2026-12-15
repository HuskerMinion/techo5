package addonapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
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

// A write that timed out stays in place: when the module starts reading again the whole write
// arrives — the stream takes each write whole, in the order they came — so a later write behind an
// abandoned one cannot interleave with it and the framing survives a Call whose write deadline fired.
func TestPipeConnWriteLate(t *testing.T) {
	read, write := io.Pipe()
	conn := PipeConn(pipeRW{read, write})
	if err := conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	first := bytes.Repeat([]byte("one"), 100)
	if _, err := conn.Write(first); !errors.Is(err, os.ErrDeadlineExceeded) {
		conn.Close()
		t.Fatalf("the write nobody read: %v, want os.ErrDeadlineExceeded", err)
	}
	// The module starts reading again, and a second write queues behind the one left in place.
	go func() {
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, _ = conn.Write([]byte("|two"))
	}()
	got := make([]byte, len(first)+len("|two"))
	if _, err := io.ReadFull(read, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(first)+"|two" {
		t.Errorf("the late write did not arrive whole and first: %q", got[len(first):])
	}
	conn.Close()
}
