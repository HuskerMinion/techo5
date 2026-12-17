//go:build linux

package addonapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The gap real stdio shows and io.Pipe hides: closing a blocking pipe does not wake a transfer
// already in progress, so after a write timeout the client's read loop stays where it is. The
// client must end its own state at the timeout — Done closed, Err set, every waiting Call failed,
// later Calls refused — without waiting for a read loop that may never wake, and the watches it
// handed out must close with it all the same.

// blockedPipeDaemon is a real os.Pipe shrunk to a page with a daemon that answers hello and then
// stops reading: the next big write waits where no one reads it, and its deadline ends it. A
// default pipe holds 64 KiB and would swallow an 8 KiB Call whole, so the repro is a 4 KiB one.
// Both ends are forced to blocking mode: the case here is a close that wakes no transfer already
// in progress, and a poller-attached end would wake and hide it. It answers the client and the
// daemon's own ends: closing those hangs up.
func blockedPipeDaemon(t *testing.T) (*Client, *os.File, *os.File) {
	t.Helper()
	was := callWriteWithin
	callWriteWithin = 200 * time.Millisecond
	t.Cleanup(func() { callWriteWithin = was })

	inR, inW, err := os.Pipe() // the daemon writes inW; the add-on reads inR
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe() // the add-on writes outW; the daemon reads outR
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unix.FcntlInt(outW.Fd(), unix.F_SETPIPE_SZ, os.Getpagesize()); err != nil {
		t.Fatal(err)
	}
	for _, f := range []*os.File{inR, outW} {
		if _, err := unix.FcntlInt(f.Fd(), unix.F_SETFL, 0); err != nil {
			t.Fatal(err)
		}
	}
	stop := make(chan struct{})
	t.Cleanup(func() {
		close(stop)
		inW.Close()  // the read loop left waiting wakes on the hang-up; the client's own ends
		outR.Close() // went with the timeout, and the abandoned write wakes on this one
		inR.Close()
		outW.Close()
	})
	go func() { // a daemon that answers hello and then stops reading
		b, _, err := ReadFrame(outR, MaxMessage)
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
		if err := WriteFrame(inW, b); err != nil {
			return
		}
		<-stop // the daemon has stopped reading: what the add-on writes next waits for ever
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	c, err := NewRW(ctx, pipeRW{inR, outW})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, inW, outR
}

func TestCallWriteTimeoutEndsClientOnBlockingPipe(t *testing.T) {
	c, inW, outR := blockedPipeDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// A Call already waiting when the timeout comes, with no deadline of its own: it fits in
	// the pipe, so its write lands and its answer never comes. Without the fix it waits for good.
	waiting := make(chan error, 1)
	go func() { waiting <- c.Call(context.Background(), OpTimerList, nil, nil) }()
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
	time.Sleep(20 * time.Millisecond) // a few bytes into an empty pipe: let the write land

	// The 8 KiB Call: the pipe holds one page and the daemon reads nothing, so the write
	// waits and its deadline ends it — and the client's state with it, on the spot.
	if err := c.Call(ctx, OpSpeak, Speak{Text: strings.Repeat("x", 8192)}, nil); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a Call whose write nobody reads: %v, want os.ErrDeadlineExceeded", err)
	}
	// The client ended its own state at the timeout, without waiting for the read loop: it no
	// longer looks alive.
	select {
	case <-c.Done():
	default:
		t.Fatal("Done stayed open after the write timeout: the client still looks alive")
	}
	if err := c.Err(); !errors.Is(err, ErrClosed) {
		t.Errorf("Err after the write timeout: %v, want ErrClosed", err)
	}
	// The Call already waiting, with no deadline of its own, comes back with ErrClosed rather
	// than waiting for good.
	select {
	case err := <-waiting:
		if !errors.Is(err, ErrClosed) {
			t.Errorf("the Call left waiting: %v, want ErrClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a Call waiting with no deadline waited past the write timeout")
	}
	// And a later Call finds ErrClosed, not the closed pipe underneath.
	if err := c.Call(ctx, OpTimerList, nil, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("a Call after the write timeout: %v, want ErrClosed", err)
	}
	// The read loop is left waiting on the blocking stream: its close woke nothing. The
	// hang-up at the other end is what finally wakes it, and it finds the state already ended
	// and says nothing more.
	inW.Close()
	outR.Close()
	select {
	case _, open := <-c.Events():
		if open {
			t.Error("an event arrived after the connection ended")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Events stayed open after the end: nothing closed them")
	}
	time.Sleep(50 * time.Millisecond) // let a woken read loop have its say, whatever it says
	if err := c.Err(); !errors.Is(err, ErrClosed) {
		t.Errorf("the read loop stepped on Err: %v, want ErrClosed", err)
	}
}

// A watch opened before the end closes with it, and a fresh ask after Done is handed a closed
// channel of its own: on a blocking stream the read loop may never wake, so the events ride
// through a dispatcher that ends with the client and owns closing every event channel.
func TestWatchEndsWithClientOnBlockingPipe(t *testing.T) {
	c, _, _ := blockedPipeDaemon(t)
	media := c.WatchMedia() // opened while the connection is up

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// The 8 KiB Call: the pipe holds one page and the daemon reads nothing, so the write
	// waits and its deadline ends it — and the client's state with it, on the spot.
	if err := c.Call(ctx, OpSpeak, Speak{Text: strings.Repeat("x", 8192)}, nil); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a Call whose write nobody reads: %v, want os.ErrDeadlineExceeded", err)
	}
	select {
	case <-c.Done():
	default:
		t.Fatal("Done stayed open after the write timeout: the client still looks alive")
	}
	// The watch asked for before the end closes with it: the dispatcher owns the event
	// channels and ends with the client, wherever the read loop happens to be stuck.
	select {
	case _, open := <-media:
		if open {
			t.Error("an event arrived after the connection ended")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a watch opened before the end stayed open: nothing closed it")
	}
	// And a fresh ask after Done is a closed channel of its own, not the one left behind.
	fresh := c.WatchMedia()
	if fresh == media {
		t.Fatal("WatchMedia after the end returned the same channel")
	}
	select {
	case _, open := <-fresh:
		if open {
			t.Error("an event arrived on a fresh watch after the connection ended")
		}
	default:
		t.Fatal("WatchMedia after the end returned a channel still open")
	}
	// Events ends the same way, without waiting for the read loop.
	select {
	case _, open := <-c.Events():
		if open {
			t.Error("an event arrived after the connection ended")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Events stayed open after the end: nothing closed them")
	}
}

// A write that times out carries a copy of the caller's buffer. The deadline hands b back to the
// caller and the abandoned write waits on a blocking pipe no close can wake: what the stream
// still carries is the copy — the frame as it was when the write began — so the caller may reuse
// b at once, and what lands when the other end finally drains is the original frame whole, never
// the caller's later words torn into it.
func TestPipeConnWriteDeadlineCopiesCallersBuffer(t *testing.T) {
	page := os.Getpagesize()
	inR, inW, err := os.Pipe() // the conn writes inW; the test holds inR and drains late
	if err != nil {
		t.Fatal(err)
	}
	defer inR.Close()
	if _, err := unix.FcntlInt(inW.Fd(), unix.F_SETPIPE_SZ, page); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.FcntlInt(inW.Fd(), unix.F_SETFL, 0); err != nil { // blocking, as stdio is
		t.Fatal(err)
	}
	// The write end alone rides the conn: its terminal close ends the conn and leaves inR for
	// the late drain, the way a host keeps reading a module's output after the module is gone.
	conn := PipeConn(inW)
	if err := conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	buf := bytes.Repeat([]byte("A"), 2*page)
	if _, err := conn.Write(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a write nobody read: %v, want os.ErrDeadlineExceeded", err)
	}
	// A page sits in the pipe and the abandoned write waits on the rest where the close could
	// not wake it: the caller takes b back and fills it with other words.
	copy(buf, bytes.Repeat([]byte("B"), 2*page))
	// The other end drains at last. What lands is the frame as it was when the write began —
	// the copy the abandoned write carries — not the caller's reused buffer.
	got := make([]byte, 2*page)
	if _, err := io.ReadFull(inR, got); err != nil {
		t.Fatalf("draining the abandoned frame: %v", err)
	}
	if i := bytes.IndexByte(got, 'B'); i >= 0 {
		t.Errorf("the caller's reused buffer leaked into the abandoned frame at byte %d: %q", i, got[max(0, i-8):min(i+8, len(got))])
	}
}
