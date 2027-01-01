package addonapi

import (
	"context"
	"errors"
	"io"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// partialRW fails its first write partway, after holding it until a second Call is waiting, and
// counts the writes and closes that reach it.
type partialRW struct {
	start, release chan struct{}
	writes, closes atomic.Int32
}

func (r *partialRW) Read([]byte) (int, error) { select {} }
func (r *partialRW) Close() error             { r.closes.Add(1); return nil }
func (r *partialRW) Write(b []byte) (int, error) {
	if r.writes.Add(1) == 1 {
		close(r.start)
		<-r.release
		return 2, io.ErrUnexpectedEOF
	}
	return len(b), nil
}

// A Call waiting for the write lock while another's frame fails partway writes nothing behind the
// partial frame: both come back with errors, the stream sees one write, and it is closed.
func TestNoFrameFollowsAPartialOne(t *testing.T) {
	r := &partialRW{start: make(chan struct{}), release: make(chan struct{})}
	c := &Client{conn: PipeConn(r), pending: make(map[uint64]chan Response), done: make(chan struct{})}
	out := make(chan error, 2)
	call := func() { out <- c.Call(context.Background(), "example", nil, nil) }
	go call()
	<-r.start
	go call()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		n := len(c.pending)
		c.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second Call never queued")
		}
		runtime.Gosched()
	}
	close(r.release)
	a, b := <-out, <-out
	if a == nil || b == nil {
		t.Fatalf("results %v, %v: both must fail", a, b)
	}
	if !errors.Is(a, ErrClosed) && !errors.Is(b, ErrClosed) {
		t.Errorf("results %v, %v: one should be ErrClosed", a, b)
	}
	if n := r.writes.Load(); n != 1 {
		t.Errorf("%d writes reached the stream, want 1: a frame followed the partial one", n)
	}
	if r.closes.Load() == 0 {
		t.Error("the stream was not closed after the partial write")
	}
}
