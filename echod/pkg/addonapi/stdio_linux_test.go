//go:build linux

package addonapi

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The gap real stdio shows and io.Pipe hides: closing a blocking pipe does not wake a transfer
// already in progress, so after a write timeout the client's read loop stays where it is. The
// client must end its own state at the timeout — Done closed, Err set, every waiting Call failed,
// later Calls refused — without waiting for a read loop that may never wake.

func TestCallWriteTimeoutEndsClientOnBlockingPipe(t *testing.T) {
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
	// A real pipe holds 64 KiB by default; the repro is a 4 KiB one, so the 8 KiB Call below
	// is more than the stream can take and its write waits where the daemon stopped reading.
	if _, err := unix.FcntlInt(outW.Fd(), unix.F_SETPIPE_SZ, os.Getpagesize()); err != nil {
		t.Fatal(err)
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
	defer cancel()
	c, err := NewRW(ctx, pipeRW{inR, outW})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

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
	// The read loop — woken by the timed-out stream's close where the stream wakes transfers
	// blocked on it, and by the hang-up at the other end where it does not — finds the state
	// already ended and says nothing more.
	inW.Close()
	outR.Close()
	select {
	case _, open := <-c.Events():
		if open {
			t.Error("an event arrived after the connection ended")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the read loop never woke to find the state ended")
	}
	if err := c.Err(); !errors.Is(err, ErrClosed) {
		t.Errorf("the read loop stepped on Err: %v, want ErrClosed", err)
	}
}
